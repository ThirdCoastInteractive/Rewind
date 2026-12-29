package censor

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/pkg/captions"
)

// RichWord is one transcript token. A nil start or end means the word is not aligned.
type RichWord struct {
	Text           string   `json:"text"`
	Word           string   `json:"word"`
	Start          *float64 `json:"start"`
	End            *float64 `json:"end"`
	SourceMeasured bool     `json:"source_measured,omitempty"`
}

// UnmarshalJSON accepts a token stored as text, word, or w.
func (w *RichWord) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Text           string   `json:"text"`
		Word           string   `json:"word"`
		W              string   `json:"w"`
		Start          *float64 `json:"start"`
		End            *float64 `json:"end"`
		SourceMeasured bool     `json:"source_measured"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	text := strings.TrimSpace(wire.Text)
	if text == "" {
		text = strings.TrimSpace(wire.Word)
	}
	if text == "" {
		text = strings.TrimSpace(wire.W)
	}
	word := strings.TrimSpace(wire.Word)
	if word == "" {
		word = text
	}
	*w = RichWord{Text: text, Word: word, Start: wire.Start, End: wire.End, SourceMeasured: wire.SourceMeasured}
	return nil
}

// RichCue is a transcript cue that keeps word timestamps when the JSON has them.
type RichCue struct {
	Start float64    `json:"start"`
	End   float64    `json:"end"`
	Text  string     `json:"text"`
	Words []RichWord `json:"words,omitempty"`
}

// Hit keeps the source word time and the containing cue for alignment diagnostics.
type Hit struct {
	Occurrence     *Occurrence `json:"-"`
	Word           string
	Start          float64
	End            float64
	CueStart       float64
	CueEnd         float64
	Aligned        bool
	SourceMeasured bool
}

// Cut is one stitch segment. SourceStart is the source in-point S.
// ExportStart is the segment position E on the export timeline.
// Duration is the export length. Speed is the playback rate: zero and one
// keep a one-to-one source window. Any other rate reads Duration*Speed of
// source and maps that audio onto Duration, matching the encoder. An
// audio-split cut leaves Speed at zero because Duration is already the
// sound window.
type Cut struct {
	SegmentID   string
	VideoID     string
	SourceStart float64
	ExportStart float64
	Duration    float64
	Speed       float64
}

// Beep is one censor row on the export timeline.
// Untimed is set when the row did not come from a stored word time.
// Partial stays false.
type Beep struct {
	Word      string
	SegmentID string
	VideoID   string
	WordStart float64
	WordEnd   float64
	Start     float64
	End       float64
	Delta     float64
	Partial   bool
	Untimed   bool
	sortAt    float64
}

// LoadRich reads stored cues and keeps word timestamps.
func LoadRich(raw []byte) ([]RichCue, error) {
	raw = bytesTrim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var cues []RichCue
	if err := json.Unmarshal(raw, &cues); err == nil {
		return cues, nil
	}
	var wrap struct {
		Cues []RichCue `json:"cues"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil, err
	}
	return wrap.Cues, nil
}

// WordHits lists lexicon matches. A stored word is aligned only when WordValid
// accepts it. Text-only matches, including a one-word cue, stay unaligned.
func WordHits(cues []RichCue, o Options) []Hit {
	if !o.Enabled || len(cues) == 0 {
		return nil
	}
	o.Normalize()
	m := newMatcher(o)
	var out []Hit
	for _, cue := range cues {
		hits := cueWordHits(cue, m)
		identifyHits(cue, hits)
		out = append(out, hits...)
	}
	return out
}

func cueWordHits(cue RichCue, m matcher) []Hit {
	if len(cue.Words) > 0 {
		return wordListHits(cue, m, nil, nil)
	}
	return textOnlyHits(cue, m)
}

func wordListHits(cue RichCue, m matcher, long, playback *[]int) []Hit {
	type indexedHit struct {
		hit     Hit
		wordIdx int
		keys    []string
	}
	var indexed []indexedHit
	seen := map[string]int{}
	for i, w := range cue.Words {
		text := strings.TrimSpace(w.Text)
		if text == "" {
			text = strings.TrimSpace(w.Word)
		}
		if text == "" {
			continue
		}
		valid := WordValid(w, cue.Start, cue.End)
		var keys []string
		if m.wordBlocked(text) {
			keys = []string{fold(text)}
		} else if valid {
			// Whisper can attach words separated by dashes, punctuation or
			// spaces to one timestamp. Keep that interval intact.
			keys = timedCompoundParts(text, m)
		}
		if len(keys) == 0 {
			continue
		}
		for _, key := range keys {
			seen[key]++
		}
		h := Hit{Word: text, CueStart: cue.Start, CueEnd: cue.End, Aligned: valid}
		if valid {
			h.Start, h.End = *w.Start, *w.End
			h.SourceMeasured = w.SourceMeasured
		} else if long != nil && NeedsSourceCheck(w) {
			*long = append(*long, i)
		}
		indexed = append(indexed, indexedHit{hit: h, wordIdx: i, keys: keys})
	}
	used := make([]bool, len(cue.Words))
	var compounds []Hit
	textHits := textOnlyHits(cue, m)
	for _, h := range textHits {
		key := fold(h.Word)
		if seen[key] > 0 {
			seen[key]--
			continue
		}
		lo, hi, start, end, ok := matchConsecutiveAlignedWords(cue.Words, cue, key, used)
		if !ok {
			continue
		}
		h.SourceMeasured = true
		for idx := lo; idx <= hi; idx++ {
			h.SourceMeasured = h.SourceMeasured && cue.Words[idx].SourceMeasured
			used[idx] = true
		}
		h.Start, h.End, h.Aligned = start, end, true
		compounds = append(compounds, h)
	}

	// Collect the actual token indexes, even when an unrelated word
	// overlaps a blocked word in time.
	if playback != nil {
		for _, item := range indexed {
			// Include missing times so these words also get the contextual
			// retry. Being a target never counts as alignment evidence.
			used[item.wordIdx] = true
		}
		for i, matched := range used {
			if matched && !cue.Words[i].SourceMeasured {
				*playback = append(*playback, i)
			}
		}
		return nil
	}
	// Count each interval once. A stored "shit" consumed as part of
	// "bull-shit" cannot also cover a separate "shit" in the cue.
	clear(seen)
	hits := make([]Hit, 0, len(indexed)+len(compounds))
	for _, item := range indexed {
		if used[item.wordIdx] {
			continue
		}
		hits = append(hits, item.hit)
		for _, key := range item.keys {
			seen[key]++
		}
	}
	for _, h := range compounds {
		hits = append(hits, h)
		seen[fold(h.Word)]++
	}
	for _, h := range textHits {
		key := fold(h.Word)
		if seen[key] > 0 {
			seen[key]--
			continue
		}
		hits = append(hits, h)
	}
	return hits
}

// matchConsecutiveAlignedWords matches a hyphenated or split blocked compound
// (such as "bull-shit", "mother-fucker", or "f-u-c-k") against consecutive
// valid timed tokens in cue.Words.
func matchConsecutiveAlignedWords(words []RichWord, cue RichCue, targetKey string, used []bool) (lo, hi int, start, end float64, ok bool) {
	if targetKey == "" || len(words) < 2 {
		return 0, 0, 0, 0, false
	}
	const maxSpanWords = 6
	for i := 0; i < len(words); i++ {
		if used[i] || !WordValid(words[i], cue.Start, cue.End) {
			continue
		}
		var b strings.Builder
		limit := i + maxSpanWords
		if limit > len(words) {
			limit = len(words)
		}
		for j := i; j < limit; j++ {
			if used[j] || !WordValid(words[j], cue.Start, cue.End) {
				break
			}
			if j > i && (*words[j].Start < *words[j-1].Start || *words[j].End <= *words[j-1].End) {
				break
			}
			text := strings.TrimSpace(words[j].Text)
			if text == "" {
				text = strings.TrimSpace(words[j].Word)
			}
			part := fold(text)
			if part == "" {
				break
			}
			b.WriteString(part)
			joined := b.String()
			if !strings.HasPrefix(targetKey, joined) {
				break
			}
			if j > i && joined == targetKey {
				s, e := *words[i].Start, *words[j].End
				if finiteFloat(s) && finiteFloat(e) && e > s && e-s <= WordMaxDur {
					return i, j, s, e, true
				}
			}
		}
	}
	return 0, 0, 0, 0, false
}

// timedCompoundParts uses the cue scanner so a token such as "big-ass"
// or "oh—shit" matches the same blocked parts as its caption text.
func timedCompoundParts(text string, m matcher) []string {
	if !strings.ContainsFunc(text, func(r rune) bool { return r == '-' || !isTokenRune(r) }) {
		return nil
	}
	var keys []string
	for _, group := range scanGroups(text) {
		for _, part := range group.hitParts(m) {
			if key := fold(part.raw); key != "" {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

func textOnlyHits(cue RichCue, m matcher) []Hit {
	groups := scanGroups(cue.Text)
	if len(groups) == 0 {
		return nil
	}
	var hits []Hit
	for _, g := range groups {
		for _, part := range g.hitParts(m) {
			h := Hit{Word: part.raw, CueStart: cue.Start, CueEnd: cue.End}
			hits = append(hits, h)
		}
	}
	return hits
}

// WordMaxDur is the longest accepted single-word alignment, in seconds.
const WordMaxDur = 3

const TimingVersion = "whisper-words-v4"

// NeedsSourceCheck identifies long estimates during source alignment.
// A valid stored word is usable for export without remeasurement.
func NeedsSourceCheck(w RichWord) bool {
	return !w.SourceMeasured && w.Start != nil && w.End != nil && *w.End-*w.Start > captions.LongWordSeconds
}

// PlaybackCensorWords returns only unverified tokens participating in
// a blocked occurrence. A split compound may span several stored tokens.
func PlaybackCensorWords(cue RichCue, opt Options) []int {
	if !opt.Enabled {
		return nil
	}
	var indexes []int
	opt.Normalize()
	wordListHits(cue, newMatcher(opt), nil, &indexes)
	return indexes
}

// LongCensorWords identifies the stored token indexes that require a source
// check. An unrelated slow word in a caption does not start a measurement.
func LongCensorWords(cue RichCue, opt Options) []int {
	if !opt.Enabled || !slices.ContainsFunc(cue.Words, NeedsSourceCheck) {
		return nil
	}
	var indexes []int
	opt.Normalize()
	wordListHits(cue, newMatcher(opt), &indexes, nil)
	return indexes
}

// WordValid accepts a plausible word interval. A word may straddle a cue
// boundary, since caption and audio boundaries are measured independently.
func WordValid(w RichWord, cueStart, cueEnd float64) bool {
	if strings.TrimSpace(w.Text) == "" && strings.TrimSpace(w.Word) == "" || w.Start == nil || w.End == nil {
		return false
	}
	start, end := *w.Start, *w.End
	if !finiteFloat(start) || !finiteFloat(end) || start < 0 || end <= start || end-start > WordMaxDur {
		return false
	}
	margin := .25
	if w.SourceMeasured {
		// A measured phrase can extend past a stale caption edge.
		margin = .60
	}
	return !(cueEnd > cueStart) || (end > cueStart-margin && start < cueEnd+margin)
}

func finiteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// Place maps word hits through stitch cuts.
// A stored word at source time T in a cut that starts at source S and export
// offset E is beeped at E+(T-S), expanded by pad seconds, and clamped to that
// cut. Placement of a timed word uses that word's own start and end, not the
// cue. A word audible in more than one cut produces one beep per cut.
// Unaligned hits remain available for repair and have no audio interval.
func Place(hits []Hit, cuts []Cut, pad float64) []Beep {
	if len(hits) == 0 || len(cuts) == 0 {
		return nil
	}
	if math.IsNaN(pad) || math.IsInf(pad, 0) || pad < 0 {
		pad = 0
	}
	var out []Beep
	for _, hit := range hits {
		if !hit.Aligned {
			continue
		}
		for _, cut := range cuts {
			if cut.Duration <= 0 {
				continue
			}
			row, ok := alignedBeep(hit, cut, pad)
			if ok {
				out = append(out, row)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	sortBeeps(out)
	return out
}

// speedScales reports a playback rate the encoder actually applies.
func speedScales(speed float64) bool {
	return speed != 0 && speed != 1 && finiteFloat(speed)
}

// SourceRead is the source-time window whose audio is heard in this cut.
func (c Cut) SourceRead() (float64, float64) {
	span := c.Duration
	if speedScales(c.Speed) {
		span = c.Duration * c.Speed
	}
	if span < 0 || !finiteFloat(span) {
		span = 0
	}
	return c.SourceStart, c.SourceStart + span
}

// ExportScale is export seconds per source second. Identity is 1.
func (c Cut) ExportScale() float64 {
	if !speedScales(c.Speed) {
		return 1
	}
	return 1 / c.Speed
}

// OverlapsSource reports whether a source interval is audible in this cut.
func (c Cut) OverlapsSource(start, end float64) bool {
	src0, src1 := c.SourceRead()
	if !(src1 > src0) || end < start {
		return false
	}
	if end == start {
		return start >= src0 && start < src1
	}
	return end > src0 && start < src1
}

func alignedBeep(hit Hit, cut Cut, pad float64) (Beep, bool) {
	wordStart, wordEnd, beepStart, beepEnd, ok := paddedCutRange(hit.Start, hit.End, cut, pad)
	if !ok {
		return Beep{}, false
	}
	return Beep{
		Word:      hit.Word,
		SegmentID: cut.SegmentID,
		VideoID:   cut.VideoID,
		WordStart: wordStart,
		WordEnd:   wordEnd,
		Start:     beepStart,
		End:       beepEnd,
		Delta:     beepStart - wordStart,
		sortAt:    wordStart,
	}, true
}

// paddedCutRange clips a source interval to the cut, maps it onto the export
// timeline, and expands it by pad the same way a word beep does.
func paddedCutRange(a, b float64, cut Cut, pad float64) (rawStart, rawEnd, beepStart, beepEnd float64, ok bool) {
	src0, src1 := cut.SourceRead()
	if !overlaps(a, b, src0, src1) {
		return 0, 0, 0, 0, false
	}
	if a < src0 {
		a = src0
	}
	if b > src1 {
		b = src1
	}
	scale := cut.ExportScale()
	rawStart = cut.ExportStart + (a-src0)*scale
	rawEnd = cut.ExportStart + (b-src0)*scale
	beepStart = rawStart - pad
	beepEnd = rawEnd + pad
	if beepEnd-beepStart < minAudible {
		extra := minAudible - (beepEnd - beepStart)
		beepStart -= extra / 2
		beepEnd += extra / 2
	}
	seg0 := cut.ExportStart
	seg1 := cut.ExportStart + cut.Duration
	if beepStart < seg0 {
		beepStart = seg0
	}
	if beepEnd > seg1 {
		beepEnd = seg1
	}
	if beepEnd <= beepStart {
		return 0, 0, 0, 0, false
	}
	return rawStart, rawEnd, beepStart, beepEnd, true
}

func overlaps(a0, a1, b0, b1 float64) bool {
	return a1 > b0 && a0 < b1
}

func sortBeeps(out []Beep) {
	for i := 1; i < len(out); i++ {
		row := out[i]
		j := i
		for j > 0 && (out[j-1].sortAt > row.sortAt || (out[j-1].sortAt == row.sortAt && out[j-1].Word > row.Word)) {
			out[j] = out[j-1]
			j--
		}
		out[j] = row
	}
}
