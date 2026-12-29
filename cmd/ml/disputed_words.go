package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

var passageLexeme = regexp.MustCompile(`[\pL\pN]+(?:['’][\pL\pN]+)*`)

type passageSpan struct {
	Start     float64  `json:"start"`
	End       float64  `json:"end"`
	Score     float64  `json:"score"`
	Following []string `json:"following"`
}

func agreedVoice(spans []passageSpan, cue censor.RichCue) (passageSpan, bool) {
	if len(spans) != 2 || len(spans[0].Following) != 2 || !slices.Equal(spans[0].Following, spans[1].Following) {
		return passageSpan{}, false
	}
	a, b := spans[0], spans[1]
	for _, s := range spans {
		if !(s.Score >= .45 && s.Score <= 1 && cue.Start <= s.Start && s.Start < s.End && s.End <= cue.End && s.End-s.Start <= 1) {
			return passageSpan{}, false
		}
	}
	if math.Abs(a.Start-b.Start) > .1 || math.Abs(a.End-b.End) > .1 || min(a.End, b.End) <= max(a.Start, b.Start) {
		return passageSpan{}, false
	}
	a.Start, a.End, a.Score = min(a.Start, b.Start), max(a.End, b.End), min(a.Score, b.Score)
	return a, a.End-a.Start <= 1
}

func measureVoice(ctx context.Context, path, target string, cue censor.RichCue) (passageSpan, bool, error) {
	python := filepath.Join(envOr("RUNTIME_DIR", defaultRuntimeDir), "alignment", "bin", "python")
	if _, err := os.Stat(python); os.IsNotExist(err) {
		return passageSpan{}, false, nil
	}
	input, err := json.Marshal(map[string]any{"source": path, "word": target, "start": cue.Start, "end": cue.End})
	if err != nil {
		return passageSpan{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, filepath.Join(envOr("ALIGNMENT_APP_DIR", "/opt/alignment"), "passage.py"))
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		return passageSpan{}, false, fmt.Errorf("verify separated speech: %w", err)
	}
	var spans []passageSpan
	if err := json.Unmarshal(raw, &spans); err != nil {
		return passageSpan{}, false, err
	}
	span, ok := agreedVoice(spans, cue)
	return span, ok, nil
}

// Match the flagged occurrence and at least two neighboring words on the
// contextual read. Every eligible phrase must point to the same fresh word.
func contextualWord(before, after map[[3]string]phrasePosition, fresh []captions.Cue, at phrasePosition) (passageSpan, bool) {
	var result passageSpan
	var matched phrasePosition
	found := false
	for phrase, old := range before {
		offset := at.word - old.word
		if old.cue != at.cue || offset < 0 || offset > 2 {
			continue
		}
		next, ok := after[phrase]
		if !ok || next.cue < 0 {
			continue
		}
		next.word += offset
		if found && next != matched {
			return passageSpan{}, false
		}
		w := fresh[next.cue].Words[next.word]
		if !(w.Start < w.End && w.End-w.Start <= captions.LongWordSeconds) {
			return passageSpan{}, false
		}
		result, matched, found = passageSpan{Start: w.Start, End: w.End}, next, true
	}
	return result, found
}

func disputeLocation(cue censor.RichCue, target string) (slot, part int, pieces []string) {
	count := 0
	for _, s := range passageLexeme.FindAllString(cue.Text, -1) {
		if strings.EqualFold(s, target) {
			count++
		}
	}
	if count != 1 {
		return -1, 0, nil
	}
	slot = -1
	for i, w := range cue.Words {
		locs := passageLexeme.FindAllStringIndex(w.Text, -1)
		for j, loc := range locs {
			if !strings.EqualFold(w.Text[loc[0]:loc[1]], target) {
				continue
			}
			if slot >= 0 {
				return -1, 0, nil
			}
			slot, part = i, j
			for k, pos := range locs {
				first, last := pos[0], len(w.Text)
				if k == 0 {
					first = 0
				}
				if k+1 < len(locs) {
					last = locs[k+1][0]
				}
				pieces = append(pieces, w.Text[first:last])
			}
		}
	}
	return
}

func patchDisputedWord(raw json.RawMessage, slot, part int, pieces []string, span passageSpan) (json.RawMessage, error) {
	var cue map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cue); err != nil {
		return nil, err
	}
	var words []json.RawMessage
	if err := json.Unmarshal(cue["words"], &words); err != nil {
		return nil, err
	}
	var parts []json.RawMessage
	for i, text := range pieces {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(words[slot], &obj); err != nil {
			return nil, err
		}
		if len(pieces) > 1 {
			for _, key := range []string{"text", "w", "word"} {
				if _, ok := obj[key]; ok {
					obj[key], _ = json.Marshal(text)
				}
			}
			for _, key := range []string{"start", "end", "p", "score", "source_measured"} {
				delete(obj, key)
			}
		}
		if i == part {
			obj["start"], _ = json.Marshal(span.Start)
			obj["end"], _ = json.Marshal(span.End)
			if span.Score > 0 {
				obj["score"], _ = json.Marshal(span.Score)
				obj["source_measured"] = json.RawMessage("true")
			}
		}
		entry, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}
		parts = append(parts, entry)
	}
	cue["words"], _ = json.Marshal(slices.Replace(words, slot, slot+1, parts...))
	return json.Marshal(cue)
}

func hasHeldTimingReport(rows []*db.HeldExportsForTimingJobRow) bool {
	for _, row := range rows {
		if len(row.CensorResult) > 0 && string(row.CensorResult) != "null" {
			return true
		}
	}
	return false
}

type passageVoiceProbe func(context.Context, string, string, censor.RichCue) (passageSpan, bool, error)

// The source range can include several unrelated disputes. Select each with
// its own export's frozen settings. A legacy report can locate a unique cue
// by time but cannot distinguish overlapping cues or repeated words.
func disputeCue(previous []captions.Cue, target censor.TimingTarget, start, end float64) int {
	found := -1
	for i, c := range previous {
		if c.Start < start || c.End > end || c.End <= c.Start || c.End-c.Start > 20 {
			continue
		}
		if id := target.Occurrence; id != nil {
			if c.Start != id.CueStart || c.End != id.CueEnd {
				continue
			}
		} else if target.SourceTime < c.Start || target.SourceTime >= c.End {
			continue
		}
		if found >= 0 {
			return -1
		}
		found = i
	}
	return found
}

func disputeHit(cue censor.RichCue, target censor.TimingTarget, opt censor.Options) bool {
	matches := 0
	for _, h := range censor.WordHits([]censor.RichCue{cue}, opt) {
		if h.SourceMeasured || h.Word != target.Word {
			continue
		}
		if id := target.Occurrence; id != nil && (h.Occurrence == nil || id.Fingerprint == "" ||
			h.Occurrence.Fingerprint != id.Fingerprint || h.Occurrence.Index != id.Index) {
			continue
		}
		matches++
	}
	return matches == 1
}

// A stored token may join two speakers' words. Require a single flagged
// lexeme under this export's settings before considering a split.
func disputeLexeme(text string, opt censor.Options) string {
	hits := censor.WordHits([]censor.RichCue{{Text: text}}, opt)
	if len(hits) != 1 {
		return ""
	}
	parts := passageLexeme.FindAllString(hits[0].Word, -1)
	if len(parts) != 1 {
		return ""
	}
	return strings.ToLower(parts[0])
}

// A text-only occurrence needs an insertion, never an inferred subdivision
// of the preceding timestamp. ReplaceCueWords requires an unambiguous ordered
// match for all stored words and preserves each existing word's raw metadata.
func insertMeasuredDispute(raw json.RawMessage, cue censor.RichCue, target string, span alignment.Word) (json.RawMessage, error) {
	var words []alignment.Word
	found := false
	for _, text := range strings.Fields(cue.Text) {
		w := alignment.Word{Text: text, Untimed: true}
		if strings.EqualFold(strings.Trim(text, ".,?!:;\"'()"), target) {
			if found {
				return nil, wordalign.ErrUnconfirmedWord
			}
			w, found = span, true
			w.Text = text
		}
		words = append(words, w)
	}
	if !found {
		return nil, wordalign.ErrUnconfirmedWord
	}
	single, err := json.Marshal([]json.RawMessage{raw})
	if err != nil {
		return nil, err
	}
	updated, err := wordalign.ReplaceCueWords(single, 0, words)
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(updated, &rows); err != nil {
		return nil, err
	}
	return rows[0], nil
}

// The 20 second limit belongs to one voice-separation cut, not the entire
// Whisper pass. Probe each unique source occurrence at most once per job.
// A native timestamp can locate an occurrence but cannot confirm it.
func verifyHeldDisputes(ctx context.Context, job *db.MlJob, held []*db.HeldExportsForTimingJobRow, raw []byte, previous []captions.Cue, path string, probe passageVoiceProbe) ([]byte, int, error) {
	if !hasHeldTimingReport(held) {
		return raw, 0, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, err
	}
	if len(rows) != len(previous) {
		return nil, 0, fmt.Errorf("cue count changed during disputed word verification")
	}
	start, end := *job.RangeStart, *job.RangeEnd
	check, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	type key struct {
		cue  int
		word string
	}
	seen := map[key]bool{}
	count := 0
	for _, row := range held {
		if len(row.CensorResult) == 0 {
			continue
		}
		var report struct {
			Unconfirmed []censor.TimingTarget `json:"unconfirmed_words"`
			Unaligned   []censor.TimingTarget `json:"unaligned_words"`
		}
		if err := json.Unmarshal(row.CensorResult, &report); err != nil {
			return nil, 0, fmt.Errorf("read frozen timing disputes: %w", err)
		}
		opts, err := heldCensorOptions(ctx, []*db.HeldExportsForTimingJobRow{row})
		if err != nil {
			return nil, 0, err
		}
		opt := opts[0]
		for _, d := range append(report.Unaligned, report.Unconfirmed...) {
			if check.Err() != nil || len(seen) >= 8 {
				break
			}
			if d.VideoID != job.VideoID.String() || d.SourceTime < start || d.SourceTime >= end {
				continue
			}
			ci := disputeCue(previous, d, start, end)
			if ci < 0 {
				continue
			}
			var cue censor.RichCue
			if err := json.Unmarshal(rows[ci], &cue); err != nil {
				return nil, 0, err
			}
			if !disputeHit(cue, d, opt) {
				continue
			}
			target := disputeLexeme(d.Word, opt)
			if target == "" {
				continue
			}
			k := key{ci, target}
			if seen[k] {
				continue
			}
			slot, part, pieces := disputeLocation(cue, target)
			if slot < 0 {
				// A gap is eligible only for an unambiguous missing word.
				if len(passageLexeme.FindAllStringIndex(cue.Text, -1)) <= len(cue.Words) {
					continue
				}
			} else if cue.Words[slot].SourceMeasured {
				continue
			}
			seen[k] = true
			span, ok, err := probe(check, path, target, cue)
			if err != nil {
				if ctx.Err() != nil {
					return nil, 0, ctx.Err()
				}
				slog.WarnContext(ctx, "optional passage verifier unavailable", "job_id", job.ID.String(), "error", err)
				cancel()
				break
			}
			if !ok || !(span.Score >= .45 && span.Score <= 1 && cue.Start <= span.Start &&
				span.Start < span.End && span.End <= cue.End && span.End-span.Start <= 1) {
				continue
			}
			w := alignment.Word{Text: target, StartUS: int64(math.Round(span.Start * 1e6)), EndUS: int64(math.Round(span.End * 1e6)), Score: &span.Score, SourceMeasured: true}
			var updated json.RawMessage
			if slot < 0 {
				updated, err = insertMeasuredDispute(rows[ci], cue, target, w)
			} else {
				// Even the selected part of a compound must fit its retained
				// neighbors before splitting the original token.
				updated, err = wordalign.PatchCueWordSpans(rows[ci], map[int]alignment.Word{slot: w})
				if err == nil && len(pieces) > 1 {
					updated, err = patchDisputedWord(rows[ci], slot, part, pieces, span)
				}
			}
			if errors.Is(err, wordalign.ErrUnconfirmedWord) {
				continue
			}
			if err != nil {
				return nil, 0, err
			}
			var patched censor.RichCue
			if err := json.Unmarshal(updated, &patched); err != nil {
				return nil, 0, err
			}
			for _, h := range censor.WordHits([]censor.RichCue{patched}, opt) {
				if h.SourceMeasured && h.Aligned && math.Abs(h.Start-span.Start) < .000001 && math.Abs(h.End-span.End) < .000001 &&
					strings.EqualFold(passageLexeme.FindString(h.Word), target) {
					rows[ci] = updated
					count++
					break
				}
			}
		}
	}
	if count == 0 {
		return raw, 0, ctx.Err()
	}
	updated, err := json.Marshal(rows)
	return updated, count, err
}

func verifyDisputedWords(ctx context.Context, raw []byte, previous []captions.Cue, start, end float64, path string, options []censor.Options, read func() ([]captions.Cue, error)) ([]byte, int, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, err
	}
	var fresh []captions.Cue
	var before, after map[[3]string]phrasePosition
	count := 0
	for ci, old := range previous {
		if old.Start < start || old.End > end {
			continue
		}
		var cue censor.RichCue
		if err := json.Unmarshal(rows[ci], &cue); err != nil {
			return nil, 0, err
		}
		for _, opt := range options {
			for _, hit := range censor.WordHits([]censor.RichCue{cue}, opt) {
				terms := passageLexeme.FindAllString(hit.Word, -1)
				if hit.Aligned || len(terms) != 1 {
					continue
				}
				target := strings.ToLower(terms[0])
				slot, part, pieces := disputeLocation(cue, target)
				if slot < 0 {
					continue
				}
				w := cue.Words[slot]
				if w.SourceMeasured || w.Start == nil || w.End == nil {
					continue
				}
				var span passageSpan
				var ok bool
				if len(pieces) == 1 {
					if before == nil {
						var err error
						fresh, err = read()
						if err != nil {
							return nil, 0, err
						}
						before, after = uniqueTimedPhrases(previous, start, end), uniqueTimedPhrases(fresh, start, end)
					}
					// Splitting a prior token may have shifted indexes in this cue.
					for at, word := range old.Words {
						if strings.EqualFold(word.Text, w.Text) {
							span, ok = contextualWord(before, after, fresh, phrasePosition{ci, at})
							break
						}
					}
				} else {
					var err error
					span, ok, err = measureVoice(ctx, path, target, cue)
					if err != nil {
						return nil, 0, err
					}
				}
				if !ok || span.Start < cue.Start || span.End > cue.End || span.Start >= *w.End || span.End <= *w.Start {
					continue
				}
				if slot > 0 && cue.Words[slot-1].End != nil && span.Start+.10 < *cue.Words[slot-1].End {
					continue
				}
				if slot+1 < len(cue.Words) && cue.Words[slot+1].Start != nil && span.End-.10 > *cue.Words[slot+1].Start {
					continue
				}
				updated, err := patchDisputedWord(rows[ci], slot, part, pieces, span)
				if err != nil {
					return nil, 0, err
				}
				var patched censor.RichCue
				if err = json.Unmarshal(updated, &patched); err != nil {
					return nil, 0, err
				}
				for _, h := range censor.WordHits([]censor.RichCue{patched}, opt) {
					if h.Aligned && h.Start == span.Start && h.End == span.End && strings.EqualFold(passageLexeme.FindString(h.Word), target) {
						rows[ci], cue = updated, patched
						count++
						break
					}
				}
			}
		}
	}
	if count == 0 {
		return raw, 0, nil
	}
	updated, err := json.Marshal(rows)
	return updated, count, err
}
