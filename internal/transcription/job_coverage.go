package transcription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	// MinJobCoverage is transcribed seconds / duration. A finished transcribe
	// job under this fails with ErrCoverageLow instead of succeeding.
	MinJobCoverage = 0.90
	// RetryPromptVersion is the one full-file gap fill. A later call reuses it.
	RetryPromptVersion = "asr-v1:retry"
)

// ErrCoverageLow is the terminal failure for a transcribe job under MinJobCoverage.
// The same row must not be reused; re-enqueue inserts a new id.
var ErrCoverageLow = errors.New("coverage_low")

// TranscribedFraction is the union of transcribed seconds divided by duration.
// Stored coverage ranges win. With no ranges, cue spans count. ok is false when
// duration or coverage cannot be measured.
func TranscribedFraction(duration float64, coverage, cues []byte) (float64, bool) {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0, false
	}
	seconds, ok := transcribedSeconds(duration, coverage, cues)
	if !ok {
		return 0, false
	}
	if seconds < 0 {
		seconds = 0
	}
	if seconds > duration {
		seconds = duration
	}
	return seconds / duration, true
}

// AllowsSuccess reports whether a transcribe job may finish successfully.
// Unknown duration and unmeasurable coverage are allowed. A silence placeholder
// with no ranges, or ranges that reach the end, is allowed. Measured coverage
// under MinJobCoverage is not.
func AllowsSuccess(duration float64, coverage, cues []byte, text string) bool {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return true
	}
	if silenceAllowsSuccess(duration, coverage, text, cues) {
		return true
	}
	frac, ok := TranscribedFraction(duration, coverage, cues)
	if !ok {
		return true
	}
	return frac+1e-9 >= MinJobCoverage
}

// CoverageEnqueueDB is the read and insert path for a low-coverage re-enqueue.
type CoverageEnqueueDB interface {
	GetVideoByID(ctx context.Context, id pgtype.UUID) (*db.Video, error)
	GetVideoTranscript(ctx context.Context, videoID pgtype.UUID) (*db.VideoTranscript, error)
	ListMLJobsForVideo(ctx context.Context, videoID pgtype.UUID) ([]*db.MlJob, error)
	EnqueueGenerationRetry(ctx context.Context, arg *db.EnqueueGenerationRetryParams) (*db.MlJob, error)
}

// ReuseExistingFull returns the full-file transcribe job a caller should keep.
// An in-flight full-file job is returned. A succeeded full-file job is returned
// when the transcript has word timings, is silence, or there is no transcript
// row yet. Speech stored without word timings is not finished, even when the
// caption lines cover the file. Low coverage with no word timings returns
// false so one gap-fill job can be created. A ranged slice is not a full-file job.
func ReuseExistingFull(ctx context.Context, q CoverageEnqueueDB, videoID pgtype.UUID) (*db.MlJob, bool, error) {
	if q == nil || !videoID.Valid {
		return nil, false, nil
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return nil, false, err
	}
	var inFlight, succeeded *db.MlJob
	for _, job := range jobs {
		if !fullFileTranscribe(job) {
			continue
		}
		if transcribeJobActive(job.Status) && inFlight == nil {
			inFlight = job
		}
		if job.Status == "succeeded" && succeeded == nil {
			succeeded = job
		}
	}
	if inFlight != nil {
		return inFlight, true, nil
	}
	if succeeded == nil {
		return nil, false, nil
	}
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	if errors.Is(err, pgx.ErrNoRows) || transcript == nil {
		return succeeded, true, nil
	}
	if captions.TranscriptHasSpeech(transcript.Text, transcript.Cues) && !CuesHaveWordTimings(transcript.Cues) {
		return nil, false, nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	var duration float64
	if video != nil && video.DurationSeconds != nil && *video.DurationSeconds > 0 {
		duration = float64(*video.DurationSeconds)
	}
	if AllowsSuccess(duration, transcript.Coverage, transcript.Cues, transcript.Text) || CuesHaveWordTimings(transcript.Cues) {
		return succeeded, true, nil
	}
	return nil, false, nil
}

// CuesHaveWordTimings reports whether any spoken cue has a timed word.
// An exact text mismatch does not make this false.
func CuesHaveWordTimings(raw []byte) bool {
	var cues []captions.Cue
	if json.Unmarshal(raw, &cues) != nil {
		return false
	}
	for _, cue := range cues {
		if strings.TrimSpace(cue.Text) == "" || captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		for _, word := range cue.Words {
			if strings.TrimSpace(word.Text) != "" && word.End > word.Start {
				return true
			}
		}
	}
	return false
}

func fullFileTranscribe(job *db.MlJob) bool {
	return job != nil && job.Kind == plugin.KindTranscribe && job.RangeStart == nil && job.RangeEnd == nil
}

// EnqueueIfIncomplete inserts one stable full-file transcribe when stored
// coverage is under MinJobCoverage. An in-flight full-file job, or an existing
// full-file job with prompt asr-v1:retry, is returned instead of inserting.
// A ranged slice does not block that insert. handled is false when the caller
// should use the normal enqueue path. created is true only for a new row.
func EnqueueIfIncomplete(ctx context.Context, q CoverageEnqueueDB, videoID pgtype.UUID) (job *db.MlJob, created, handled bool, err error) {
	if q == nil || !videoID.Valid {
		return nil, false, false, nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, false, nil
		}
		return nil, false, false, err
	}
	var duration float64
	if video != nil && video.DurationSeconds != nil && *video.DurationSeconds > 0 {
		duration = float64(*video.DurationSeconds)
	}
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, false, nil
		}
		return nil, false, false, err
	}
	if transcript == nil || duration <= 0 || AllowsSuccess(duration, transcript.Coverage, transcript.Cues, transcript.Text) {
		return nil, false, false, nil
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return nil, false, false, err
	}
	for _, existing := range jobs {
		if !fullFileTranscribe(existing) || !transcribeJobActive(existing.Status) {
			continue
		}
		return existing, false, true, nil
	}
	for _, existing := range jobs {
		if fullFileTranscribe(existing) && existing.PromptVersion == RetryPromptVersion {
			return existing, false, true, nil
		}
	}
	row, err := q.EnqueueGenerationRetry(ctx, &db.EnqueueGenerationRetryParams{
		VideoID:       videoID,
		Kind:          plugin.KindTranscribe,
		PromptVersion: FreshTranscribePrompt(),
	})
	if err != nil {
		return nil, false, true, err
	}
	if row == nil || !row.ID.Valid {
		return nil, false, true, fmt.Errorf("transcribe re-enqueue did not create a job")
	}
	newID := uuid.UUID(row.ID.Bytes).String()
	for _, existing := range jobs {
		if existing != nil && existing.Kind == plugin.KindTranscribe && existing.Status == "succeeded" && existing.ID.Valid && uuid.UUID(existing.ID.Bytes).String() == newID {
			return nil, false, true, fmt.Errorf("transcribe re-enqueue reused a succeeded job")
		}
	}
	return row, true, true, nil
}

// FreshTranscribePrompt is the one gap-fill identity. A second call finds the
// existing full-file row instead of inserting another Whisper pass.
func FreshTranscribePrompt() string {
	return RetryPromptVersion
}

// RetryExistingTranscribe reports whether enqueue should put this full-file
// job back on the queue. A failed or cancelled job is queued again. A job
// that is only waiting restarts when the caller asked, so a new skip applies
// on the next claim instead of after the backoff.
func RetryExistingTranscribe(explicit bool, status string) bool {
	switch status {
	case "failed", "cancelled":
		return true
	case "retry_wait", "waiting_model", "waiting_assets", "paused", "superseded":
		return explicit
	default:
		return false
	}
}

func transcribeJobActive(status string) bool {
	switch status {
	case "queued", "processing", "retry_wait", "waiting_model", "waiting_assets", "paused":
		return true
	default:
		return false
	}
}

func transcribedSeconds(duration float64, coverage, cues []byte) (float64, bool) {
	ranges, empty, ok := parseCoverage(coverage)
	if !ok {
		// A marker object is covered time. It must not pass as unmeasurable.
		ranges, ok = explicitEmptyRangeMarkers(coverage)
		if !ok {
			return 0, false
		}
		return unionRangeSeconds(ranges, duration), true
	}
	if !empty {
		return unionRangeSeconds(ranges, duration), true
	}
	cueSpans, ok := cueRanges(cues)
	if !ok {
		return 0, false
	}
	return unionRangeSeconds(cueSpans, duration), true
}

func unionRangeSeconds(ranges [][2]float64, duration float64) float64 {
	covered, _, _, _ := CoverageProgress(ranges, duration, 1)
	return covered
}

func cueRanges(cues []byte) ([][2]float64, bool) {
	trimmed := strings.TrimSpace(string(cues))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil, false
	}
	var parsed []captions.Cue
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil || len(parsed) == 0 {
		return nil, false
	}
	out := make([][2]float64, 0, len(parsed))
	for _, cue := range parsed {
		if cue.End > cue.Start {
			out = append(out, [2]float64{cue.Start, cue.End})
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func silenceAllowsSuccess(duration float64, coverage []byte, text string, cues []byte) bool {
	if !silenceTranscript(text, cues) {
		return false
	}
	ranges, empty, ok := parseCoverage(coverage)
	if !ok {
		return false
	}
	return empty || ContiguousCovered(ranges, duration) >= duration-1
}

// explicitEmptyRangeMarkers reads a silent span that is not a bare pair.
// {"empty":[[start,end]]} and [{"empty":[start,end]}] are covered time.
// A mixed array of pairs and those objects is covered time too.
func explicitEmptyRangeMarkers(coverage []byte) ([][2]float64, bool) {
	trimmed := strings.TrimSpace(string(coverage))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil, false
	}
	if spans, ok := emptyMarkerDocument(trimmed); ok {
		return spans, true
	}
	var items []json.RawMessage
	if json.Unmarshal([]byte(trimmed), &items) != nil || len(items) == 0 {
		return nil, false
	}
	out := make([][2]float64, 0, len(items))
	for _, item := range items {
		if pair, ok := coveragePair(item); ok {
			out = append(out, pair)
			continue
		}
		if span, ok := oneEmptyMarker(item); ok {
			out = append(out, span)
			continue
		}
		return nil, false
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func emptyMarkerDocument(trimmed string) ([][2]float64, bool) {
	if trimmed == "" || trimmed[0] != '{' {
		return nil, false
	}
	var doc struct {
		Empty  json.RawMessage `json:"empty"`
		Ranges json.RawMessage `json:"ranges"`
	}
	if json.Unmarshal([]byte(trimmed), &doc) != nil {
		return nil, false
	}
	var out [][2]float64
	for _, raw := range []json.RawMessage{doc.Ranges, doc.Empty} {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var spans [][2]float64
		if json.Unmarshal(raw, &spans) != nil || len(spans) == 0 {
			return nil, false
		}
		out = append(out, spans...)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func coveragePair(raw json.RawMessage) ([2]float64, bool) {
	var pair [2]float64
	if json.Unmarshal(raw, &pair) != nil {
		return [2]float64{}, false
	}
	return pair, true
}

func oneEmptyMarker(raw json.RawMessage) ([2]float64, bool) {
	var pair struct {
		Empty []float64 `json:"empty"`
	}
	if json.Unmarshal(raw, &pair) == nil && len(pair.Empty) >= 2 && pair.Empty[1] > pair.Empty[0] {
		return [2]float64{pair.Empty[0], pair.Empty[1]}, true
	}
	var flag struct {
		Empty bool    `json:"empty"`
		Start float64 `json:"start"`
		End   float64 `json:"end"`
	}
	if json.Unmarshal(raw, &flag) == nil && flag.Empty && flag.End > flag.Start {
		return [2]float64{flag.Start, flag.End}, true
	}
	return [2]float64{}, false
}

func silenceTranscript(text string, cues []byte) bool {
	if captions.IsSilencePlaceholder(text) {
		return true
	}
	trimmed := strings.TrimSpace(string(cues))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return false
	}
	var parsed []captions.Cue
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return false
	}
	return captions.SilenceOnly(parsed)
}
