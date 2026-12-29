package ingest

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// previewStepSeconds matches the default preview clip length. ffmpeg -progress
// out_time is divided by this to produce a percent for that step.
const previewStepSeconds = 6

// ingestHeartbeatEvery is how often a running job writes updated_at and progress.
// Recovery treats 5 minutes without a write as a dead worker.
const ingestHeartbeatEvery = 30 * time.Second

type ingestProgressState struct {
	mu       sync.Mutex
	step     string
	percent  float64
	expected float64
}

type ingestProgressKey struct{}

func withIngestProgress(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(ingestProgressKey{}).(*ingestProgressState); ok {
		return ctx
	}
	return context.WithValue(ctx, ingestProgressKey{}, &ingestProgressState{})
}

func progressState(ctx context.Context) *ingestProgressState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(ingestProgressKey{}).(*ingestProgressState)
	return st
}

// setIngestStep records the current asset step and the ffmpeg output length
// that -progress out_time is measured against. expectedSeconds 0 leaves the
// percent at 0 until the step finishes.
func setIngestStep(ctx context.Context, step string, expectedSeconds float64) {
	st := progressState(ctx)
	if st == nil {
		return
	}
	if expectedSeconds < 0 {
		expectedSeconds = 0
	}
	st.mu.Lock()
	st.step = step
	st.expected = expectedSeconds
	st.percent = 0
	st.mu.Unlock()
}

func setIngestPercent(ctx context.Context, percent float64) {
	st := progressState(ctx)
	if st == nil {
		return
	}
	st.mu.Lock()
	st.percent = clampPercent(percent)
	st.mu.Unlock()
}

func noteFFmpegProgress(ctx context.Context, p ffmpeg.Progress) {
	st := progressState(ctx)
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.expected <= 0 {
		return
	}
	pct := p.OutTimeSeconds() / st.expected * 100
	if p.Progress == "end" {
		pct = 100
	}
	st.percent = clampPercent(pct)
}

func clampPercent(percent float64) float64 {
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}

func ingestProgressJSON(ctx context.Context) []byte {
	step := ""
	percent := 0.0
	if st := progressState(ctx); st != nil {
		st.mu.Lock()
		step, percent = st.step, st.percent
		st.mu.Unlock()
	}
	b, err := json.Marshal(map[string]any{
		"step":    step,
		"percent": percent,
	})
	if err != nil {
		return []byte(`{"step":"","percent":0}`)
	}
	return b
}

// ParseIngestProgress reads a progress payload written by the ingest heartbeat.
func ParseIngestProgress(raw []byte) (step string, percent float64, ok bool) {
	if len(raw) == 0 {
		return "", 0, false
	}
	var body struct {
		Step    string  `json:"step"`
		Percent float64 `json:"percent"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", 0, false
	}
	if body.Step == "" {
		return "", body.Percent, false
	}
	return body.Step, clampPercent(body.Percent), true
}

func ingestDuration(seconds *int32) float64 {
	if seconds == nil || *seconds <= 0 {
		return 0
	}
	return float64(*seconds)
}

// assetRegenSteps is the work order for one asset job.
// Scope "all" publishes the streams manifest before thumbnails, preview,
// waveform, captions, and seek.
func assetRegenSteps(scope string) []string {
	if scope == "" || scope == "all" {
		return AssetScopeNames()
	}
	return []string{scope}
}
