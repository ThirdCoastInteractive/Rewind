package contextwindow

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	// MinCoverage is the fraction of the transcript timeline context windows must cover.
	MinCoverage = 0.95

	CauseMissing = "context_windows_missing"
	CausePartial = "context_windows_partial"
)

// Span is one window interval in seconds.
type Span struct {
	Start float64
	End   float64
}

// Coverage is context-window coverage of the transcript timeline.
// Cause is empty when Ready is true.
type Coverage struct {
	DurationS float64
	CoveredS  float64
	Ratio     float64
	Windows   int
	Ready     bool
	Cause     string
}

// JobSnap is the part of an ML job the coverage enqueue decision needs.
type JobSnap struct {
	ID             string
	Kind           string
	Status         string
	TranscriptHash string
}

// EnqueuePlan says whether short coverage needs a new context-window job.
// KeepID is an in-flight job. It is never a succeeded job id.
type EnqueuePlan struct {
	Create bool
	KeepID string
}

// WindowSpans returns non-stale chapter windows. Shorts sit inside a chapter.
func WindowSpans(rows []*db.ContextWindow) []Span {
	out := make([]Span, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.Stale || row.Kind == "short" {
			continue
		}
		out = append(out, Span{Start: row.StartTs, End: row.EndTs})
	}
	return out
}

type coverageReader interface {
	ListContextWindowsByVideo(context.Context, pgtype.UUID) ([]*db.ContextWindow, error)
	ListProcessingDeadzones(context.Context, pgtype.UUID) ([]*db.VideoProcessingDeadzone, error)
}

// MeasureVideo uses the same processing exclusions for clip readiness and
// gap recovery that the chapter generator uses at publication.
func MeasureVideo(ctx context.Context, q coverageReader, videoID pgtype.UUID, cues, coverageJSON []byte) (Coverage, error) {
	rows, err := q.ListContextWindowsByVideo(ctx, videoID)
	if err != nil {
		return Coverage{}, err
	}
	zones, err := q.ListProcessingDeadzones(ctx, videoID)
	if err != nil {
		return Coverage{}, err
	}
	skipped := make([]Span, 0, len(zones))
	for _, z := range zones {
		if z != nil {
			skipped = append(skipped, Span{Start: z.StartSeconds, End: z.EndSeconds})
		}
	}
	return MeasureExcluding(cues, coverageJSON, WindowSpans(rows), skipped), nil
}

// Measure reports coverage of the entire transcript timeline.
func Measure(cues, coverageJSON []byte, windows []Span) Coverage {
	return MeasureExcluding(cues, coverageJSON, windows, nil)
}

// MeasureExcluding measures only eligible time through the last cue or stored
// coverage end. Windows spanning a skip receive no credit for the skipped time.
func MeasureExcluding(cues, coverageJSON []byte, windows, skipped []Span) Coverage {
	return measureTimeline(transcriptDuration(cues, coverageJSON), windows, skipped)
}

// MeasureFromCueEnd uses a stored maximum cue end without decoding the original
// transcript. Stored ranges may extend past the final spoken line.
func MeasureFromCueEnd(cueEnd float64, coverageJSON []byte, windows, skipped []Span) Coverage {
	return measureTimeline(max(cueEnd, coverageEnd(coverageJSON)), windows, skipped)
}

func measureTimeline(duration float64, windows, skipped []Span) Coverage {
	if duration <= 0 {
		return Coverage{Cause: CauseMissing}
	}
	windowsN := 0
	for _, sp := range windows {
		if validSpan(sp) {
			windowsN++
		}
	}
	// |windows minus skips| = |windows union skips| - |skips|. Both
	// unions are clipped to the original timeline before subtracting.
	skipS := unionSeconds(skipped, duration)
	if len(skipped) > 0 {
		windows = slices.Concat(windows, skipped)
	}
	covered := max(0, unionSeconds(windows, duration)-skipS)
	duration = max(0, duration-skipS)
	ratio := 0.0
	if duration > 0 {
		ratio = covered / duration
		if ratio > 1 {
			ratio = 1
		}
	}
	ready := duration > 0 && ratio+1e-9 >= MinCoverage
	cause := ""
	if !ready {
		if covered <= 0 {
			cause = CauseMissing
		} else {
			cause = CausePartial
		}
	}
	return Coverage{
		DurationS: duration,
		CoveredS:  covered,
		Ratio:     ratio,
		Windows:   windowsN,
		Ready:     ready,
		Cause:     cause,
	}
}

// PlanEnqueue chooses a new context-window job when coverage is short.
// An in-flight job is kept. A succeeded job is not reused.
func PlanEnqueue(cov Coverage, transcriptHash string, jobs []JobSnap) EnqueuePlan {
	if cov.Ready {
		return EnqueuePlan{}
	}
	for _, job := range jobs {
		if job.Kind == plugin.KindContext && job.ID != "" && contextJobActive(job.Status) {
			return EnqueuePlan{KeepID: job.ID}
		}
	}
	// A terminal failure for this transcript fingerprint must not be bypassed
	// by maintenance creating endless fresh retry rows. Explicit retry remains
	// available through the normal operator path.
	for _, job := range jobs {
		if job.Kind == plugin.KindContext && job.Status == "failed" && job.TranscriptHash == transcriptHash {
			return EnqueuePlan{}
		}
	}
	return EnqueuePlan{Create: true}
}

func contextJobActive(status string) bool {
	switch status {
	case "queued", "processing", "retry_wait", "waiting_model", "waiting_assets":
		return true
	default:
		return false
	}
}

func transcriptDuration(cues, coverageJSON []byte) float64 {
	maxEnd := coverageEnd(coverageJSON)
	trimmed := strings.TrimSpace(string(cues))
	if trimmed != "" && trimmed != "null" {
		var parsed []captions.Cue
		if json.Unmarshal([]byte(trimmed), &parsed) == nil {
			for _, cue := range parsed {
				if validTime(cue.End) && cue.End > maxEnd {
					maxEnd = cue.End
				}
			}
		}
	}
	if !validTime(maxEnd) || maxEnd < 0 {
		return 0
	}
	return maxEnd
}

func coverageEnd(raw []byte) float64 {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return 0
	}
	maxEnd := 0.0
	var pairs [][2]float64
	if json.Unmarshal([]byte(trimmed), &pairs) == nil {
		for _, pair := range pairs {
			if validTime(pair[1]) && pair[1] > maxEnd {
				maxEnd = pair[1]
			}
		}
		if maxEnd > 0 {
			return maxEnd
		}
	}
	var objs []Span
	if json.Unmarshal([]byte(trimmed), &objs) == nil {
		for _, sp := range objs {
			if validTime(sp.End) && sp.End > maxEnd {
				maxEnd = sp.End
			}
		}
	}
	return maxEnd
}

func unionSeconds(spans []Span, duration float64) float64 {
	type seg struct{ a, b float64 }
	segs := make([]seg, 0, len(spans))
	for _, sp := range spans {
		if !validSpan(sp) {
			continue
		}
		a, b := sp.Start, sp.End
		if a < 0 {
			a = 0
		}
		if duration > 0 && b > duration {
			b = duration
		}
		if b > a {
			segs = append(segs, seg{a, b})
		}
	}
	if len(segs) == 0 {
		return 0
	}
	sort.Slice(segs, func(i, j int) bool {
		if segs[i].a == segs[j].a {
			return segs[i].b < segs[j].b
		}
		return segs[i].a < segs[j].a
	})
	curA, curB := segs[0].a, segs[0].b
	total := 0.0
	for _, s := range segs[1:] {
		if s.a <= curB {
			if s.b > curB {
				curB = s.b
			}
			continue
		}
		total += curB - curA
		curA, curB = s.a, s.b
	}
	return total + curB - curA
}

func validSpan(sp Span) bool {
	return validTime(sp.Start) && validTime(sp.End) && sp.End > sp.Start
}

func validTime(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func jobIDText(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
