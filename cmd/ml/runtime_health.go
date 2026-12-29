package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/pkg/archive"
)

const (
	textclsHealthInterval = 15 * time.Second
	// textclsStartupGrace is how long a live child may refuse /health before a
	// restart. onnxruntime import plus lifespan is slower than the first probe.
	textclsStartupGrace = 45 * time.Second
	textclsMaxRestarts  = int(archive.RuntimeFailureCap)
	// textclsCapResetAfter is how long a probe must stay up before the restart
	// cap is spent. A crash that only answers /health once does not get a new budget.
	textclsCapResetAfter = 2 * time.Minute
	runtimeProbeTimeout  = 2 * time.Second
)

// errTextclsExhausted is a down sidecar whose restart cap is spent.
// mlJobOutcome records failed instead of another waiting_model.
var errTextclsExhausted = errors.New("textcls runtime is down")

type textclsExhaustedError struct{ reason string }

func (e textclsExhaustedError) Error() string { return e.reason }

func (e textclsExhaustedError) Is(target error) bool { return target == errTextclsExhausted }

// textclsGate is the probe decision for sentiment and toxicity jobs.
type textclsGate struct {
	Known          bool
	Up             bool
	Attempts       int
	MaxAttempts    int
	Restarting     bool
	DownFor        time.Duration
	HealthInterval time.Duration
	ProbeError     string
}

var (
	textclsStateMu sync.Mutex
	textclsState   textclsGate

	textclsProcMu    sync.Mutex
	textclsCmd       *exec.Cmd
	textclsStartedAt time.Time

	textclsRestartFlying atomic.Bool
	runtimeHealth        atomic.Value // archive.RuntimeHealthView
)

func installRuntimeHealthHandler() {
	publishRuntimeHealth(archive.RuntimeHealthViewFrom(nil, time.Now()))
	modelruntime.HealthHandler = http.HandlerFunc(serveRuntimeHealth)
}

func publishRuntimeHealth(view archive.RuntimeHealthView) {
	runtimeHealth.Store(view)
}

func currentHealthView() archive.RuntimeHealthView {
	view, _ := runtimeHealth.Load().(archive.RuntimeHealthView)
	if len(view.Runtimes) == 0 {
		return archive.RuntimeHealthViewFrom(nil, time.Now())
	}
	return view
}

func serveRuntimeHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	view := currentHealthView()
	annotateWhisperHealth(&view)
	_ = json.NewEncoder(w).Encode(view)
}

func setTextclsGate(g textclsGate) {
	textclsStateMu.Lock()
	textclsState = g
	textclsStateMu.Unlock()
}

func currentTextclsGate() textclsGate {
	textclsStateMu.Lock()
	defer textclsStateMu.Unlock()
	return textclsState
}

// textclsJobStatus parks jobs while the sidecar is down, even after its restart
// budget is exhausted. A later successful probe releases only runtime-parked rows.
func textclsJobStatus(g textclsGate) (status, lastError string, apply bool) {
	if !g.Known || g.Up {
		return "", "", false
	}
	reason := downError("textcls", g.ProbeError)
	return "waiting_model", reason, true
}

func downError(name, probeErr string) string {
	probeErr = strings.TrimSpace(probeErr)
	if probeErr == "" {
		return name + " runtime is down"
	}
	if strings.Contains(strings.ToLower(probeErr), "runtime is down") {
		return probeErr
	}
	return name + " runtime is down: " + probeErr
}

// textclsUnavailable fails or parks a sentiment/toxicity job from the latest probe.
// A nil return means this process has not seen the sidecar down.
func textclsUnavailable() error {
	status, last, apply := textclsJobStatus(currentTextclsGate())
	if !apply {
		return nil
	}
	if status == "failed" {
		return textclsExhaustedError{reason: last}
	}
	if strings.TrimSpace(last) == "" {
		last = "textcls runtime is down"
	}
	return fmt.Errorf("%w: %s", mlcore.ErrWaitingModel, last)
}

type probeHit struct {
	status string
	err    string
}

// probeHTTP reports up only when the health URL returns a 2xx response.
// A refused connection is down, with the dial error preserved.
func probeHTTP(ctx context.Context, client *http.Client, rawURL, token string) (string, string) {
	if client == nil {
		client = &http.Client{Timeout: runtimeProbeTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "down", err.Error()
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "down", err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "down", fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return "up", ""
}

func healthURL(base, path string) string {
	return strings.TrimRight(base, "/") + path
}

type runtimeProbe struct {
	name  string
	probe func(context.Context) (string, string)
}

func runtimeProbes(ctx context.Context) []runtimeProbe {
	textclsURL := healthURL(envOr("TEXTCLS_URL", "http://127.0.0.1:3004"), "/health")
	ollamaURL := healthURL(envOr("OLLAMA_HOST", "http://127.0.0.1:11434"), "/api/tags")
	visionURL := healthURL(envOr("VISION_URL", "http://127.0.0.1:3003"), "/ping")
	diarizeURL := healthURL(envOr("DIARIZE_URL", "http://127.0.0.1:3005"), "/health")
	audioURL := healthURL(envOr("AUDIO_EVENTS_URL", "http://127.0.0.1:3006"), "/health")
	return []runtimeProbe{
		{name: "textcls", probe: func(c context.Context) (string, string) {
			return probeHTTP(c, nil, textclsURL, os.Getenv("TEXTCLS_TOKEN"))
		}},
		{name: "ollama", probe: func(c context.Context) (string, string) {
			return probeHTTP(c, nil, ollamaURL, "")
		}},
		{name: "vision", probe: func(c context.Context) (string, string) {
			return probeHTTP(c, nil, visionURL, os.Getenv("VISION_TOKEN"))
		}},
		{name: "diarize", probe: func(c context.Context) (string, string) {
			if !diarize.Enabled(ctx) {
				return "up", ""
			}
			return probeHTTP(c, nil, diarizeURL, os.Getenv("DIARIZE_TOKEN"))
		}},
		{name: "audio_events", probe: func(c context.Context) (string, string) {
			if !audioevents.Enabled(ctx) {
				return "up", ""
			}
			return probeHTTP(c, nil, audioURL, os.Getenv("AUDIO_EVENTS_TOKEN"))
		}},
		{name: "whisper", probe: func(context.Context) (string, string) {
			return probeWhisperRuntime()
		}},
	}
}

func probeWhisperRuntime() (string, string) {
	detail := whisperRuntimeDetail()
	device := runtimecfg.Env(context.Background(), "WHISPER_DEVICE")
	if whisperGPUDevice(device) {
		// CUDA captions use the persistent pool. whisper-cli on PATH is not that pool.
		return classifyWhisperProbe(device, whisperPoolServing(), false, detail)
	}
	cmd := envOr("WHISPER_CMD", "whisper-cli")
	_, lookErr := exec.LookPath(cmd)
	cliFound := lookErr == nil
	if !cliFound {
		if _, statErr := os.Stat(cmd); statErr == nil {
			cliFound = true
			lookErr = nil
		}
	}
	status, msg := classifyWhisperProbe(device, false, cliFound, detail)
	if status == "down" && lookErr != nil {
		if detail != "" {
			msg = lookErr.Error() + "; " + detail
		} else {
			msg = lookErr.Error()
		}
	}
	return status, msg
}

// classifyWhisperProbe is the health decision. On CUDA, up means a server is
// accepting slices. A CLI binary does not count. On CPU, the CLI is the runtime.
func classifyWhisperProbe(device string, serving, cliFound bool, detail string) (string, string) {
	if whisperGPUDevice(device) {
		if serving {
			return "up", detail
		}
		msg := "pool has no server"
		if detail != "" {
			msg += "; " + detail
		}
		return "down", msg
	}
	if cliFound {
		return "up", detail
	}
	if detail != "" {
		return "down", detail
	}
	return "down", "whisper-cli not found"
}

func probeRuntimes(ctx context.Context) map[string]probeHit {
	probes := runtimeProbes(ctx)
	out := make(map[string]probeHit, len(probes))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, item := range probes {
		wg.Add(1)
		go func(item runtimeProbe) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, runtimeProbeTimeout)
			defer cancel()
			status, errText := item.probe(pctx)
			mu.Lock()
			out[item.name] = probeHit{status: status, err: errText}
			mu.Unlock()
		}(item)
	}
	wg.Wait()
	return out
}

func noteTextclsStarted(cmd *exec.Cmd) {
	textclsProcMu.Lock()
	textclsCmd = cmd
	textclsStartedAt = time.Now()
	textclsProcMu.Unlock()
}

func noteTextclsExited(cmd *exec.Cmd) {
	textclsProcMu.Lock()
	if textclsCmd == cmd {
		textclsCmd = nil
		textclsStartedAt = time.Time{}
	}
	textclsProcMu.Unlock()
}

func stopTextcls() {
	textclsProcMu.Lock()
	cmd := textclsCmd
	textclsCmd = nil
	textclsStartedAt = time.Time{}
	textclsProcMu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// textclsBooting reports a tracked child that has not exited and is younger
// than textclsStartupGrace. Exit clears the start time, so a dead child is not booting.
func textclsBooting(now time.Time) bool {
	textclsProcMu.Lock()
	defer textclsProcMu.Unlock()
	if textclsCmd == nil || textclsCmd.Process == nil || textclsStartedAt.IsZero() {
		return false
	}
	return now.Sub(textclsStartedAt) < textclsStartupGrace
}

// restartTextclsProcess starts the sidecar the same way main does, after
// stopping a hung process. A remote URL or missing app dir returns false
// and does not spawn another process.
func restartTextclsProcess(ctx context.Context) bool {
	if !localHTTPHost(envOr("TEXTCLS_URL", "http://127.0.0.1:3004")) {
		return false
	}
	stopTextcls()
	if err := ensureTextcls(ctx, envOr("RUNTIME_DIR", defaultRuntimeDir)); err != nil {
		slog.Warn("textcls runtime", "error", err)
		return false
	}
	ensureTextclsModels(ctx)
	return maybeStartTextcls(ctx)
}

type textclsLoop struct {
	attempts        int
	backoff         time.Duration
	downSince       time.Time
	upSince         time.Time
	nextRestart     time.Time
	loggedExhausted bool
}

func newTextclsLoop() textclsLoop {
	return textclsLoop{backoff: 5 * time.Second}
}

// stepTextclsLoop decides one health tick. spawn is a restart under the cap.
// clearCap is a sustained up, which is the only time the stored count resets.
// A down tick after the cap does not spawn, even if the process just started
// or the last probe was briefly up. booting is a live child younger than
// textclsStartupGrace: a down probe then does not spawn, spend an attempt,
// or count a restart failure. The probe error is still reported.
func stepTextclsLoop(s textclsLoop, now time.Time, up bool, probeErr string, flying bool, stored int32, booting bool) (textclsLoop, textclsGate, bool, bool, bool) {
	if s.backoff < 5*time.Second {
		s.backoff = 5 * time.Second
	}
	gate := textclsGate{MaxAttempts: textclsMaxRestarts, HealthInterval: textclsHealthInterval}
	if up {
		if s.upSince.IsZero() {
			s.upSince = now
		}
		gate.Known = true
		gate.Up = true
		if now.Sub(s.upSince) >= textclsCapResetAfter {
			return newTextclsLoop(), gate, false, false, true
		}
		return s, gate, false, false, false
	}
	// A single timeout from a previously responsive process can be load or
	// a slow mount. Use the next probe to distinguish it from a hung child.
	firstSlowProbe := !s.upSince.IsZero() && strings.Contains(probeErr, "context deadline exceeded")
	s.upSince = time.Time{}
	if s.downSince.IsZero() {
		s.downSince = now
	}
	if booting || firstSlowProbe {
		gate.Known = true
		gate.Attempts = s.attempts
		gate.DownFor = now.Sub(s.downSince)
		gate.ProbeError = probeErr
		return s, gate, false, false, false
	}
	eff := s.attempts
	if stored > int32(eff) {
		eff = int(stored)
	}
	due := s.nextRestart.IsZero() || !now.Before(s.nextRestart)
	spawn := false
	justExhausted := false
	if due && !flying && eff < textclsMaxRestarts {
		s.attempts = eff + 1
		spawn = true
		s.nextRestart = now.Add(s.backoff)
		s.backoff = nextRestartDelay(s.backoff)
	} else {
		s.attempts = eff
		if due && !flying && eff >= textclsMaxRestarts && !s.loggedExhausted {
			s.loggedExhausted = true
			justExhausted = true
		}
	}
	// The attempt that just started, or is still inside its backoff, stays
	// waiting_model. After that window the cap is spent and the job fails.
	inWindow := flying || spawn || (s.attempts > 0 && s.attempts <= textclsMaxRestarts && !s.nextRestart.IsZero() && now.Before(s.nextRestart))
	gate.Known = true
	gate.Attempts = s.attempts
	gate.Restarting = inWindow
	gate.DownFor = now.Sub(s.downSince)
	gate.ProbeError = probeErr
	return s, gate, spawn, justExhausted, false
}

func textclsStoredFailures(ctx context.Context, dbc *db.DatabaseConnection) int32 {
	if dbc == nil {
		return 0
	}
	n, err := archive.TextclsFailureCount(ctx, dbc)
	if err != nil {
		slog.Warn("textcls failure count", "error", err)
		return 0
	}
	return n
}

func runTextclsSupervisor(ctx context.Context, dbc *db.DatabaseConnection) {
	state := newTextclsLoop()
	for ctx.Err() == nil {
		results := probeRuntimes(ctx)
		now := time.Now()
		up := results["textcls"].status == "up"
		var gate textclsGate
		var spawn, justExhausted, clearCap bool
		state, gate, spawn, justExhausted, clearCap = stepTextclsLoop(state, now, up, results["textcls"].err, textclsRestartFlying.Load(), textclsStoredFailures(ctx, dbc), textclsBooting(now))
		if spawn {
			slog.Warn("textcls health failed; restarting", "attempt", state.attempts, "max", textclsMaxRestarts, "error", results["textcls"].err)
			textclsRestartFlying.Store(true)
		} else if justExhausted {
			slog.Error("textcls restart attempts exhausted", "attempts", state.attempts, "error", results["textcls"].err)
		}
		// Stamp every health interval, before the start returns. A venv install
		// must not leave a new job in waiting_model with an empty error.
		setTextclsGate(gate)
		publishAndRecord(ctx, dbc, results, gate, spawn, clearCap)
		if spawn {
			attempt := state.attempts
			go func() {
				defer textclsRestartFlying.Store(false)
				if !restartTextclsProcess(ctx) {
					slog.Warn("textcls restart did not start a process", "attempt", attempt)
				}
			}()
		}
		if !sleepCtx(ctx, textclsHealthInterval) {
			return
		}
	}
}

func publishAndRecord(ctx context.Context, dbc *db.DatabaseConnection, results map[string]probeHit, gate textclsGate, countRestart, clearCap bool) {
	obs, jobs := observationsFrom(results, gate, countRestart, clearCap)
	publishRuntimeHealth(archive.RuntimeHealthViewFrom(observationRows(obs), time.Now()))
	if dbc == nil {
		return
	}
	if err := archive.RecordRuntimeHealth(ctx, dbc, obs, jobs); err != nil {
		slog.Warn("record runtime health", "error", err)
	}
}

func observationsFrom(results map[string]probeHit, gate textclsGate, countRestart, clearCap bool) ([]archive.RuntimeObservation, archive.RuntimeJobUpdate) {
	textcls := results["textcls"]
	obs := make([]archive.RuntimeObservation, 0, len(archive.CanonicalRuntimes)+2)
	add := func(name, status, errText string, count, resetCap bool) {
		if status != "up" {
			status = "down"
			errText = downError(name, errText)
			resetCap = false
		} else {
			errText = ""
			count = false
		}
		obs = append(obs, archive.RuntimeObservation{
			Name: name, Status: status, LastError: errText,
			CountFailure: count, ClearCap: resetCap,
		})
	}
	// Only the textcls row stores the restart cap. The other names share the probe.
	add("textcls", textcls.status, textcls.err, countRestart, clearCap)
	add("sentiment", textcls.status, textcls.err, false, false)
	add("toxicity", textcls.status, textcls.err, false, false)
	for _, name := range []string{"ollama", "vision", "diarize", "audio_events", "whisper"} {
		hit := results[name]
		if hit.status == "" {
			hit = probeHit{status: "down", err: "health not reported"}
		}
		add(name, hit.status, hit.err, false, false)
	}
	return obs, archive.RuntimeJobUpdate{}
}

func observationRows(obs []archive.RuntimeObservation) []*db.MlRuntimeHealth {
	rows := make([]*db.MlRuntimeHealth, 0, len(obs))
	for _, ob := range obs {
		rows = append(rows, &db.MlRuntimeHealth{Kind: ob.Name, LastError: ob.LastError})
	}
	return rows
}
