package transcription

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

// BackfillTarget requires exactly one scope. A missing ID never selects
// the archive unless the caller explicitly requests it.
type BackfillTarget struct {
	VideoID pgtype.UUID
	All     bool
}

func ParseBackfillTarget(videoID string, all bool) (BackfillTarget, error) {
	target := BackfillTarget{All: all}
	if value := strings.TrimSpace(videoID); value != "" {
		id, err := uuid.Parse(value)
		if err != nil {
			return BackfillTarget{}, fmt.Errorf("invalid video_id")
		}
		target.VideoID = pgtype.UUID{Bytes: id, Valid: true}
	}
	return target, target.validate()
}

func (t BackfillTarget) validate() error {
	if t.All && t.VideoID.Valid {
		return fmt.Errorf("choose either a video or the entire archive")
	}
	if !t.All && !t.VideoID.Valid {
		return fmt.Errorf("video_id or all is required")
	}
	return nil
}

// BackfillItem describes a candidate video or the reason it was skipped.
type BackfillItem struct {
	VideoID string `json:"video_id"`
	Title   string `json:"title,omitempty"`
	JobID   string `json:"job_id,omitempty"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

// BackfillResult reports videos missing word timings and any queued job IDs.
type BackfillResult struct {
	Checked int            `json:"-"`
	Videos  []BackfillItem `json:"videos"`
}

// PreviewWordTimingBackfill has no path to the queue.
func PreviewWordTimingBackfill(ctx context.Context, dbc *db.DatabaseConnection, target BackfillTarget) (BackfillResult, error) {
	return scanWordTimings(ctx, dbc, target, nil)
}

// QueueWordTimingBackfill is the explicit gap-only repair path. Automatic
// intake uses QueueMissingWordTimes, which does not revive stopped jobs.
func QueueWordTimingBackfill(ctx context.Context, dbc *db.DatabaseConnection, target BackfillTarget) (BackfillResult, error) {
	return scanWordTimings(ctx, dbc, target, func(ctx context.Context, id pgtype.UUID) (string, error) {
		return InsertAlignWords(ctx, dbc, id, nil, nil)
	})
}

func scanWordTimings(ctx context.Context, dbc *db.DatabaseConnection, target BackfillTarget, enqueue func(context.Context, pgtype.UUID) (string, error)) (BackfillResult, error) {
	if err := target.validate(); err != nil {
		return BackfillResult{}, err
	}
	if dbc == nil || dbc.Pool == nil {
		return BackfillResult{}, fmt.Errorf("database unavailable")
	}
	result := BackfillResult{Videos: []BackfillItem{}}
	options := censor.FromRuntime(ctx)
	type repair struct {
		index int
		id    pgtype.UUID
	}
	var pending []repair
	err := dbc.Queries(ctx).WalkWordTimingCandidates(ctx, target.VideoID, func(row db.ListWordTimingCandidatesRow) {
		result.Checked++
		status := timingCandidateStatus(row, options)
		if target.All && status == "current" {
			return
		}
		if enqueue != nil && status == "needs_word_timings" {
			pending = append(pending, repair{len(result.Videos), row.ID})
		}
		result.Videos = append(result.Videos, BackfillItem{VideoID: row.ID.String(), Title: row.Title, Status: status})
	})
	if err != nil {
		return BackfillResult{}, err
	}
	if !target.All && result.Checked == 0 {
		return BackfillResult{}, fmt.Errorf("video not found")
	}
	// Complete the read before any callback acquires another connection.
	for _, task := range pending {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		jobID, err := enqueue(ctx, task.id)
		result.Videos[task.index] = noteAlignEnqueue(result.Videos[task.index], jobID, err)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
	}
	return result, nil
}

func timingCandidateStatus(row db.ListWordTimingCandidatesRow, options censor.Options) string {
	switch {
	case row.Held:
		return "automation_hold"
	case row.IngestOpen:
		return "ingest_in_progress"
	case !playableVideoBounds(row.PlayableThrough, row.DurationSeconds, row.VideoPath, false):
		return "waiting_for_playable_media"
	case !row.HasTranscript:
		return "no_transcript"
	}
	cues, err := censor.LoadRich(row.Cues)
	if err != nil {
		return "invalid_transcript"
	}
	if len(cues) == 0 {
		return "no_transcript"
	}
	if needsAlignment(cues, options) {
		return "needs_word_timings"
	}
	return "current"
}

func needsAlignment(cues []censor.RichCue, options censor.Options) bool {
	for _, cue := range cues {
		if censor.CueNeedsAlignment(cue, options) {
			return true
		}
	}
	return false
}

func noteAlignEnqueue(item BackfillItem, jobID string, err error) BackfillItem {
	if err != nil || strings.TrimSpace(jobID) == "" {
		item.Status = "error"
		item.JobID = ""
		if err != nil {
			item.Error = err.Error()
		} else {
			item.Error = "alignment job was not queued"
		}
		return item
	}
	item.JobID = jobID
	item.Status = "queued"
	item.Error = ""
	return item
}

// AlignWordsPrompt is the idempotent identity of a text-preserving alignment job.
const AlignWordsPrompt = "align-words-v3"

func playableVideoBounds(through *float64, duration *int32, path *string, ingestOpen bool) bool {
	if ingestOpen {
		return through != nil && *through > 0
	}
	if through != nil && *through > 0 {
		return true
	}
	return path != nil && strings.TrimSpace(*path) != "" && duration != nil && *duration > 0
}

// NeedsWordTimingBackfill reports whether a video has no usable transcript,
// any spoken cue is missing a word array, or a flagged token has no valid time.
func NeedsWordTimingBackfill(hasTranscript bool, cues []byte) bool {
	return !hasTranscript || HasMissingWordTiming(cues) || HasUntimedFlaggedWords(cues)
}

// HasUntimedFlaggedWords reports a flagged token in cue text that has no
// ordered valid timestamp in that cue's word list.
func HasUntimedFlaggedWords(raw []byte) bool {
	cues, err := censor.LoadRich(raw)
	if err != nil || len(cues) == 0 {
		return false
	}
	opt := censor.Options{Enabled: true}
	for _, cue := range cues {
		if censor.CueNeedsAlignment(cue, opt) {
			for _, hit := range censor.WordHits([]censor.RichCue{cue}, opt) {
				if !hit.Aligned {
					return true
				}
			}
		}
	}
	return false
}

// HasMissingWordTiming reports whether any nonempty spoken cue has no usable
// timed word. Extra cue text, and a word that sits within half a second of
// the cue, do not make a finished transcript missing.
func HasMissingWordTiming(raw []byte) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return true
	}
	var cues []captions.Cue
	if json.Unmarshal([]byte(trimmed), &cues) != nil {
		return true
	}
	for _, cue := range cues {
		if strings.TrimSpace(cue.Text) == "" || captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		if !cueHasTimedWord(cue) {
			return true
		}
	}
	return false
}

// cueHasTimedWord reports whether one spoken cue has a token with its own time.
// The token may be stored as text, w, or word. It may be longer than a few
// seconds, and it may extend half a second past the cue. It does not have to
// spell the whole cue.
func cueHasTimedWord(cue captions.Cue) bool {
	const slack = 0.5
	for _, word := range cue.Words {
		if strings.TrimSpace(word.Text) == "" || !(word.End > word.Start) {
			continue
		}
		if word.Start < cue.Start-slack || word.End > cue.End+slack {
			continue
		}
		return true
	}
	return false
}

// WordTimingTranscript returns stored word timing data for one transcript language.
type WordTimingTranscript struct {
	Language string         `json:"language"`
	Missing  bool           `json:"missing_word_timings"`
	Cues     []captions.Cue `json:"cues"`
}

// InspectWordTimings reads stored cues without changing transcript data.
func InspectWordTimings(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]WordTimingTranscript, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	rows, err := dbc.Queries(ctx).BackfillInspectWordTimings(ctx, videoID)
	if err != nil {
		return nil, err
	}
	out := make([]WordTimingTranscript, 0, len(rows))
	options := censor.FromRuntime(ctx)
	for _, row := range rows {
		rich, err := censor.LoadRich(row.Cues)
		if err != nil {
			return nil, fmt.Errorf("transcript %s has invalid stored cues: %w", row.Lang, err)
		}
		var cues []captions.Cue
		if err := json.Unmarshal(row.Cues, &cues); err != nil {
			return nil, fmt.Errorf("transcript %s has invalid stored cues: %w", row.Lang, err)
		}
		out = append(out, WordTimingTranscript{Language: row.Lang, Missing: len(rich) == 0 || needsAlignment(rich, options), Cues: cues})
	}
	return out, nil
}
