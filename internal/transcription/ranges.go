// Package transcription stores partial ASR with explicit source-time coverage.
package transcription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/utils/language"
)

const (
	// LongFileSeconds is the length past which a full-file captions pass yields
	// between slices so a multi-hour video does not hold the GPU.
	LongFileSeconds = 45 * 60
	// SliceSeconds: one Whisper span is 5 minutes.
	SliceSeconds = 5 * 60
	// LeadInSeconds is the audio Whisper hears before a span that does not start at 0.
	LeadInSeconds = 15
	// EndSlackSeconds is how close the last cue must be to the duration before a
	// long file counts as finished. A smaller gap must not start another full pass.
	EndSlackSeconds = 60
)

const (
	CaptionFull  = "full"
	CaptionSlice = "slice"
	CaptionDone  = "done"
)

// CaptionPlan is how the next captions pass should run.
type CaptionPlan struct {
	Mode       string
	Start, End float64
	Yield      bool
}

// MergeRange replaces overlapping partial cues and shifts new cues into source time.
func MergeRange(old, relative []captions.Cue, start, end float64) []captions.Cue {
	out := make([]captions.Cue, 0, len(old)+len(relative))
	for _, c := range old {
		if c.Start < start || c.End > end {
			out = append(out, c)
		}
	}
	for _, c := range relative {
		c.Start = max(start, c.Start+start)
		c.End = min(end, c.End+start)
		if c.End > c.Start {
			// Copy words. StoreSlice probes with MergeRange and then writes
			// with MergeRange; mutating the shared slice adds start twice.
			c.Words = shiftRangeWords(c.Words, c.Start, c.End, start)
			if strings.TrimSpace(c.Text) == "" {
				c.Text = captions.LineText(c.Words)
			}
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// StoreRange runs inside the caller's transaction and never replaces a complete transcript.
func StoreRange(ctx context.Context, q *db.Queries, id pgtype.UUID, lang string, relative []captions.Cue, start, end float64) error {
	if len(MergeRange(nil, relative, start, end)) == 0 {
		return fmt.Errorf("no speech recognized in requested range")
	}
	var tag language.Tag
	if err := tag.Scan(lang); err != nil {
		return err
	}
	if err := lockTranscriptPublication(ctx, q, id); err != nil {
		return err
	}
	old, err := q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: id, Lang: tag})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		old = nil
	}
	cues, ranges, replace, err := partialBase(old)
	if err != nil {
		return err
	}
	if !replace {
		return nil
	}
	cues = MergeRange(cues, relative, start, end)
	ranges, err = withSkippedRanges(ctx, q, id, append(ranges, [2]float64{start, end}))
	if err != nil {
		return err
	}
	return writePartial(ctx, q, id, tag, cues, ranges)
}

// StoreSlice records a captions window. A silent window still advances coverage
// so the next claim does not repeat it. Placeholder cues such as "[no audio]"
// are not speech and are not stored.
// A long file can be stored with speech and NULL coverage. That row is not a
// finished transcript when this window starts at its last cue and runs past it.
func StoreSlice(ctx context.Context, q *db.Queries, id pgtype.UUID, lang string, relative []captions.Cue, start, end float64) error {
	relative = captions.DropSilence(relative)
	silent := len(MergeRange(nil, relative, start, end)) == 0
	var tag language.Tag
	if err := tag.Scan(lang); err != nil {
		return err
	}
	if err := lockTranscriptPublication(ctx, q, id); err != nil {
		return err
	}
	old, err := q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: id, Lang: tag})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		old = nil
	}
	cues, ranges, replace, err := partialBase(old)
	if err != nil {
		return err
	}
	if !replace {
		continued, seed, ok := continuePartial(old, start, end)
		if !ok {
			return nil
		}
		cues, ranges, replace = continued, seed, true
	}
	if !replace {
		return nil
	}
	if !silent {
		cues = MergeRange(cues, relative, start, end)
	}
	ranges, err = withSkippedRanges(ctx, q, id, append(ranges, [2]float64{start, end}))
	if err != nil {
		return err
	}
	return writePartial(ctx, q, id, tag, cues, ranges)
}

// StoreReplacingSlice writes a forced Whisper window. It ignores a finished
// or sliver row and continues only in-progress whisper coverage.
func StoreReplacingSlice(ctx context.Context, q *db.Queries, id pgtype.UUID, lang string, relative []captions.Cue, start, end float64) error {
	relative = captions.DropSilence(relative)
	silent := len(MergeRange(nil, relative, start, end)) == 0
	var tag language.Tag
	if err := tag.Scan(lang); err != nil {
		return err
	}
	if err := lockTranscriptPublication(ctx, q, id); err != nil {
		return err
	}
	old, err := q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: id, Lang: tag})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		old = nil
	}
	var cues []captions.Cue
	var ranges [][2]float64
	if old != nil {
		if progress := ReplacementCoverage(old.Source, old.Coverage, old.Cues); len(progress) > 0 {
			if err = json.Unmarshal(old.Cues, &cues); err != nil {
				return err
			}
			if err = json.Unmarshal(progress, &ranges); err != nil {
				return err
			}
		}
	}
	if !silent {
		cues = MergeRange(cues, relative, start, end)
	}
	ranges, err = withSkippedRanges(ctx, q, id, append(ranges, [2]float64{start, end}))
	if err != nil {
		return err
	}
	return writePartial(ctx, q, id, tag, cues, ranges)
}

func lockTranscriptPublication(ctx context.Context, q *db.Queries, id pgtype.UUID) error {
	if _, err := q.LockVideoForContext(ctx, id); err != nil {
		return err
	}
	return q.LockTranscriptForContext(ctx, id)
}

// continuePartial keeps the stored cues when this slice begins at the last cue
// and extends past it. A window inside the transcript is left alone.
func continuePartial(old *db.VideoTranscript, start, end float64) (cues []captions.Cue, ranges [][2]float64, ok bool) {
	if old == nil || len(old.Coverage) != 0 || end <= start {
		return nil, nil, false
	}
	if !captions.TranscriptHasSpeech(old.Text, old.Cues) {
		return nil, nil, false
	}
	if err := json.Unmarshal(old.Cues, &cues); err != nil || len(cues) == 0 {
		return nil, nil, false
	}
	cueEnd := 0.0
	for _, c := range cues {
		if c.End > cueEnd {
			cueEnd = c.End
		}
	}
	// The slice has to begin at the last cue. A later window would leave a gap.
	if cueEnd <= 0 || start+1 < cueEnd || start > cueEnd+1 || end <= cueEnd+0.5 {
		return nil, nil, false
	}
	return cues, [][2]float64{{0, cueEnd}}, true
}

// partialBase loads a partial transcript. replace is false when the row is a
// real complete transcript (NULL coverage) and must be left alone. A row whose
// only text is a silence placeholder is not complete, so the next slice can
// replace it.
func partialBase(old *db.VideoTranscript) (cues []captions.Cue, ranges [][2]float64, replace bool, err error) {
	if old == nil {
		return nil, nil, true, nil
	}
	if len(old.Coverage) == 0 {
		if captions.TranscriptHasSpeech(old.Text, old.Cues) {
			return nil, nil, false, nil
		}
		return nil, nil, true, nil
	}
	if err = json.Unmarshal(old.Cues, &cues); err != nil {
		return nil, nil, false, err
	}
	if err = json.Unmarshal(old.Coverage, &ranges); err != nil {
		return nil, nil, false, err
	}
	return cues, ranges, true, nil
}

// emptyRangeTag marks a coverage span that was scanned and had no speech.
// The element is [start, end, "empty"]. Readers that keep the first two
// numbers still count the span as covered.
const emptyRangeTag = "empty"

func marshalCoverage(cues []captions.Cue, ranges [][2]float64) []byte {
	if len(ranges) == 0 {
		coverage, _ := json.Marshal(ranges)
		return coverage
	}
	parts := make([]json.RawMessage, 0, len(ranges))
	for _, span := range ranges {
		var encoded []byte
		if coverageSpanHasSpeech(cues, span[0], span[1]) {
			encoded, _ = json.Marshal([]float64{span[0], span[1]})
		} else {
			encoded, _ = json.Marshal([]any{span[0], span[1], emptyRangeTag})
		}
		parts = append(parts, encoded)
	}
	coverage, err := json.Marshal(parts)
	if err != nil {
		coverage, _ = json.Marshal(ranges)
	}
	return coverage
}

func coverageSpanHasSpeech(cues []captions.Cue, start, end float64) bool {
	for _, cue := range cues {
		if cue.End <= start || cue.Start >= end {
			continue
		}
		if strings.TrimSpace(cue.Text) == "" || captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		return true
	}
	return false
}

// shiftRangeWords preserves a word that lies entirely across a slice edge.
// Once the neighboring audio is covered, include that word in its display
// cue without changing word times, text, cue order or the coverage ledger.
// Ranges are sorted and merged by withSkippedRanges.
func includeCoveredWords(cues []captions.Cue, ranges [][2]float64) {
	for i := range cues {
		c := &cues[i]
		for len(ranges) > 0 && ranges[0][1] <= c.Start {
			ranges = ranges[1:]
		}
		if len(ranges) == 0 {
			return
		}
		if c.Start < ranges[0][0] || c.End > ranges[0][1] || captions.IsSilencePlaceholder(c.Text) {
			continue
		}
		lo, hi := c.Start, c.End
		for _, w := range c.Words {
			if w.End > w.Start && w.Start >= ranges[0][0] && w.End <= ranges[0][1] {
				lo, hi = min(lo, w.Start), max(hi, w.End)
			}
		}
		// A different clock or an outlier needs realignment. Don't stretch
		// the caption across distant material or reverse adjacent cues.
		if c.Start-lo <= LeadInSeconds && hi-c.End <= LeadInSeconds && (i == 0 || lo >= cues[i-1].Start) {
			c.Start, c.End = lo, hi
		}
	}
}

func writePartial(ctx context.Context, q *db.Queries, id pgtype.UUID, tag language.Tag, cues []captions.Cue, ranges [][2]float64) error {
	includeCoveredWords(cues, ranges)
	raw, _ := json.Marshal(cues)
	coverage := marshalCoverage(cues, ranges)
	if err := q.UpsertPartialTranscript(ctx, &db.UpsertPartialTranscriptParams{VideoID: id, Lang: tag, Text: captions.PlainText(cues), Cues: raw, Coverage: coverage}); err != nil {
		return err
	}
	// The caption row is already written. A missed notify only delays the live progress stream.
	_ = db.NotifyVideoTranscript(ctx, q, id)
	return nil
}

// NextSlice returns the next uncovered window. ok is false when coverage
// already reaches duration. Gaps of a second or less are treated as covered.
func NextSlice(coverage [][2]float64, duration, sliceLen float64) (start, end float64, ok bool) {
	if duration <= 0 || sliceLen <= 0 {
		return 0, 0, false
	}
	cursor := 0.0
	for _, r := range mergeIntervals(coverage) {
		if r[1] <= cursor {
			continue
		}
		if r[0] > cursor+1 {
			end = min(cursor+sliceLen, r[0])
			if end > cursor+0.5 {
				return cursor, end, true
			}
		}
		if r[1] > cursor {
			cursor = r[1]
		}
	}
	if cursor >= duration-1 {
		return 0, 0, false
	}
	end = min(cursor+sliceLen, duration)
	if end <= cursor+0.5 {
		return 0, 0, false
	}
	return cursor, end, true
}

// PlanCaptionBatch returns up to limit non-overlapping slices from uncovered
// time. It never changes or mutates the caller's coverage.
func PlanCaptionBatch(coverage [][2]float64, duration, sliceLen float64, limit int) []CaptionPlan {
	if limit <= 0 {
		limit = 1
	}
	covered := append([][2]float64(nil), coverage...)
	plans := make([]CaptionPlan, 0, limit)
	for len(plans) < limit {
		start, end, ok := NextSlice(covered, duration, sliceLen)
		if !ok {
			break
		}
		plans = append(plans, CaptionPlan{Mode: CaptionSlice, Start: start, End: end, Yield: end < duration-1})
		covered = append(covered, [2]float64{start, end})
	}
	return plans
}

// withSkippedRanges unions manual skip ranges into a partial that is about to
// be stored. The next slice then starts after those ranges.
func withSkippedRanges(ctx context.Context, q *db.Queries, id pgtype.UUID, ranges [][2]float64) ([][2]float64, error) {
	if q == nil || !id.Valid {
		return mergeIntervals(ranges), nil
	}
	zones, err := q.ListProcessingDeadzones(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, zone := range zones {
		if zone == nil || !(zone.EndSeconds > zone.StartSeconds) {
			continue
		}
		ranges = append(ranges, [2]float64{zone.StartSeconds, zone.EndSeconds})
	}
	return mergeIntervals(ranges), nil
}

func mergeIntervals(in [][2]float64) [][2]float64 {
	if len(in) == 0 {
		return nil
	}
	ranges := append([][2]float64(nil), in...)
	sort.Slice(ranges, func(i, j int) bool { return ranges[i][0] < ranges[j][0] })
	merged := [][2]float64{ranges[0]}
	for _, r := range ranges[1:] {
		last := &merged[len(merged)-1]
		if r[0] <= last[1] {
			last[1] = max(last[1], r[1])
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// CoverageProgress reports union coverage, completed current-size windows,
// total current-size windows, and percent covered by time.
func CoverageProgress(coverage [][2]float64, duration, sliceLen float64) (covered float64, slicesDone, slicesTotal int, percent float64) {
	if duration <= 0 || sliceLen <= 0 {
		return 0, 0, 0, 0
	}
	ranges := mergeIntervals(coverage)
	for _, r := range ranges {
		start := max(0, r[0])
		end := min(duration, r[1])
		if end > start {
			covered += end - start
		}
	}
	slicesTotal = int(math.Ceil(duration / sliceLen))
	for i := 0; i < slicesTotal; i++ {
		start := float64(i) * sliceLen
		end := min(duration, start+sliceLen)
		for _, r := range ranges {
			if r[0] <= start+0.5 && r[1] >= end-0.5 {
				slicesDone++
				break
			}
		}
	}
	percent = math.Min(100, covered*100/duration)
	return covered, slicesDone, slicesTotal, percent
}

// PlanCaptionWork chooses a full pass, one slice, or no work.
// coverage is SQL NULL (empty) for a transcript stored as complete. No row
// means captions have not started. A long file whose cues already reach the
// end is done. Replacing that transcript is a separate explicit request.
func PlanCaptionWork(hasRow bool, coverage []byte, duration float64) (CaptionPlan, error) {
	if duration <= LongFileSeconds {
		return CaptionPlan{Mode: CaptionFull}, nil
	}
	if hasRow && len(coverage) == 0 {
		return CaptionPlan{Mode: CaptionDone}, nil
	}
	var ranges [][2]float64
	if len(coverage) > 0 {
		if err := json.Unmarshal(coverage, &ranges); err != nil {
			return CaptionPlan{}, fmt.Errorf("transcript coverage: %w", err)
		}
	}
	start, end, ok := NextSlice(ranges, duration, SliceSeconds)
	if !ok {
		return CaptionPlan{Mode: CaptionDone}, nil
	}
	return CaptionPlan{Mode: CaptionSlice, Start: start, End: end, Yield: end < duration-1}, nil
}

// LeadIn is the seconds of audio before start. A span at or before 0 has none.
func LeadIn(start float64) float64 {
	if start <= 0 {
		return 0
	}
	return LeadInSeconds
}

// ContiguousCovered walks merged coverage from time 0 and stops at the first
// gap larger than one second. The covered end is capped at duration.
func ContiguousCovered(coverage [][2]float64, duration float64) float64 {
	if duration <= 0 {
		return 0
	}
	cursor := 0.0
	for _, r := range mergeIntervals(coverage) {
		if r[1] <= cursor {
			continue
		}
		if r[0] > cursor+1 {
			break
		}
		if r[1] > cursor {
			cursor = r[1]
		}
	}
	if cursor > duration {
		return duration
	}
	return cursor
}

// FormatClock renders seconds as m:ss, or h:mm:ss at an hour or more.
func FormatClock(seconds float64) string {
	if seconds < 0 || math.IsNaN(seconds) {
		return "0:00"
	}
	total := int(math.Round(seconds))
	if total < 0 {
		total = 0
	}
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// CoveredLabel joins covered and duration as "covered / duration".
func CoveredLabel(covered, duration float64) string {
	return FormatClock(covered) + " / " + FormatClock(duration)
}

// TrimToSpan keeps cues whose midpoint is in [start, end).
// An empty result is an empty span, not an error.
func TrimToSpan(cues []captions.Cue, start, end float64) []captions.Cue {
	var out []captions.Cue
	for _, c := range cues {
		mid := (c.Start + c.End) / 2
		if mid >= start && mid < end {
			out = append(out, c)
		}
	}
	return out
}

// SpanCues shifts wav-relative cues by audioStart, keeps those whose midpoint
// is in [spanStart, spanEnd), then makes the times relative to spanStart.
// A cue that sits only in the lead-in is dropped. An empty result is an empty
// span, not an error. StoreSlice adds spanStart back when it saves the span.
// Word times already in source time are not shifted by audioStart; wav-relative
// words move once, with the cue. Blank tokens are dropped.
func SpanCues(relative []captions.Cue, audioStart, spanStart, spanEnd float64) []captions.Cue {
	shifted := make([]captions.Cue, len(relative))
	for i, c := range relative {
		c.Start += audioStart
		c.End += audioStart
		shifted[i] = c
	}
	kept := TrimToSpan(shifted, spanStart, spanEnd)
	for i := range kept {
		cueAbsStart, cueAbsEnd := kept[i].Start, kept[i].End
		kept[i].Start -= spanStart
		kept[i].End -= spanStart
		words := kept[i].Words
		if len(words) == 0 {
			continue
		}
		shiftedWords := make([]captions.Word, 0, len(words))
		lastEnd := max(cueAbsStart, spanStart)
		for _, word := range words {
			word.Text = strings.TrimSpace(word.Text)
			if word.Text == "" || !(word.End > word.Start) {
				continue
			}
			// Absolute source times are already in the stored frame. Adding
			// audioStart again pushes the start past the cue, and the cue-end
			// clamp then replaces every word end.
			if word.DTWCorrected || wordSharesCueFrame(word.Start, word.End, cueAbsStart-audioStart, cueAbsEnd-audioStart, audioStart) {
				word.Start += audioStart
				word.End += audioStart
			}
			// A clamp that erases the word used to drop it and leave the swear
			// in the cue text with no time. The spoken interval is the time.
			spokenStart, spokenEnd := word.Start, word.End
			if word.Start < cueAbsStart {
				word.Start = cueAbsStart
			}
			if word.Start < spanStart {
				word.Start = spanStart
			}
			if !word.DTWCorrected && word.Start < lastEnd {
				word.Start = lastEnd
			}
			if word.End > cueAbsEnd {
				word.End = cueAbsEnd
			}
			if word.End > spanEnd {
				word.End = spanEnd
			}
			if word.End <= word.Start {
				word.Start, word.End = spokenStart, spokenEnd
			}
			absEnd := word.End
			word.Start -= spanStart
			word.End -= spanStart
			shiftedWords = append(shiftedWords, word)
			lastEnd = absEnd
		}
		kept[i].Words = shiftedWords
		if strings.TrimSpace(kept[i].Text) == "" {
			kept[i].Text = captions.LineText(shiftedWords)
		}
	}
	return kept
}

// wordSharesCueFrame reports whether start/end use the cue's wav clock.
// Times already near the cue's source position are absolute and must not
// receive audioStart.
func wordSharesCueFrame(start, end, cueStart, cueEnd, audioStart float64) bool {
	if audioStart <= 0.5 || !(cueEnd > cueStart) {
		return true
	}
	mid := start
	if end > start {
		mid = (start + end) / 2
	}
	wavMid := (cueStart + cueEnd) / 2
	absMid := wavMid + audioStart
	return math.Abs(mid-wavMid) <= math.Abs(mid-absMid)
}

// shiftRangeWords copies words into source time. end stays the word end;
// it is not replaced by the cue end when start was pushed past the cue.
// A clamp that would erase a real interval keeps that interval. Blank text
// is not stored.
func shiftRangeWords(words []captions.Word, cueStart, cueEnd, offset float64) []captions.Word {
	if len(words) == 0 {
		return nil
	}
	out := make([]captions.Word, 0, len(words))
	lastEnd := cueStart
	for _, word := range words {
		word.Text = strings.TrimSpace(word.Text)
		if word.Text == "" {
			continue
		}
		start := word.Start + offset
		end := word.End + offset
		if !(end > start) {
			continue
		}
		spokenStart, spokenEnd := start, end
		if start < cueStart {
			start = cueStart
		}
		if !word.DTWCorrected && start < lastEnd {
			start = lastEnd
		}
		if end > cueEnd {
			end = cueEnd
		}
		if end <= start {
			start, end = spokenStart, spokenEnd
		}
		word.Start = start
		word.End = end
		out = append(out, word)
		lastEnd = end
	}
	return out
}

// PromptTail is the closing text of the last cue that ends at or before
// spanStart, trimmed to 200 runes. It is empty when no such cue exists.
func PromptTail(cues []captions.Cue, spanStart float64) string {
	const maxRunes = 200
	found := false
	var text string
	var bestEnd float64
	for _, c := range cues {
		if c.End > spanStart {
			continue
		}
		if found && c.End < bestEnd {
			continue
		}
		found = true
		bestEnd = c.End
		text = c.Text
	}
	if !found {
		return ""
	}
	text = strings.TrimSpace(text)
	rs := []rune(text)
	if len(rs) <= maxRunes {
		return text
	}
	return strings.TrimSpace(string(rs[len(rs)-maxRunes:]))
}
