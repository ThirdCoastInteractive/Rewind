package encode

import (
	"math"
	"strconv"
	"strings"
	"time"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// ExportStage identifies the active phase of a queued export.
type ExportStage string

const (
	ExportStageRender   ExportStage = "render"
	ExportStageFinalize ExportStage = "finalize"
	ExportStageUpload   ExportStage = "upload"
)

// ExportProgress is the worker's stage-aware, UI-ready progress snapshot.
type ExportProgress struct {
	Stage      ExportStage
	OutUS      int64
	Speed      *float32
	Percent    int32
	LastUpdate time.Time
}

// ProgressFromFFmpeg maps an ffmpeg progress record onto an expected duration.
// Render progress stops at 99; callers set 100 only after the ready transition.
func ProgressFromFFmpeg(p ffmpeg.Progress, expectedUS int64, now time.Time) ExportProgress {
	if now.IsZero() {
		now = time.Now()
	}
	out := p.OutTimeUS
	if out < 0 {
		out = 0
	}
	pct := int32(0)
	if expectedUS > 0 {
		pct = int32(math.Min(99, math.Max(0, float64(out)*100/float64(expectedUS))))
	}
	var speed *float32
	if raw := strings.TrimSuffix(strings.TrimSpace(p.Speed), "x"); raw != "" {
		if n, err := strconv.ParseFloat(raw, 32); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 {
			v := float32(n)
			speed = &v
		}
	}
	return ExportProgress{Stage: ExportStageRender, OutUS: out, Speed: speed, Percent: pct, LastUpdate: now}
}

// ProgressWriteDue allows at most one progress persistence per second.
func ProgressWriteDue(last, now time.Time) bool {
	return last.IsZero() || now.Sub(last) >= time.Second
}

// ProgressETASeconds returns remaining wall time when speed is known and positive.
func ProgressETASeconds(expectedUS, outUS int64, speed *float32) *int64 {
	if expectedUS <= outUS || speed == nil || *speed <= 0 {
		return nil
	}
	seconds := int64(math.Ceil(float64(expectedUS-outUS) / (float64(*speed) * 1_000_000)))
	return &seconds
}
