package mlcore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/observability"
)

// DefaultContextModel is the production default. A missing tag falls through
// CONTEXT_MODEL_CHALLENGERS. gpt-oss-20b is never a default.
const DefaultContextModel = "huihui_ai/qwen3.5-abliterated:4b"

// Ollama talks to a running Ollama HTTP API. It never calls /api/pull.
type Ollama struct {
	BaseURL        string
	HTTP           *http.Client
	Model          string
	VerifiedDigest string // Successful canary for this worker process, invalidated on infrastructure errors.
	initOnce       sync.Once
	skip           *modelSkip
	verified       *verifiedModel
}

// verifiedModel is the one loaded Ollama weights all context jobs should share.
type verifiedModel struct {
	mu       sync.Mutex
	canaryMu sync.Mutex // serializes first load so sibling jobs wait instead of each acquiring
	name     string
	digest   string
}

// modelSkip is heap state shared by ForJob copies so a killed context model stays skipped until its deadline.
type modelSkip struct {
	mu   sync.Mutex
	dead map[string]skipMark
}

type skipMark struct {
	reason   string
	deadline time.Time
}

// unusableTTL expires a shared skip so one resident HTTP 500 does not park the model for the process lifetime.
var unusableTTL = 2 * time.Minute

func modelKey(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ":latest")
}

// ForJob returns a per-job client that shares unusable-model and loaded-digest
// state with o, so many context jobs can pile onto one resident model.
func (o *Ollama) ForJob(model string) *Ollama {
	if o == nil {
		return &Ollama{Model: strings.TrimSpace(model), skip: &modelSkip{dead: map[string]skipMark{}}, verified: &verifiedModel{}}
	}
	o.ensureStores()
	return &Ollama{
		BaseURL:  o.BaseURL,
		HTTP:     o.HTTP,
		Model:    strings.TrimSpace(model),
		skip:     o.skip,
		verified: o.verified,
	}
}

func (o *Ollama) ensureStores() {
	if o == nil {
		return
	}
	o.initOnce.Do(func() {
		if o.skip == nil {
			o.skip = &modelSkip{dead: map[string]skipMark{}}
		}
		if o.verified == nil {
			o.verified = &verifiedModel{}
		}
	})
}

func (o *Ollama) skipStore() *modelSkip {
	if o == nil {
		return &modelSkip{dead: map[string]skipMark{}}
	}
	o.ensureStores()
	return o.skip
}

func (o *Ollama) verifiedStore() *verifiedModel {
	if o == nil {
		return &verifiedModel{}
	}
	o.ensureStores()
	return o.verified
}

// AlreadyLoaded is true when a sibling job already canaried this digest.
func (o *Ollama) AlreadyLoaded(digest string) bool {
	if o == nil || digest == "" {
		return false
	}
	v := o.verifiedStore()
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.digest == digest
}

// Resident is true after a successful canary. Context workers claim one loader
// job until this is true, then a few jobs share the loaded weights.
func (o *Ollama) Resident() bool {
	if o == nil {
		return false
	}
	v := o.verifiedStore()
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.digest != ""
}

// Unload drops every model the local server still has running so a smaller
// model can use the card. An idle server is left idle. The model stays installed.
func (o *Ollama) Unload(ctx context.Context) error {
	if o == nil {
		return nil
	}
	modelruntime.UnloadIdleNative()
	names, err := o.runningModels(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := o.unloadOne(ctx, name); err != nil {
			return err
		}
	}
	o.forgetLoaded()
	return nil
}

func (o *Ollama) forgetLoaded() {
	if o == nil {
		return
	}
	o.VerifiedDigest = ""
	v := o.verifiedStore()
	v.mu.Lock()
	v.name, v.digest = "", ""
	v.mu.Unlock()
}

func (o *Ollama) runningModels(ctx context.Context) ([]string, error) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probe, http.MethodGet, o.base()+"/api/ps", nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: ollama unreachable: %v", ErrWaitingModel, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: ollama /api/ps HTTP %s", ErrWaitingModel, resp.Status)
	}
	var ps struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &ps); err != nil {
		return nil, fmt.Errorf("%w: ollama ps JSON: %v", ErrWaitingModel, err)
	}
	names := make([]string, 0, len(ps.Models))
	for _, m := range ps.Models {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = strings.TrimSpace(m.Model)
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func (o *Ollama) unloadOne(ctx context.Context, model string) error {
	payload, err := json.Marshal(map[string]any{"model": model, "keep_alive": 0})
	if err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probe, http.MethodPost, o.base()+"/api/generate", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return fmt.Errorf("%w: ollama unload: %v", ErrWaitingModel, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		return fmt.Errorf("%w: ollama unload HTTP %s: %s", ErrWaitingModel, resp.Status, msg)
	}
	return nil
}

// MarkUnusable records that name killed llama-server (or otherwise cannot run).
func (o *Ollama) MarkUnusable(name, reason string) {
	name = modelKey(name)
	if name == "" || o == nil {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = ErrInfrastructure.Error()
	}
	s := o.skipStore()
	s.mu.Lock()
	if s.dead == nil {
		s.dead = map[string]skipMark{}
	}
	s.dead[name] = skipMark{reason: reason, deadline: time.Now().Add(unusableTTL)}
	s.mu.Unlock()
	o.VerifiedDigest = ""
	v := o.verifiedStore()
	v.mu.Lock()
	if modelKey(v.name) == name {
		v.name, v.digest = "", ""
	}
	v.mu.Unlock()
}

// Unusable reports whether name was marked dead after an infrastructure failure.
func (o *Ollama) Unusable(name string) (reason string, ok bool) {
	if o == nil || o.skip == nil {
		return "", false
	}
	key := modelKey(name)
	o.skip.mu.Lock()
	defer o.skip.mu.Unlock()
	mark, ok := o.skip.dead[key]
	if !ok {
		return "", false
	}
	if time.Now().After(mark.deadline) {
		delete(o.skip.dead, key)
		return "", false
	}
	return mark.reason, true
}

func (o *Ollama) client() *http.Client {
	if o.HTTP != nil {
		return o.HTTP
	}
	return &http.Client{Timeout: 15 * time.Minute}
}

func (o *Ollama) base() string {
	b := strings.TrimRight(strings.TrimSpace(o.BaseURL), "/")
	if b == "" {
		return "http://127.0.0.1:11434"
	}
	return b
}

type ollamaTag struct {
	Name   string `json:"name"`
	Model  string `json:"model"`
	Digest string `json:"digest"`
}

type ollamaTags struct {
	Models []ollamaTag `json:"models"`
}

// HasModel reports whether name is already installed. Missing → waiting_model.
// Connection errors are also waiting_model (daemon not up); never pulls.
func (o *Ollama) HasModel(ctx context.Context, name string) (digest string, err error) {
	if modelruntime.IsGGUF(name) {
		info, err := modelruntime.NativeModel(name)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrWaitingModel, err)
		}
		return info.Digest, nil
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("%w: empty model name", ErrWaitingModel)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base()+"/api/tags", nil)
	if err != nil {
		return "", err
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: ollama unreachable: %v", ErrWaitingModel, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode >= 500 {
			return "", fmt.Errorf("%w: ollama /api/tags HTTP %s", ErrInfrastructure, resp.Status)
		}
		return "", fmt.Errorf("%w: ollama /api/tags HTTP %s", ErrWaitingModel, resp.Status)
	}
	var tags ollamaTags
	if err := json.Unmarshal(body, &tags); err != nil {
		return "", fmt.Errorf("%w: ollama tags JSON: %v", ErrWaitingModel, err)
	}
	want := strings.ToLower(name)
	for _, m := range tags.Models {
		cand := strings.ToLower(strings.TrimSpace(m.Name))
		if cand == "" {
			cand = strings.ToLower(strings.TrimSpace(m.Model))
		}
		if cand == want || strings.TrimSuffix(cand, ":latest") == strings.TrimSuffix(want, ":latest") {
			d := strings.TrimSpace(m.Digest)
			if d == "" {
				d = cand
			}
			return d, nil
		}
	}
	return "", fmt.Errorf("%w: ollama tag %q not installed", ErrWaitingModel, name)
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Think     bool           `json:"think"`
	Options   map[string]any `json:"options"`
	KeepAlive int            `json:"keep_alive"`
	Model     string         `json:"model"`
	Stream    bool           `json:"stream"`
	Format    any            `json:"format,omitempty"`
	Messages  []chatMessage  `json:"messages"`
}

type chatResponse struct {
	Message    chatMessage `json:"message"`
	Error      string      `json:"error"`
	DoneReason string      `json:"done_reason"`
	EvalCount  int         `json:"eval_count"`
}

var errOutputTruncated = errors.New("context model output reached its output limit")

// ChatJSON asks the model for a JSON object. No pull.
func (o *Ollama) ChatJSON(ctx context.Context, model, system, user string) (string, error) {
	return o.chatJSON(ctx, model, system, user, "json")
}

// ChatJSONSchema asks the local model for a JSON object constrained by schema.
func (o *Ollama) ChatJSONSchema(ctx context.Context, model, system, user string, schema map[string]any) (string, error) {
	return o.chatJSON(ctx, model, system, user, schema)
}

func (o *Ollama) chatJSON(ctx context.Context, model, system, user string, format any) (reply string, err error) {
	user = trimUserToFit(system, user)
	if !chatFits(system, user) {
		return "", fmt.Errorf("context input exceeds the configured %d-token budget", contextBudget)
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = o.Model
	}
	ctx, end := observability.Start(ctx, "ollama.chat",
		attribute.String("ollama.model", model),
		attribute.Int("ollama.input_bytes", len(user)),
	)
	defer func() { end(err) }()
	if modelruntime.IsGGUF(model) {
		in := modelruntime.ChatRequest{Model: model, ExpectedDigest: o.VerifiedDigest, Format: format, KeepAlive: 300, Options: map[string]any{"num_ctx": contextBudget, "num_predict": predictTokens, "temperature": 0}, Messages: []modelruntime.Message{{Role: "system", Content: system}, {Role: "user", Content: user}}}
		var b strings.Builder
		err = modelruntime.NativeChat(ctx, in, func(c modelruntime.Chunk) error { b.WriteString(c.Message.Content); return nil })
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("%w: %w", ErrInfrastructure, err)
		}
		return b.String(), nil
	}
	payload, err := json.Marshal(chatRequest{
		Options:   map[string]any{"num_ctx": contextBudget, "num_predict": predictTokens, "temperature": 0, "use_mmap": false},
		KeepAlive: 300,
		Model:     model,
		Stream:    false,
		Format:    format,
		Messages: []chatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base()+"/api/chat", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: ollama unreachable: %v", ErrWaitingModel, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if extracted := ollamaErrorMessage(body); extracted != "" {
			msg = extracted
		}
		if resp.StatusCode >= 500 || isOllamaInfrastructure(msg) {
			err := fmt.Errorf("%w: ollama chat HTTP %s: %s", ErrInfrastructure, resp.Status, msg)
			// A load-time 500 (cancelled canary, llama-server still coming up)
			// must not poison the skip list or every context job parks.
			if o.Resident() {
				o.MarkUnusable(model, err.Error())
			}
			return "", err
		}
		return "", fmt.Errorf("ollama chat HTTP %s: %s", resp.Status, msg)
	}
	var out chatResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("ollama chat JSON: %w", err)
	}
	if strings.TrimSpace(out.Error) != "" {
		err := classifyOllamaAPIError(out.Error)
		if errors.Is(err, ErrInfrastructure) && o.Resident() {
			o.MarkUnusable(model, err.Error())
		}
		return "", err
	}
	if out.DoneReason == "length" || (out.DoneReason == "" && out.EvalCount >= predictTokens) {
		return out.Message.Content, fmt.Errorf("%w (generated tokens: %d)", errOutputTruncated, out.EvalCount)
	}
	return out.Message.Content, nil
}

func ollamaErrorMessage(body []byte) string {
	var wrap struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &wrap) != nil {
		return ""
	}
	return strings.TrimSpace(wrap.Error)
}

func isOllamaInfrastructure(msg string) bool {
	low := strings.ToLower(msg)
	if strings.Contains(low, "signal: killed") {
		return true
	}
	if strings.Contains(low, "llama-server process has terminated") {
		return true
	}
	if strings.Contains(low, "llama-server") {
		return true
	}
	if strings.Contains(low, "timed out") {
		return true
	}
	return false
}

func classifyOllamaAPIError(msg string) error {
	if isOllamaInfrastructure(msg) {
		return fmt.Errorf("%w: %s", ErrInfrastructure, msg)
	}
	low := strings.ToLower(msg)
	if strings.Contains(low, "not found") || strings.Contains(low, "pull") {
		return fmt.Errorf("%w: %s", ErrWaitingModel, msg)
	}
	return fmt.Errorf("ollama: %s", msg)
}

// ErrInfrastructure distinguishes runtime failures from invalid content or missing assets.
var ErrInfrastructure = fmt.Errorf("inference runtime unavailable")

// ShareLoaded makes digest resident once. Concurrent callers wait for the first
// canary instead of each taking an admission slot; afterward they share the
// loaded weights. load runs only on the first miss (AcquireOllama); pass nil
// when the caller only needs the canary.
func (o *Ollama) ShareLoaded(ctx context.Context, model, digest string, load func() (func(), error)) (release func(), err error) {
	v := o.verifiedStore()
	v.canaryMu.Lock()
	defer v.canaryMu.Unlock()
	if digest != "" && o.AlreadyLoaded(digest) && !modelruntime.IsGGUF(model) {
		o.VerifiedDigest = digest
		return func() {}, nil
	}
	release = func() {}
	if load != nil {
		release, err = load()
		if err != nil {
			return nil, err
		}
	}
	if err = o.canaryLocked(ctx, model, digest); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Canary verifies actual inference at the production context size using the installed model.
func (o *Ollama) Canary(ctx context.Context, model, digest string) error {
	_, err := o.ShareLoaded(ctx, model, digest, nil)
	return err
}

func (o *Ollama) canaryLocked(ctx context.Context, model, digest string) error {
	if digest != "" && (o.VerifiedDigest == digest || o.AlreadyLoaded(digest)) {
		o.VerifiedDigest = digest
		return nil
	}
	// A cold CUDA load can take several minutes; the canary must outlast that
	// or the first ShareLoaded caller times out and siblings retry for nothing.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	raw, err := o.ChatJSON(ctx, model, "Return a JSON object only.", "Return exactly {\"ok\":true}.")
	if err != nil {
		return err
	}
	var out struct {
		OK bool `json:"ok"`
	}
	if json.Unmarshal([]byte(raw), &out) != nil || !out.OK {
		return fmt.Errorf("canary returned invalid JSON")
	}
	o.VerifiedDigest = digest
	v := o.verifiedStore()
	v.mu.Lock()
	v.name, v.digest = model, digest
	v.mu.Unlock()
	return nil
}

var errNoCueWindows = errors.New("model returned no valid cue windows")

// GenerateChunkWindows keeps the original checkpoint atomic. If the model
// loses the cue IDs or truncates, try two smaller prompts under the same
// deadline. Map IDs within each part because models can use relative IDs.
func (o *Ollama) GenerateChunkWindows(ctx context.Context, model string, ch Chunk, prompt func(Chunk) string) (windows []Window, err error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	generate := func(ctx context.Context, part Chunk) ([]Window, error) {
		models, err := o.GenerateWindows(ctx, model, prompt(part))
		if err != nil {
			return nil, err
		}
		result := WindowsFromModel(models, part.Cues)
		if len(result) == 0 {
			return nil, fmt.Errorf("%w for c%04d–c%04d", errNoCueWindows, part.StartID, part.EndID)
		}
		return result, nil
	}
	windows, err = generate(ctx, ch)
	if len(ch.Cues) < 2 || !(errors.Is(err, errNoCueWindows) || errors.Is(err, errOutputTruncated) || incompleteWindowsJSON(err)) {
		return windows, err
	}
	ctx, end := observability.Start(ctx, "context.chunk.split",
		attribute.Int("cue.start", ch.StartID), attribute.Int("cue.end", ch.EndID))
	defer func() { end(err) }()
	for _, part := range splitEvidence(ch) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		piece, err := generate(ctx, part)
		if err != nil {
			return nil, fmt.Errorf("split context c%04d–c%04d: %w", part.StartID, part.EndID, err)
		}
		windows = append(windows, piece...)
	}
	return windows, nil
}

// GenerateWindows retries invalid JSON once. A truncated reply is regenerated
// compactly from the original evidence instead of expanding its partial JSON.
func (o *Ollama) GenerateWindows(ctx context.Context, model, user string) ([]ModelWindow, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	raw, err := o.ChatJSON(ctx, model, SystemPrompt(), user)
	compact := errors.Is(err, errOutputTruncated)
	if err != nil && !compact {
		return nil, err
	}
	if !compact {
		windows, parseErr := ParseWindowsJSON(raw)
		if parseErr == nil {
			return windows, nil
		}
		compact = incompleteWindowsJSON(parseErr)
	}
	if compact {
		fixed, retryErr := o.ChatJSON(ctx, model, compactWindowsSystemPrompt(), user)
		if retryErr != nil {
			return nil, fmt.Errorf("compact context retry: %w", retryErr)
		}
		windows, parseErr := ParseWindowsJSON(fixed)
		if parseErr != nil {
			return nil, fmt.Errorf("compact context retry: %w", parseErr)
		}
		return windows, nil
	}
	return DecodeWindows(raw, func(prev string) (string, error) {
		return o.ChatJSON(ctx, model, RepairSystemPrompt(), "Previous reply:\n"+prev)
	})
}

// PickInstalledModel returns the first installed candidate that has not been
// marked unusable after an infrastructure failure. It never pulls.
func PickInstalledModel(ctx context.Context, o *Ollama, primary string, challengers []string) (name, digest string, err error) {
	candidates := contextModelCandidates(primary, challengers)
	var last error
	var skipped []string
	for _, name := range candidates {
		if reason, dead := o.Unusable(name); dead {
			skipped = append(skipped, name+": "+reason)
			last = fmt.Errorf("%w: %s unusable: %s", ErrWaitingModel, name, reason)
			continue
		}
		d, err := o.HasModel(ctx, name)
		if err == nil {
			return name, d, nil
		}
		last = err
		if errors.Is(err, ErrInfrastructure) {
			return "", "", err
		}
	}
	if len(skipped) > 0 {
		return "", "", fmt.Errorf("%w: no smaller context model installed after infrastructure failure (%s)", ErrWaitingModel, strings.Join(skipped, "; "))
	}
	if last == nil {
		last = fmt.Errorf("%w: no context model installed", ErrWaitingModel)
	}
	return "", "", last
}

func contextModelCandidates(primary string, challengers []string) []string {
	candidates := make([]string, 0, 1+len(challengers))
	if strings.TrimSpace(primary) != "" {
		candidates = append(candidates, strings.TrimSpace(primary))
	}
	seen := map[string]struct{}{}
	for _, c := range candidates {
		seen[modelKey(c)] = struct{}{}
	}
	for _, c := range challengers {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if strings.EqualFold(c, "gpt-oss-20b") && !strings.EqualFold(primary, c) {
			// Never implicit-default this tag; only use if the user set it as primary.
			continue
		}
		key := modelKey(c)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 {
		return []string{DefaultContextModel}
	}
	return candidates
}
