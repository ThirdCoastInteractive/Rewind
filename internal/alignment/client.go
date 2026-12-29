// Package alignment calls the WhisperX forced-alignment runtime.
package alignment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"thirdcoast.systems/rewind/internal/observability"
)

// Request describes one source-time cue to align against an archived media file.
type Request struct {
	AudioPath string
	Text      string
	Language  string
	StartUS   int64
	EndUS     int64
	Known     []Word
}

// Word is one validated forced-alignment token in source-media time.
// Untimed is set only by AlignPartial when wav2vec2 left a non-target token untimed.
type Word struct {
	Text           string
	StartUS        int64
	EndUS          int64
	Score          *float64
	Untimed        bool
	SourceMeasured bool `json:",omitempty"`
	CompletePhrase bool `json:",omitempty"`
	// SpeechContext holds only neighbors common to both unprompted reads,
	// ordered from two words before to two after (excluding the target).
	SpeechContext  *[4]string `json:",omitempty"`
	IsolatedPrefix *[3]string `json:",omitempty"`
	Separated      bool       `json:",omitempty"`
}

// Result contains complete token timings for the supplied cue.
type Result struct {
	Words []Word
}

// CueWindowError is a complete token list where at least one token sits
// outside the cue window. Index is the first of those tokens. Words and
// Outside cover every token in order. A token with Outside set is a
// neighboring phrase and must not be stored. A token with Outside clear is
// inside the same window Align would have accepted.
type CueWindowError struct {
	Index   int
	Words   []Word
	Outside []bool
}

// Error reports the first token that sits outside the cue window.
func (e *CueWindowError) Error() string {
	if e == nil {
		return "alignment: token is outside the cue"
	}
	return fmt.Sprintf("alignment: token %d is outside the cue", e.Index)
}

// Client calls the internal WhisperX alignment service.
type Client struct {
	URL  string
	HTTP *http.Client
}

// FromEnv returns an alignment client configured for the ML service URL.
func FromEnv() Client {
	url := strings.TrimRight(strings.TrimSpace(os.Getenv("ALIGNMENT_URL")), "/")
	if url == "" {
		url = "http://rewind-ml:3007"
	}
	return Client{URL: url, HTTP: &http.Client{Timeout: 15 * time.Minute}}
}

type requestJSON struct {
	AudioPath string  `json:"audio_path"`
	Text      string  `json:"text"`
	Language  string  `json:"language"`
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	Pad       float64 `json:"context_pad"`
}

type responseJSON struct {
	State string `json:"state"`
	Error string `json:"error"`
	Words []struct {
		Text  string   `json:"text"`
		Start *float64 `json:"start"`
		End   *float64 `json:"end"`
		Score *float64 `json:"score"`
	} `json:"words"`
}

var tokenPattern = regexp.MustCompile(`'?[\pL\pN]+(?:'[\pL\pN]+)*'?`)

// TokenCount reports how many alignment tokens exist in text using the exact
// normalization and tokenization rules applied by Align.
func TokenCount(text string) int {
	return len(normalizedTokens(text))
}

const alignmentReadyBudget = 2 * time.Minute

const (
	alignmentContextPadUS = int64(1250 * time.Millisecond / time.Microsecond)
	alignmentRetryPadUS   = int64(2500 * time.Millisecond / time.Microsecond)
	alignmentMaxSpanUS    = int64(120 * time.Second / time.Microsecond)
	// alignmentMaxContentUS leaves room for the wider retry pad on each side.
	alignmentMaxContentUS = int64(110 * time.Second / time.Microsecond)
	// alignmentWordSlackUS is how far a returned word may sit outside the cue.
	// The audio pad stays wider so the model can hear the cue edges. A time
	// in that pad is a neighboring phrase, and accepting it bleeps the wrong
	// words. Half a second is as far as a stored word may sit outside its cue.
	alignmentWordSlackUS = int64(500 * time.Millisecond / time.Microsecond)
)

// WaitReady waits briefly for the ML sidecar to finish starting before source recovery.
func (c Client) WaitReady(ctx context.Context) error {
	if strings.TrimSpace(c.URL) == "" {
		return errors.New("alignment: missing endpoint")
	}
	readyCtx, cancel := context.WithTimeout(ctx, alignmentReadyBudget)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := c.health(readyCtx); err == nil {
			return nil
		}
		select {
		case <-readyCtx.Done():
			return fmt.Errorf("alignment: service did not become ready: %w", readyCtx.Err())
		case <-ticker.C:
		}
	}
}

func (c Client) health(ctx context.Context) error {
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("alignment: health returned HTTP %d", resp.StatusCode)
	}
	var state struct {
		State string `json:"state"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&state); err != nil {
		return fmt.Errorf("alignment: decode health: %w", err)
	}
	if state.State != "ready" {
		return fmt.Errorf("alignment: service state %q", state.State)
	}
	return nil
}

// Align returns complete monotonic token timings, or an error when alignment is partial or invalid.
// A cue longer than the aligner accepts is split into windows under that limit.
// Known timings are applied once, to the combined words.
func (c Client) Align(ctx context.Context, req Request) (Result, error) {
	if strings.TrimSpace(c.URL) == "" || strings.TrimSpace(req.AudioPath) == "" || strings.TrimSpace(req.Text) == "" || strings.TrimSpace(req.Language) == "" {
		return Result{}, errors.New("alignment: missing endpoint or cue input")
	}
	if req.StartUS < 0 || req.EndUS <= req.StartUS {
		return Result{}, errors.New("alignment: invalid source cue bounds")
	}
	if req.EndUS-req.StartUS+2*alignmentContextPadUS <= alignmentMaxSpanUS {
		words, padUS, err := c.alignWindow(ctx, req)
		if err != nil {
			return Result{}, err
		}
		return mergeKnown(req, normalizedTokens(req.Text), words, padUS)
	}
	chunks, err := splitAlignmentRequest(req)
	if err != nil {
		return Result{}, err
	}
	aligned := make([]Word, 0, len(normalizedTokens(req.Text)))
	padUS := alignmentContextPadUS
	prevEnd := int64(-1)
	for _, chunk := range chunks {
		words, usedPad, err := c.alignWindow(ctx, chunk)
		if err != nil {
			return Result{}, err
		}
		if len(words) == 0 || (prevEnd >= 0 && words[0].StartUS < prevEnd) {
			return Result{}, errors.New("alignment: chunk timings overlap")
		}
		aligned = append(aligned, words...)
		prevEnd = words[len(words)-1].EndUS
		if usedPad > padUS {
			padUS = usedPad
		}
	}
	return mergeKnown(req, normalizedTokens(req.Text), aligned, padUS)
}

func (c Client) alignWindow(ctx context.Context, req Request) ([]Word, int64, error) {
	contextPadUS := alignmentContextPadUS
	if req.StartUS < 0 || req.EndUS <= req.StartUS || req.EndUS-req.StartUS+2*contextPadUS > alignmentMaxSpanUS {
		return nil, 0, errors.New("alignment: invalid source cue bounds")
	}
	spoken, plan := spellAlignment(req.Text)
	payload, err := c.alignRequest(ctx, req, contextPadUS, spoken)
	if err != nil {
		return nil, 0, err
	}
	if payload.State == "partial_unalignable" && req.EndUS-req.StartUS+2*alignmentRetryPadUS <= alignmentMaxSpanUS {
		payload, err = c.alignRequest(ctx, req, alignmentRetryPadUS, spoken)
		if err != nil {
			return nil, 0, err
		}
		// Only the successful wider window is a valid basis for bounds checks.
		contextPadUS = alignmentRetryPadUS
	}
	if payload.State != "valid" {
		return nil, 0, fmt.Errorf("alignment: service state %q: %s", payload.State, payload.Error)
	}
	expected := normalizedTokens(req.Text)
	filtered := make([]spellWord, 0, len(payload.Words))
	for _, word := range payload.Words {
		if len(normalizedTokens(word.Text)) == 0 {
			continue // Ignore punctuation-only alignment artifacts, such as a standalone dash.
		}
		filtered = append(filtered, spellWord{Text: word.Text, Start: word.Start, End: word.End, Score: word.Score})
	}
	filtered, err = collapseSpelled(filtered, plan)
	if err != nil {
		return nil, 0, err
	}
	if len(expected) == 0 || len(filtered) != len(expected) {
		return nil, 0, fmt.Errorf("alignment: expected %d timed tokens, got %d", len(expected), len(filtered))
	}
	aligned := make([]Word, 0, len(filtered))
	outside := make([]bool, 0, len(filtered))
	floor, ceil := alignmentCueWindow(req, contextPadUS)
	prevEnd := int64(-1)
	firstOutside := -1
	for i, word := range filtered {
		if word.Start == nil || word.End == nil || !finite(*word.Start) || !finite(*word.End) {
			return nil, 0, fmt.Errorf("alignment: token %d has no finite timing", i)
		}
		text := strings.TrimSpace(word.Text)
		if got := normalizedTokens(text); len(got) != 1 || got[0] != expected[i] {
			return nil, 0, fmt.Errorf("alignment: token %d does not match supplied cue", i)
		}
		startUS, endUS := int64(math.Round(*word.Start*1e6)), int64(math.Round(*word.End*1e6))
		// Order is against the previous token, not the cue floor. A first
		// token in the pad is outside the window; that must not hide a later
		// token that landed on the cue.
		if startUS < 0 || endUS <= startUS || (prevEnd >= 0 && startUS < prevEnd) {
			return nil, 0, fmt.Errorf("alignment: token %d timing is outside or out of order", i)
		}
		past := startUS < floor || endUS > ceil
		if past && firstOutside < 0 {
			firstOutside = i
		}
		var score *float64
		if word.Score != nil && finite(*word.Score) {
			value := *word.Score
			score = &value
		}
		aligned = append(aligned, Word{Text: text, StartUS: startUS, EndUS: endUS, Score: score})
		outside = append(outside, past)
		prevEnd = endUS
	}
	if firstOutside >= 0 {
		return nil, 0, &CueWindowError{Index: firstOutside, Words: aligned, Outside: outside}
	}
	return aligned, contextPadUS, nil
}

// splitAlignmentRequest divides a cue the aligner would reject into windows of
// at most 110 seconds. Tokens are shared in proportion to each window.
// One token cannot be split, so a single token that still exceeds the window
// keeps the existing bounds error. Known timings stay on the original request.
func splitAlignmentRequest(req Request) ([]Request, error) {
	tokens := alignmentSplitTokens(req.Text)
	span := req.EndUS - req.StartUS
	if len(tokens) == 0 || span/int64(len(tokens)) > alignmentMaxContentUS {
		return nil, errors.New("alignment: invalid source cue bounds")
	}
	chunks := []Request{}
	tokenAt := 0
	cursor := req.StartUS
	for tokenAt < len(tokens) {
		remainTokens := len(tokens) - tokenAt
		remainSpan := req.EndUS - cursor
		if remainSpan <= 0 {
			return nil, errors.New("alignment: invalid source cue bounds")
		}
		takeSpan := remainSpan
		if takeSpan > alignmentMaxContentUS {
			takeSpan = alignmentMaxContentUS
		}
		take := int(math.Round(float64(remainTokens) * float64(takeSpan) / float64(remainSpan)))
		if take < 1 {
			take = 1
		}
		if take > remainTokens {
			take = remainTokens
		}
		if takeSpan < remainSpan && take == remainTokens {
			take = remainTokens - 1
		}
		if take < 1 {
			return nil, errors.New("alignment: invalid source cue bounds")
		}
		end := cursor + takeSpan
		if takeSpan == remainSpan {
			end = req.EndUS
		}
		chunks = append(chunks, Request{
			AudioPath: req.AudioPath,
			Text:      strings.Join(tokens[tokenAt:tokenAt+take], " "),
			Language:  req.Language,
			StartUS:   cursor,
			EndUS:     end,
		})
		tokenAt += take
		cursor = end
	}
	if cursor != req.EndUS || tokenAt != len(tokens) {
		return nil, errors.New("alignment: invalid source cue bounds")
	}
	return chunks, nil
}

// Measure returns acoustic token intervals from one specific extraction window.
// Independent measurements must use their requested padding, including zero.
func (c Client) Measure(ctx context.Context, req Request, padUS int64) ([]Word, error) {
	words, _, err := c.alignPartialPadded(ctx, req, padUS, false)
	return words, err
}

// AlignPartial returns real monotonic token timings from WhisperX and allows
// non-target tokens to remain Untimed when the service reports partial_unalignable.
// Callers that require specific tokens (such as flagged censor words) must still
// verify those tokens are timed before persisting or using the result.
func (c Client) AlignPartial(ctx context.Context, req Request) (Result, error) {
	if strings.TrimSpace(c.URL) == "" || strings.TrimSpace(req.AudioPath) == "" || strings.TrimSpace(req.Text) == "" || strings.TrimSpace(req.Language) == "" {
		return Result{}, errors.New("alignment: missing endpoint or cue input")
	}
	if req.StartUS < 0 || req.EndUS <= req.StartUS {
		return Result{}, errors.New("alignment: invalid source cue bounds")
	}
	if req.EndUS-req.StartUS+2*alignmentContextPadUS <= alignmentMaxSpanUS {
		words, _, err := c.alignWindowPartial(ctx, req)
		if err != nil {
			return Result{}, err
		}
		return Result{Words: words}, nil
	}
	chunks, err := splitAlignmentRequest(req)
	if err != nil {
		return Result{}, err
	}
	aligned := make([]Word, 0, len(normalizedTokens(req.Text)))
	prevEnd := int64(-1)
	for _, chunk := range chunks {
		words, _, err := c.alignWindowPartial(ctx, chunk)
		if err != nil {
			return Result{}, err
		}
		if len(words) == 0 {
			return Result{}, errors.New("alignment: chunk returned no words")
		}
		for i := range words {
			if words[i].Untimed {
				continue
			}
			if prevEnd >= 0 && words[i].StartUS < prevEnd {
				words[i].Untimed = true
				words[i].StartUS, words[i].EndUS = 0, 0
				continue
			}
			prevEnd = words[i].EndUS
		}
		aligned = append(aligned, words...)
	}
	return Result{Words: aligned}, nil
}

func (c Client) alignWindowPartial(ctx context.Context, req Request) ([]Word, int64, error) {
	return c.alignPartialPadded(ctx, req, alignmentContextPadUS, true)
}

func (c Client) alignPartialPadded(ctx context.Context, req Request, contextPadUS int64, retry bool) ([]Word, int64, error) {
	if req.StartUS < 0 || req.EndUS <= req.StartUS || req.EndUS-req.StartUS+2*contextPadUS > alignmentMaxSpanUS {
		return nil, 0, errors.New("alignment: invalid source cue bounds")
	}
	spoken, plan := spellAlignment(req.Text)
	payload, err := c.alignRequest(ctx, req, contextPadUS, spoken)
	if err != nil {
		return nil, 0, err
	}
	if retry && payload.State == "partial_unalignable" && req.EndUS-req.StartUS+2*alignmentRetryPadUS <= alignmentMaxSpanUS {
		retryPayload, retryErr := c.alignRequest(ctx, req, alignmentRetryPadUS, spoken)
		if retryErr != nil {
			return nil, 0, retryErr
		}
		if retryPayload.State == "valid" || (retryPayload.State == "partial_unalignable" && len(retryPayload.Words) >= len(payload.Words)) {
			payload = retryPayload
			contextPadUS = alignmentRetryPadUS
		}
	}
	if payload.State != "valid" && payload.State != "partial_unalignable" {
		return nil, 0, fmt.Errorf("alignment: service state %q: %s", payload.State, payload.Error)
	}
	expected := normalizedTokens(req.Text)
	filtered := make([]spellWord, 0, len(payload.Words))
	for _, word := range payload.Words {
		if len(normalizedTokens(word.Text)) == 0 {
			continue
		}
		filtered = append(filtered, spellWord{Text: word.Text, Start: word.Start, End: word.End, Score: word.Score})
	}
	filtered, err = collapseSpelled(filtered, plan)
	if err != nil {
		return nil, 0, err
	}
	if len(expected) == 0 || len(filtered) != len(expected) {
		return nil, 0, fmt.Errorf("alignment: expected %d timed tokens, got %d", len(expected), len(filtered))
	}
	aligned := make([]Word, 0, len(filtered))
	floor, ceil := alignmentCueWindow(req, contextPadUS)
	prevEnd := floor
	timedCount := 0
	for i, word := range filtered {
		text := strings.TrimSpace(word.Text)
		if got := normalizedTokens(text); len(got) != 1 || got[0] != expected[i] {
			return nil, 0, fmt.Errorf("alignment: token %d does not match supplied cue", i)
		}
		if word.Start == nil || word.End == nil || !finite(*word.Start) || !finite(*word.End) {
			aligned = append(aligned, Word{Text: text, Untimed: true})
			continue
		}
		startUS, endUS := int64(math.Round(*word.Start*1e6)), int64(math.Round(*word.End*1e6))
		if startUS < floor || endUS > ceil || startUS < prevEnd || endUS <= startUS || startUS < 0 {
			aligned = append(aligned, Word{Text: text, Untimed: true})
			continue
		}
		var score *float64
		if word.Score != nil && finite(*word.Score) {
			value := *word.Score
			score = &value
		}
		aligned = append(aligned, Word{Text: text, StartUS: startUS, EndUS: endUS, Score: score})
		prevEnd = endUS
		timedCount++
	}
	if timedCount == 0 {
		return nil, 0, fmt.Errorf("alignment: service state %q returned no usable word timings", payload.State)
	}
	return aligned, contextPadUS, nil
}

type playbackPriorityKey struct{}

// WithPlaybackPriority marks a request blocking playback or an export. Batch
// repairs use the same model and measurements without taking this lane.
func WithPlaybackPriority(ctx context.Context) context.Context {
	return context.WithValue(ctx, playbackPriorityKey{}, true)
}

// Both inference endpoints are read-only. A sidecar restart should cost one
// window, not a failed export attempt. Never replay a model disagreement.
func (c Client) infer(client *http.Client, req *http.Request) (*http.Response, error) {
	lane := "bulk"
	if req.Context().Value(playbackPriorityKey{}) == true {
		lane = "playback"
		req.Header.Set("X-Rewind-Alignment-Priority", lane)
	}
	ctx, finish := observability.Start(req.Context(), "alignment.inference",
		attribute.String("alignment.priority", lane),
		attribute.String("alignment.operation", req.URL.Path))
	for attempt := 0; ; attempt++ {
		resp, err := client.Do(req.WithContext(ctx))
		var dns *net.DNSError
		unavailable := errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
			errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || errors.As(err, &dns)
		if err == nil {
			if ms, e := strconv.ParseInt(resp.Header.Get("X-Rewind-Alignment-Wait-Ms"), 10, 64); e == nil && ms >= 0 {
				trace.SpanFromContext(ctx).SetAttributes(attribute.Int64("alignment.queue_ms", ms))
			}
			if source := resp.Header.Get("X-Rewind-Alignment-Audio"); source == "pcm" || source == "ffmpeg" {
				trace.SpanFromContext(ctx).SetAttributes(attribute.String("alignment.audio", source))
			}
			unavailable = resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable ||
				resp.StatusCode == http.StatusGatewayTimeout
		}
		if !unavailable || attempt != 0 || ctx.Err() != nil || req.GetBody == nil {
			if err != nil {
				finish(errors.New("alignment transport error"))
			} else if resp.StatusCode != http.StatusOK {
				finish(fmt.Errorf("alignment HTTP %d", resp.StatusCode))
			} else {
				finish(nil)
			}
			return resp, err
		}
		if resp != nil {
			resp.Body.Close()
		}
		trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("alignment.wait_for_restart", true))
		if err := c.WaitReady(ctx); err != nil {
			finish(err)
			return nil, err
		}
		req = req.Clone(ctx)
		req.Body, err = req.GetBody()
		if err != nil {
			finish(err)
			return nil, err
		}
	}
}

func (c Client) alignRequest(ctx context.Context, req Request, padUS int64, text string) (responseJSON, error) {
	body, err := json.Marshal(requestJSON{
		AudioPath: req.AudioPath, Text: text, Language: normalizeAlignLanguage(req.Language),
		Start: float64(req.StartUS) / 1e6, End: float64(req.EndUS) / 1e6, Pad: float64(padUS) / 1e6,
	})
	if err != nil {
		return responseJSON{}, fmt.Errorf("alignment: encode request: %w", err)
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Minute}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/align", bytes.NewReader(body))
	if err != nil {
		return responseJSON{}, fmt.Errorf("alignment: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.infer(httpClient, httpReq)
	if err != nil {
		return responseJSON{}, fmt.Errorf("alignment: request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return responseJSON{}, fmt.Errorf("alignment: service returned HTTP %d", resp.StatusCode)
	}
	var payload responseJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return responseJSON{}, fmt.Errorf("alignment: decode response: %w", err)
	}
	return payload, nil
}

func mergeKnown(req Request, expected []string, aligned []Word, contextPadUS int64) (Result, error) {
	positions := make([]int, 0, len(req.Known))
	next := 0
	prevKnownEnd := int64(-1)
	floor, ceil := alignmentCueWindow(req, contextPadUS)
	for _, known := range req.Known {
		tokens := normalizedTokens(known.Text)
		if len(tokens) != 1 || known.EndUS <= known.StartUS || known.StartUS < floor || known.EndUS > ceil || known.StartUS < prevKnownEnd {
			return Result{}, errors.New("alignment: existing timed word is invalid")
		}
		found := -1
		bestDelta := int64(750_001)
		for i := next; i < len(expected); i++ {
			if expected[i] == tokens[0] {
				delta := abs64(aligned[i].StartUS-known.StartUS) + abs64(aligned[i].EndUS-known.EndUS)
				if delta < bestDelta {
					bestDelta = delta
					found = i
				}
			}
		}
		if found < 0 || abs64(aligned[found].StartUS-known.StartUS) > 750_000 || abs64(aligned[found].EndUS-known.EndUS) > 750_000 {
			return Result{}, errors.New("alignment: existing timed words do not match cue text in order")
		}
		positions = append(positions, found)
		next = found + 1
		prevKnownEnd = known.EndUS
	}
	result := Result{Words: append([]Word(nil), aligned...)}
	for i, pos := range positions {
		// Preserve the exact stored timing and score for words already aligned.
		result.Words[pos] = req.Known[i]
	}
	prevEnd := floor
	for i, word := range result.Words {
		if word.StartUS < floor || word.EndUS > ceil {
			return Result{}, fmt.Errorf("alignment: merged token %d is outside the cue", i)
		}
		if word.StartUS < prevEnd || word.StartUS < 0 || word.EndUS <= word.StartUS {
			return Result{}, fmt.Errorf("alignment: merged token %d timing is outside or out of order", i)
		}
		prevEnd = word.EndUS
	}
	return result, nil
}

// alignmentCueWindow is the source-time span a word may occupy. The pad is
// only audio context. It must not widen this span, or a forced alignment of
// the cue onto earlier speech in the pad becomes the bleep.
func alignmentCueWindow(req Request, padUS int64) (floor, ceil int64) {
	slack := alignmentWordSlackUS
	if padUS < slack {
		slack = padUS
	}
	floor = req.StartUS - slack
	if floor < 0 {
		floor = 0
	}
	return floor, req.EndUS + slack
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func normalizedTokens(text string) []string {
	return tokenPattern.FindAllString(strings.ToLower(normalizeApostrophes(text)), -1)
}

func normalizeApostrophes(text string) string {
	return strings.NewReplacer("\u2019", "'", "\u2018", "'").Replace(text)
}

func normalizeAlignLanguage(lang string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(lang), "_", "-")
	if cleaned == "" {
		return ""
	}
	base, _, _ := strings.Cut(cleaned, "-")
	base = strings.ToLower(strings.TrimSpace(base))
	if base == "und" {
		return ""
	}
	return base
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
