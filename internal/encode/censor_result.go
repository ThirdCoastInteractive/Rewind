package encode

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
)

// FailedWord is one flagged word that had no usable alignment.
type FailedWord = censor.TimingTarget

// CensorResult is the curse-word outcome stored on a stitch export.
// Status is ok, incomplete, failed, or disabled.
type CensorResult struct {
	TimingResolution json.RawMessage `json:"timing_resolution,omitempty"`
	TimingVersion    string          `json:"timing_version,omitempty"`
	Enabled          bool            `json:"enabled"`
	Mode             string          `json:"mode"`
	PadMS            float64         `json:"pad_ms"`
	WordsFlagged     int             `json:"words_flagged"`
	WordsAligned     int             `json:"words_aligned"`
	FailedWords      []FailedWord    `json:"failed_words"`
	UnalignedWords   []FailedWord    `json:"unaligned_words,omitempty"`
	// Stored word intervals used when a second source measurement was inconclusive.
	// Keep these for review and check the resulting audio just like measured spans.
	UnconfirmedWords []FailedWord `json:"unconfirmed_words,omitempty"`
	// FallbackWords are flagged words beeped without a stored word time.
	// Empty means every bleep used a word time.
	FallbackWords      []string                  `json:"fallback_words,omitempty"`
	Status             string                    `json:"status"`
	SpanTimebase       string                    `json:"span_timebase,omitempty"`
	Spans              []CensorSpan              `json:"spans"`
	ManualSpans        []CensorSpan              `json:"manual_spans,omitempty"`
	AudioVerification  *censor.AudioVerification `json:"audio_verification,omitempty"`
	BeforeAudioRepair  *censor.AudioVerification `json:"before_audio_repair,omitempty"`
	VisualVerification map[string]any            `json:"visual_verification,omitempty"`
}

// CensorSpan is one beep window applied to the export audio.
type CensorSpan struct {
	Word           string  `json:"word"`
	Start          float64 `json:"start"`
	End            float64 `json:"end"`
	SourceMeasured bool    `json:"source_measured,omitempty"`
}

// SaveCensorResult writes the censor outcome for one stitch job.
// A nil query or an invalid job id is a no-op so callers can always call it.
func SaveCensorResult(ctx context.Context, q *db.Queries, jobID pgtype.UUID, result CensorResult) error {
	if q == nil || !jobID.Valid {
		return nil
	}
	if !q.HasDB() {
		return fmt.Errorf("censor result: database handle missing")
	}
	result = result.jsonReady()
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return q.SaveCensorResult(ctx, &db.SaveCensorResultParams{ID: jobID, Column2: raw})
}

func (r CensorResult) jsonReady() CensorResult {
	r.TimingVersion = censor.TimingVersion
	if r.FailedWords == nil {
		r.FailedWords = []FailedWord{}
	}
	if r.Spans == nil {
		r.Spans = []CensorSpan{}
	}
	if r.FallbackWords == nil {
		r.FallbackWords = []string{}
	}
	return r
}

func disabledCensorResult() CensorResult {
	return CensorResult{
		Enabled:     false,
		Status:      "disabled",
		FailedWords: []FailedWord{},
		Spans:       []CensorSpan{},
	}
}

func censorResultOf(job *censorJob) CensorResult {
	if job == nil {
		return disabledCensorResult()
	}
	return job.censorResult()
}

func (j *censorJob) censorResult() CensorResult {
	if j == nil || !j.opt.Enabled {
		return disabledCensorResult()
	}
	j.opt.Normalize()
	r := j.result
	r.Enabled = true
	r.Mode = j.opt.Mode
	r.PadMS = j.opt.PadMS
	r.SpanTimebase = "export"
	r = r.jsonReady()
	r.Status = censorStatus(j.failed, r)
	return r
}

// Verify the final file after composition, including hand-placed mutes.
// Manual marks use the sliced document's export clock and never count as
// transcript evidence for a missing word.
func (j *censorJob) verifyOutput(ctx context.Context, path string, manual []CensorSpan) {
	j.result.ManualSpans = manual
	spans := make([]censor.Span, 0, len(j.result.Spans)+len(manual))
	for _, group := range [][]CensorSpan{j.result.Spans, manual} {
		for _, s := range group {
			spans = append(spans, censor.Span{Start: s.Start, End: s.End, Word: s.Word})
		}
	}
	report := censor.VerifyRenderedAudio(ctx, path, spans, j.opt)
	j.result.AudioVerification = &report
}

// censorStatus is ok, incomplete, failed, or disabled. A failed export wins.
// Missing placement or a partial signal check
// prevents a completed export from claiming full coverage.
func censorStatus(failed bool, r CensorResult) string {
	switch {
	case !r.Enabled:
		return "disabled"
	case failed || len(r.FailedWords) > 0 || (r.AudioVerification != nil && r.AudioVerification.Status == "failed"):
		return "failed"
	case r.AudioVerification != nil && (r.Mode == "silence" || r.Mode == "tone") &&
		(r.AudioVerification.Status != "passed" || r.AudioVerification.Checked != len(r.Spans)+len(r.ManualSpans)):
		return "incomplete"
	case len(r.UnalignedWords) > 0 || len(r.FallbackWords) > 0 || r.WordsAligned < r.WordsFlagged:
		return "incomplete"
	default:
		return "ok"
	}
}

// preflight shares the publish gate's timing evidence. Run it after automatic
// source measurement and final trim accounting, before starting the encoder.
func (j *censorJob) preflight() error {
	if j == nil || !j.opt.Enabled {
		return nil
	}
	r := j.censorResult()
	if r.Status == "ok" && len(r.Spans) >= r.WordsFlagged {
		return nil
	}
	// The deferred result writer should record a failed export even though
	// there is no rendered audio to verify yet.
	j.failed = true
	for _, group := range []struct {
		reason string
		words  []FailedWord
	}{
		{"placement failed", r.FailedWords},
		{"missing word timing", r.UnalignedWords},
	} {
		if len(group.words) > 0 {
			w := group.words[0]
			err := fmt.Errorf("censor preflight: %s (%d), first at export %.3fs, source %s %.3fs. Repair source word timings and retry the export", group.reason, len(group.words), w.ExportTime, w.VideoID, w.SourceTime)
			if len(r.FailedWords) == 0 {
				timing := &exportTimingError{error: err, words: append([]FailedWord{}, r.UnalignedWords...)}
				if len(timing.words) == 1 {
					timing.focus = focusedExportPassage(j.cues[w.VideoID], w.SourceTime)
				}
				return timing
			}
			return err
		}
	}
	coverage := fmt.Sprintf("%d of %d aligned, %d spans, %d fallback words", r.WordsAligned, r.WordsFlagged, len(r.Spans), len(r.FallbackWords))
	// A stored word time is usable without a second measurement, but the
	// export must still apply its mute. Preserve the source for diagnosis
	// without requesting another timing repair for a missing output span.
	if len(r.Spans) < r.WordsFlagged && len(r.UnconfirmedWords) > 0 {
		w := r.UnconfirmedWords[0]
		return fmt.Errorf("censor preflight: incomplete coverage (%s), first unconfirmed word at export %.3fs, source %s %.3fs. Check mute placement and retry the export", coverage, w.ExportTime, w.VideoID, w.SourceTime)
	}
	return fmt.Errorf("censor preflight: incomplete coverage (%s). Repair source word timings and retry the export", coverage)
}

func (j *censorJob) outputRange(start, end float64) (float64, float64) {
	if j.trimDuration <= 0 {
		return start, end
	}
	return max(0, start-j.trimStart), min(j.trimDuration, end-j.trimStart)
}

func (j *censorJob) absorb(pass censorPass, applied bool, outputOffset time.Duration) {
	if j == nil {
		return
	}
	if j.seen == nil {
		j.seen = map[string]struct{}{}
	}
	for _, ev := range pass.Events {
		start, end := ev.ExportTime, ev.CueEndTime
		if ev.Span != nil {
			start, end = ev.Span.Start, ev.Span.End
		}
		start, end = j.outputRange(start+outputOffset.Seconds(), end+outputOffset.Seconds())
		if j.trimDuration > 0 && end <= start {
			continue
		}
		key := flagKey(ev.VideoID, ev.Word, ev.Source)
		if _, ok := j.seen[key]; !ok {
			j.seen[key] = struct{}{}
			j.result.WordsFlagged++
			if !ev.Failed && !ev.Untimed {
				j.result.WordsAligned++
			}
		}
		if ev.Untimed {
			j.result.FallbackWords = rememberWord(j.result.FallbackWords, ev.Word)
		}
		target := FailedWord{Word: ev.Word, VideoID: ev.VideoID, SourceTime: ev.Source, ExportTime: start}
		if ev.Occurrence != nil && !ev.SourceMeasured {
			occurrence := *ev.Occurrence
			occurrence.Transcript = j.media[ev.VideoID].version
			target.Occurrence = &occurrence
		}
		if ev.Failed && ev.Fail == nil {
			j.result.UnalignedWords = append(j.result.UnalignedWords, target)
		}
		if ev.Fail != nil {
			failed := *ev.Fail
			failed.ExportTime += outputOffset.Seconds()
			j.result.FailedWords = append(j.result.FailedWords, failed)
		}
		if applied && ev.Span != nil {
			if !ev.SourceMeasured {
				j.result.UnconfirmedWords = append(j.result.UnconfirmedWords, target)
			}
			j.result.Spans = append(j.result.Spans, CensorSpan{
				Word:           ev.Span.Word,
				SourceMeasured: ev.SourceMeasured,
				Start:          start, End: end,
			})
		}
	}
}

func rememberWord(words []string, word string) []string {
	word = strings.TrimSpace(word)
	if word == "" {
		return words
	}
	for _, have := range words {
		if have == word {
			return words
		}
	}
	return append(words, word)
}

func flagKey(videoID, word string, source float64) string {
	ms := math.Round(source * 1000)
	return videoID + "\x00" + foldWord(word) + "\x00" + strconv.FormatInt(int64(ms), 10)
}

func foldWord(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
