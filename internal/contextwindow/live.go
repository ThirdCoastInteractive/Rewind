package contextwindow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// The transcript and speaker jobs complete in independent, sometimes
// non-contiguous intervals. Only prompt for sealed five-minute intervals.
const liveSeconds = 300
const livePrompt = PrefixPromptVersion + ":chunk:"

type LiveChunk struct{ Start, End int }

func (w LiveChunk) Prompt() string { return fmt.Sprintf("%s%d:%d", livePrompt, w.Start, w.End) }
func (w LiveChunk) Input() string  { return fmt.Sprintf("live-context:%d:%d", w.Start, w.End) }

func LiveJob(job *db.MlJob) (LiveChunk, bool) {
	var w LiveChunk
	if job == nil || !strings.HasPrefix(job.PromptVersion, livePrompt) {
		return w, false
	}
	if _, err := fmt.Sscanf(job.InputHash, "live-context:%d:%d", &w.Start, &w.End); err != nil {
		return w, false
	}
	return w, w.Start >= 0 && w.Start%liveSeconds == 0 && w.End > w.Start && w.End-w.Start == liveSeconds &&
		w.Input() == job.InputHash && w.Prompt() == job.PromptVersion
}

// Use absolute intervals, never the volume of speech, to prove coverage.
// A second, newer range may be ready before the gaps behind it are filled.
func covered(ranges [][2]float64, w LiveChunk) bool {
	at := float64(w.Start)
	for _, r := range ranges {
		if r[0] > at+0.001 {
			break
		}
		at = max(at, r[1])
		if at >= float64(w.End)-0.001 {
			return true
		}
	}
	return false
}

func ordered(ranges [][2]float64) [][2]float64 {
	sort.Slice(ranges, func(i, j int) bool { return ranges[i][0] < ranges[j][0] })
	return ranges
}

// liveCue deliberately omits per-word confidence and alignment metadata.
// An alignment job or an append elsewhere must not invalidate this job.
type liveCue struct {
	Start, End float64
	Text       string
}

func liveCues(raw []byte) ([]liveCue, error) {
	var cues []liveCue
	if err := json.Unmarshal(raw, &cues); err != nil {
		return nil, err
	}
	return cues, nil
}

func (w LiveChunk) selectCues(cues []liveCue) ([]captions.Cue, []int, string) {
	var selected []captions.Cue
	var ids []int
	for i, c := range cues {
		// Assign each cue by its end so no words beyond a closed interval
		// can leak into the prompt. Ignore silence-only slices.
		if c.End <= float64(w.Start) || c.End > float64(w.End) || c.Start < 0 || c.Start >= c.End {
			continue
		}
		text := strings.TrimSpace(c.Text)
		if text == "" || captions.IsSilencePlaceholder(text) {
			continue
		}
		selected = append(selected, captions.Cue{Start: c.Start, End: c.End, Text: text})
		ids = append(ids, i+1)
	}
	if len(selected) == 0 {
		return nil, nil, ""
	}
	// Hash only the few KB of text and timestamps going to the model.
	raw, _ := json.Marshal(selected)
	return selected, ids, fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (w LiveChunk) Evidence(v *db.Video, tr *db.VideoTranscript) ([]captions.Cue, []int, string, error) {
	if v == nil || !v.IngestOpen || v.PlayableThrough == nil || *v.PlayableThrough < float64(w.End) || tr == nil {
		return nil, nil, "", nil
	}
	var ranges [][2]float64
	if err := json.Unmarshal(tr.Coverage, &ranges); err != nil {
		return nil, nil, "", err
	}
	if !covered(ordered(ranges), w) {
		return nil, nil, "", nil
	}
	cues, err := liveCues(tr.Cues)
	if err != nil {
		return nil, nil, "", err
	}
	selected, ids, hash := w.selectCues(cues)
	return selected, ids, hash, nil
}

func nextLiveChunk(through float64, tr *db.VideoTranscript, speakerOn bool, turns [][2]float64, done map[string]bool) (LiveChunk, string, error) {
	var ranges [][2]float64
	if err := json.Unmarshal(tr.Coverage, &ranges); err != nil {
		return LiveChunk{}, "", err
	}
	ordered(ranges)
	ordered(turns)
	var cues []liveCue
	for end := int(through) / liveSeconds * liveSeconds; end >= liveSeconds; end -= liveSeconds {
		w := LiveChunk{end - liveSeconds, end}
		if done[w.Prompt()] || !covered(ranges, w) {
			continue
		}
		// Give the speaker pass one further window to catch up. A missing
		// or paused model must not block live text evidence indefinitely.
		if speakerOn && !covered(turns, w) && through < float64(end+liveSeconds) {
			continue
		}
		if cues == nil {
			var err error
			cues, err = liveCues(tr.Cues)
			if err != nil {
				return LiveChunk{}, "", err
			}
		}
		if _, _, hash := w.selectCues(cues); hash != "" {
			return w, hash, nil
		}
	}
	return LiveChunk{}, "", nil
}

func enqueueOpenPrefix(ctx context.Context, q *db.Queries, videoID pgtype.UUID, video *db.Video, tr *db.VideoTranscript) error {
	_, _, err := queueLiveChunk(ctx, q, videoID, video, tr)
	return err
}

func queueLiveChunk(ctx context.Context, q *db.Queries, videoID pgtype.UUID, video *db.Video, tr *db.VideoTranscript) (string, bool, error) {
	if q == nil || video == nil || tr == nil || !video.IngestOpen || video.PlayableThrough == nil ||
		*video.PlayableThrough < liveSeconds || math.IsNaN(*video.PlayableThrough) || math.IsInf(*video.PlayableThrough, 0) ||
		len(tr.Coverage) == 0 || runtimecfg.Bool(ctx, "ml.paused") {
		return "", false, nil
	}
	jobs, err := q.ListLiveContextJobs(ctx, videoID)
	if err != nil {
		return "", false, err
	}
	done := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		switch job.Status {
		case "queued", "retry_wait", "waiting_assets", "waiting_model":
			// Keep only one pending range. A slow worker cannot build up a
			// queue of obsolete work in front of the newest completed block.
			return job.TranscriptHash, false, nil
		case "superseded":
			continue
		}
		done[job.PromptVersion] = true
	}
	var turns [][2]float64
	if diarize.Enabled(ctx) {
		turns, err = diarize.LiveCoverage(ctx, q, videoID)
		if err != nil {
			return "", false, err
		}
	}
	w, hash, err := nextLiveChunk(*video.PlayableThrough, tr, diarize.Enabled(ctx), turns, done)
	if err != nil || hash == "" {
		return "", false, err
	}
	priority := int32(30)
	if *video.PlayableThrough >= float64(w.End+liveSeconds) {
		priority = 100
	}
	ctx, end := observability.Start(ctx, "dvr.context.enqueue", attribute.String("video.id", videoID.String()),
		attribute.Int("dvr.start_s", w.Start), attribute.Int("dvr.end_s", w.End), attribute.Int("dvr.priority", int(priority)))
	err = plugin.Enqueue(ctx, plugin.Job{VideoID: videoID.String(), Kind: plugin.KindContext, Priority: priority, TranscriptHash: hash, PromptVersion: w.Prompt(), InputHash: w.Input()})
	end(err)
	return hash, true, err
}
