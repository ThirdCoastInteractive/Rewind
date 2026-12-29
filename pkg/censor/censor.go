// Package censor finds curse words in transcript cues and describes how an
// export should cover them. Detection is whole-token. Callers pass the same
// Options into audio, subtitle text, and the timeline.
package censor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	minAudible     = 0.08
	mergeGap       = 0.05
	zeroCueWindow  = 0.12
	displaySpanCap = 4000
	minExtraLen    = 2
	minStemLen     = 3
	defaultPadMS   = 50
)

// Span is a half-open spoken hit in seconds.
// Kind is "word" or "cue". Empty means word.
type Span struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Word  string  `json:"word"`
	Kind  string  `json:"kind,omitempty"`
}

// Options is the export-time curse filter. Nil at enqueue means "use the
// saved default, and only store it when that default is on."
type Options struct {
	Enabled  bool    `json:"enabled"`
	Mode     string  `json:"mode"`
	Mask     string  `json:"mask"`
	Moderate bool    `json:"moderate"`
	Mild     bool    `json:"mild"`
	Extra    string  `json:"extra"`
	Allow    string  `json:"allow"`
	PadMS    float64 `json:"pad_ms"`
	ToneHz   float64 `json:"tone_hz"`
	Clip     string  `json:"clip"`
	Pitch    float64 `json:"pitch,omitempty"`
}

// Normalize fills empty mode and mask and clamps numeric fields into range.
// An out-of-range or non-finite pad becomes 50. Explicit zero stays zero.
// It is idempotent.
func (o *Options) Normalize() {
	if o == nil {
		return
	}
	o.Mode = strings.ToLower(strings.TrimSpace(o.Mode))
	if o.Mode == "" {
		o.Mode = "silence"
	}
	o.Mask = strings.ToLower(strings.TrimSpace(o.Mask))
	switch o.Mask {
	case "", "asterisks":
		o.Mask = "asterisks"
	case "bleep", "[bleep]":
		o.Mask = "bleep"
	}
	o.Extra = strings.TrimSpace(o.Extra)
	o.Allow = strings.TrimSpace(o.Allow)
	o.Clip = strings.TrimSpace(o.Clip)
	if math.IsNaN(o.PadMS) || math.IsInf(o.PadMS, 0) || o.PadMS < 0 || o.PadMS > 500 {
		o.PadMS = defaultPadMS
	}
	o.PadMS = math.Round(o.PadMS)
	if math.IsNaN(o.ToneHz) || math.IsInf(o.ToneHz, 0) || o.ToneHz < 200 || o.ToneHz > 4000 {
		o.ToneHz = 1000
	}
	o.ToneHz = math.Round(o.ToneHz)
	if o.Mode != "pitch" {
		o.Pitch = 0
	} else if o.Pitch == 0 || math.IsNaN(o.Pitch) || math.IsInf(o.Pitch, 0) || o.Pitch < 0.5 || o.Pitch > 2 {
		o.Pitch = 0.75
	}
}

// Valid reports a problem only when the filter is on.
func (o Options) Valid() error {
	if !o.Enabled {
		return nil
	}
	switch o.Mode {
	case "silence", "tone", "pitch", "clip":
	default:
		return errf("censor mode must be silence, tone, pitch, or clip")
	}
	switch o.Mask {
	case "asterisks", "bleep":
	default:
		return errf("censor mask must be asterisks or bleep")
	}
	if o.PadMS < 0 || o.PadMS > 500 {
		return errf("censor pad must be 0–500 ms")
	}
	if o.ToneHz < 200 || o.ToneHz > 4000 {
		return errf("censor tone must be 200–4000 Hz")
	}
	if o.Mode == "clip" && o.Clip == "" {
		return errf("censor clip mode needs an uploaded sound")
	}
	return nil
}

// ConfigJSON is the saved options for a page to display. Exports do not read it back.
func ConfigJSON(ctx context.Context) string {
	b, err := json.Marshal(FromRuntime(ctx))
	if err != nil {
		return "{}"
	}
	return string(b)
}

// TranscriptRepairOptions keeps the broader source vocabulary intact even
// when an export only covers strong profanity and slurs.
func TranscriptRepairOptions() Options {
	return Options{Enabled: true, Moderate: true}
}

// FromRuntime reads the saved curse-word settings.
func FromRuntime(ctx context.Context) Options {
	o := Options{
		Enabled:  runtimecfg.Bool(ctx, "censor.enabled"),
		Mode:     runtimecfg.String(ctx, "censor.mode"),
		Mask:     runtimecfg.String(ctx, "censor.mask"),
		Moderate: runtimecfg.Bool(ctx, "censor.moderate"),
		Mild:     runtimecfg.Bool(ctx, "censor.mild"),
		Extra:    runtimecfg.String(ctx, "censor.extra"),
		Allow:    runtimecfg.String(ctx, "censor.allow"),
		PadMS:    float64(runtimecfg.Int(ctx, "censor.pad_ms")),
		ToneHz:   float64(runtimecfg.Int(ctx, "censor.tone_hz")),
		Clip:     runtimecfg.String(ctx, "censor.clip"),
	}
	o.Normalize()
	return o
}

// Resolve applies an explicit editor payload, or the saved runtime options when
// the payload is missing. A disabled saved value stays a zero Options value so
// existing export hashes do not change.
func Resolve(explicit *Options, saved Options) Options {
	if explicit == nil {
		if !saved.Enabled {
			return Options{}
		}
		saved.Normalize()
		return saved
	}
	o := *explicit
	o.Normalize()
	return o
}

// Tag is empty while the filter is off. Otherwise it is "~c" plus 8 hex
// characters of the normalized options, used as a clip-export variant suffix.
func (o Options) Tag() string {
	if !o.Enabled {
		return ""
	}
	n := o
	n.Normalize()
	raw, err := json.Marshal(n)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "~c" + hex.EncodeToString(sum[:4])
}

// VariantName appends the censor tag to a clip-export variant.
func VariantName(base string, o Options) string {
	tag := o.Tag()
	if tag == "" {
		return base
	}
	return base + tag
}

var variantTag = regexp.MustCompile(`~c[0-9a-f]{8}$`)

// BaseVariant strips a censor tag. Crop ids and other variant text stay.
func BaseVariant(v string) string {
	return variantTag.ReplaceAllString(v, "")
}

// LoadCues reads stored transcript cues without collapsing words into phrases.
func LoadCues(raw []byte) ([]captions.Cue, error) {
	raw = bytesTrim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var cues []captions.Cue
	if err := json.Unmarshal(raw, &cues); err == nil {
		return cues, nil
	}
	var wrap struct {
		Cues []captions.Cue `json:"cues"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil, err
	}
	return wrap.Cues, nil
}

// Find returns padded, merged hits in source time. An empty slice means the
// filter is off, or the cues contain no match.
func Find(cues []captions.Cue, o Options) []Span {
	if !o.Enabled {
		return nil
	}
	o.Normalize()
	m := newMatcher(o)
	var spans []Span
	for _, cue := range cues {
		spans = append(spans, cueHits(cue, m)...)
	}
	return finishSpans(spans, o.PadMS/1000, displaySpanCap)
}

// ForAudio copies spans for the audio filter. Hits closer than 50ms merge.
// Distant hits stay separate, so the words between them are not replaced.
func ForAudio(spans []Span) []Span {
	return finishSpans(append([]Span(nil), spans...), 0, 0)
}

// Window shifts source-time spans into a clip or segment that starts at
// start and lasts dur seconds. Times outside the window are dropped.
func Window(spans []Span, start, dur float64) []Span {
	if dur <= 0 || len(spans) == 0 {
		return nil
	}
	end := start + dur
	out := make([]Span, 0, len(spans))
	for _, s := range spans {
		a, b := s.Start, s.End
		if b <= start || a >= end {
			continue
		}
		if a < start {
			a = start
		}
		if b > end {
			b = end
		}
		a -= start
		b -= start
		if b <= a {
			continue
		}
		out = append(out, Span{Start: a, End: b, Word: s.Word})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MaskText replaces matched tokens. Asterisks keep the token length.
// [bleep] replaces the token with that marker. The result is never empty
// when the input had a match. A disabled filter returns the input unchanged.
func MaskText(text string, o Options) string {
	if !o.Enabled || text == "" {
		return text
	}
	o.Normalize()
	m := newMatcher(o)
	groups := scanGroups(text)
	var b strings.Builder
	last := 0
	replaced := false
	for _, g := range groups {
		hits := g.hitParts(m)
		if len(hits) == 0 {
			continue
		}
		if len(hits) == 1 && hits[0].b0 == g.b0 && hits[0].b1 == g.b1 {
			b.WriteString(text[last:g.b0])
			b.WriteString(maskToken(text[g.b0:g.b1], o.Mask))
			last = g.b1
			replaced = true
			continue
		}
		for _, h := range hits {
			b.WriteString(text[last:h.b0])
			b.WriteString(maskToken(text[h.b0:h.b1], o.Mask))
			last = h.b1
			replaced = true
		}
	}
	if !replaced {
		return text
	}
	b.WriteString(text[last:])
	out := b.String()
	if strings.TrimSpace(out) == "" {
		if o.Mask == "bleep" {
			return "[bleep]"
		}
		return "****"
	}
	return out
}

// CanonicalAlignmentToken returns an unmasked, aligner-friendly spelling for
// a single explicitly obfuscated blocked token. The returned spelling is used
// only as forced-alignment input; callers must restore the original surface
// form after alignment so transcript text and censor matching remain intact.
// It intentionally handles only aliases whose spoken lexeme is unambiguous.
func CanonicalAlignmentToken(raw string, o Options) (string, bool) {
	if !o.Enabled || !hasAlignmentObfuscation(raw) {
		return raw, false
	}
	o.Normalize()
	m := newMatcher(o)
	if !m.wordBlocked(raw) {
		return raw, false
	}
	folded := fold(raw)
	if target, ok := canonicalBlockedAlias[folded]; ok {
		if m.wordBlocked(target) {
			return target, true
		}
		return raw, false
	}
	if folded != "" && isPlainLowerASCII(folded) && folded != strings.ToLower(raw) && m.wordBlocked(folded) {
		return folded, true
	}
	return raw, false
}

var canonicalBlockedAlias = map[string]string{
	"fck":    "fuck",
	"fk":     "fuck",
	"fcks":   "fucks",
	"fks":    "fucks",
	"fcking": "fucking",
	"fking":  "fucking",
	"fckin":  "fuckin",
	"fkin":   "fuckin",
	"fcked":  "fucked",
	"fked":   "fucked",
	"fcker":  "fucker",
	"fker":   "fucker",
	"fckers": "fuckers",
	"fkers":  "fuckers",
	"ahole":  "asshole",
	"aholes": "assholes",
	"mfer":   "motherfucker",
	"mfers":  "motherfuckers",
}

func hasAlignmentObfuscation(raw string) bool {
	if strings.ContainsAny(separateExclamations(raw), "*#_@$!-") {
		return true
	}
	hasLetter, hasDigit := false, false
	for _, r := range raw {
		if unicode.IsLetter(r) {
			hasLetter = true
		} else if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	return hasLetter && hasDigit
}

func isPlainLowerASCII(s string) bool {
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return s != ""
}

type matcher struct {
	moderate, mild bool
	extra, allow   map[string]struct{}
}

func newMatcher(o Options) matcher {
	return matcher{
		moderate: o.Moderate || o.Mild,
		mild:     o.Mild,
		extra:    parseList(o.Extra),
		allow:    parseList(o.Allow),
	}
}

func (m matcher) listed(w string) bool {
	if _, ok := m.extra[w]; ok {
		return true
	}
	switch builtinKind[w] {
	case "strong", "slur":
		return true
	case "moderate":
		return m.moderate
	case "mild":
		return m.mild
	}
	return false
}

func (m matcher) wordBlocked(raw string) bool {
	forms := foldForms(raw)
	if len(forms) == 0 {
		return false
	}
	var stems []string
	for _, f := range forms {
		stems = append(stems, stemForms(f)...)
	}
	for _, f := range forms {
		if allowed(m, f) {
			return false
		}
	}
	for _, s := range stems {
		if allowed(m, s) {
			return false
		}
	}
	for _, f := range forms {
		if m.listed(f) {
			return true
		}
	}
	for _, s := range stems {
		if m.listed(s) {
			return true
		}
	}
	return false
}

func allowed(m matcher, w string) bool {
	_, ok := m.allow[w]
	return ok
}

type piece struct {
	raw    string
	b0, b1 int
	r0, r1 int
}

type group struct {
	raw    string
	b0, b1 int
	r0, r1 int
	parts  []piece
}

func (g group) hitParts(m matcher) []piece {
	joined := strings.ReplaceAll(g.raw, "-", "")
	if m.wordBlocked(joined) || (len(g.parts) == 1 && m.wordBlocked(g.raw)) {
		return []piece{{raw: g.raw, b0: g.b0, b1: g.b1, r0: g.r0, r1: g.r1}}
	}
	var hits []piece
	for _, p := range g.parts {
		if m.wordBlocked(p.raw) {
			hits = append(hits, p)
		}
	}
	return hits
}

func cueHits(cue captions.Cue, m matcher) []Span {
	text := cue.Text
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if len(cue.Words) > 0 {
		rich := RichCue{Start: cue.Start, End: cue.End, Text: cue.Text, Words: make([]RichWord, len(cue.Words))}
		for i, w := range cue.Words {
			s, e := w.Start, w.End
			rich.Words[i] = RichWord{Text: w.Text, Word: w.Text, Start: &s, End: &e, SourceMeasured: w.SourceMeasured}
		}
		hits := wordListHits(rich, m, nil, nil)
		var out []Span
		unaligned := map[string]int{}
		for _, h := range hits {
			if h.Aligned && h.End > h.Start {
				out = append(out, Span{Start: h.Start, End: h.End, Word: h.Word, Kind: "word"})
			} else if key := fold(h.Word); key != "" {
				unaligned[key]++
			}
		}
		if len(unaligned) > 0 {
			groups := scanGroups(text)
			runeLen := utf8.RuneCountInString(text)
			for _, g := range groups {
				for _, h := range g.hitParts(m) {
					key := fold(h.raw)
					if key == "" || unaligned[key] == 0 {
						continue
					}
					unaligned[key]--
					start, end := tokenTimes(cue, h.r0, h.r1, runeLen, len(groups) == 1 && h.b0 == g.b0 && h.b1 == g.b1)
					if end > start {
						out = append(out, Span{Start: start, End: end, Word: h.raw, Kind: "cue"})
					}
				}
			}
		}
		return out
	}
	groups := scanGroups(text)
	if len(groups) == 0 {
		return nil
	}
	runeLen := utf8.RuneCountInString(text)
	var out []Span
	for _, g := range groups {
		for _, h := range g.hitParts(m) {
			start, end := tokenTimes(cue, h.r0, h.r1, runeLen, len(groups) == 1 && h.b0 == g.b0 && h.b1 == g.b1)
			if end <= start {
				continue
			}
			out = append(out, Span{Start: start, End: end, Word: h.raw})
		}
	}
	return out
}

func tokenTimes(cue captions.Cue, r0, r1, runeLen int, sole bool) (float64, float64) {
	if sole || runeLen <= 0 {
		start, end := cue.Start, cue.End
		if end <= start {
			return cue.Start - zeroCueWindow/2, cue.Start + zeroCueWindow/2
		}
		return start, end
	}
	span := cue.End - cue.Start
	start := cue.Start
	end := cue.End
	if span > 0 {
		start = cue.Start + span*float64(r0)/float64(runeLen)
		end = cue.Start + span*float64(r1)/float64(runeLen)
	}
	if end <= start {
		mid := cue.Start
		if span > 0 {
			mid = start
		}
		start = mid - zeroCueWindow/2
		end = mid + zeroCueWindow/2
		if span > 0 {
			if start < cue.Start {
				start = cue.Start
			}
			if end > cue.End {
				end = cue.End
			}
		}
	}
	return start, end
}

func finishSpans(spans []Span, pad float64, cap int) []Span {
	if len(spans) == 0 {
		return nil
	}
	out := make([]Span, 0, len(spans))
	for _, s := range spans {
		s.Start -= pad
		s.End += pad
		if s.End-s.Start < minAudible {
			extra := minAudible - (s.End - s.Start)
			s.Start -= extra / 2
			s.End += extra / 2
		}
		if s.Start < 0 {
			s.End -= s.Start
			s.Start = 0
		}
		if s.End <= s.Start {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start == out[j].Start {
			return out[i].End < out[j].End
		}
		return out[i].Start < out[j].Start
	})
	out = mergeClose(out, mergeGap)
	return fitCount(out, cap)
}

func mergeClose(spans []Span, gap float64) []Span {
	if len(spans) == 0 {
		return nil
	}
	out := []Span{spans[0]}
	for _, s := range spans[1:] {
		prev := &out[len(out)-1]
		if s.Start-prev.End < gap {
			if s.End > prev.End {
				prev.End = s.End
			}
			prev.Word = joinWord(prev.Word, s.Word)
			continue
		}
		out = append(out, s)
	}
	return out
}

func fitCount(spans []Span, cap int) []Span {
	if cap <= 0 || len(spans) <= cap {
		return spans
	}
	for len(spans) > cap && len(spans) > 1 {
		best := 0
		bestGap := math.Inf(1)
		for i := 0; i < len(spans)-1; i++ {
			g := spans[i+1].Start - spans[i].End
			if g < bestGap {
				bestGap = g
				best = i
			}
		}
		a := spans[best]
		b := spans[best+1]
		if b.End > a.End {
			a.End = b.End
		}
		a.Word = joinWord(a.Word, b.Word)
		next := make([]Span, 0, len(spans)-1)
		next = append(next, spans[:best]...)
		next = append(next, a)
		next = append(next, spans[best+2:]...)
		spans = next
	}
	return spans
}

func joinWord(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" || a == b || strings.Contains(a, b) {
		return a
	}
	s := a + ", " + b
	if len(s) > 48 {
		return a
	}
	return s
}

func maskToken(raw, style string) string {
	if style == "bleep" {
		return "[bleep]"
	}
	n := utf8.RuneCountInString(raw)
	if n < 1 {
		n = 1
	}
	return strings.Repeat("*", n)
}

func parseList(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	}) {
		for _, f := range foldForms(part) {
			if utf8.RuneCountInString(f) < minExtraLen {
				continue
			}
			out[f] = struct{}{}
			break
		}
	}
	return out
}

func foldForms(raw string) []string {
	base := fold(raw)
	if base == "" {
		return nil
	}
	seen := map[string]struct{}{}
	var out []string
	add := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	add(base)
	// Keep the written word, and also the exaggerated spellings:
	// vowel runs of 3+ ("fuuuuck") and consonant runs of 3+ ("assss", "fuccck").
	// A second vowel pass folds double vowels ("fuuck") without replacing the
	// original, so "gook" and "bloody" still match as written.
	add(squeeze(base, 2, 3))
	add(squeeze(base, 1, 3))
	add(squeeze(base, 2, 2))
	add(collapseConsonantPairs(base))
	return out
}

func fold(raw string) string {
	// Leetspeak substitutions are useful inside written words, but applying
	// them to a numeric token turns values such as "455" into "ass".
	hasLetter := false
	for _, r := range raw {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			hasLetter = true
			break
		}
	}
	if !hasLetter {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToLower(separateExclamations(raw)) {
		switch r {
		case '*', '#', '_', '-':
			continue
		case '\u2019', '\u2018':
			b.WriteByte('\'')
		case '$', '5':
			b.WriteByte('s')
		case '0':
			b.WriteByte('o')
		case '1', '!':
			b.WriteByte('i')
		case '3':
			b.WriteByte('e')
		case '4', '@':
			b.WriteByte('a')
		case '7':
			b.WriteByte('t')
		case '\'':
			b.WriteByte('\'')
		default:
			if r >= 'a' && r <= 'z' {
				b.WriteRune(r)
			}
		}
	}
	s := strings.Trim(b.String(), "'")
	s = strings.TrimSuffix(s, "'s")
	// Keep masked spellings and their spoken equivalents on the same key.
	// Never infer a slur from the remaining letters alone (e.g. "ner").
	if strings.ContainsAny(raw, "*#_") {
		if target := canonicalBlockedAlias[s]; target != "" {
			return target
		}
		switch strings.ToLower(strings.Trim(raw, ".,!?:;’‘'\"")) {
		case "n***er", "n**ger", "n*gger":
			return "nigger"
		case "fa**ot", "f*ggot":
			return "faggot"
		case "f***ing":
			return "fucking"
		case "f***ed":
			return "fucked"
		}
	}
	return s
}

// squeeze collapses vowel runs at least vowelMin long down to one letter, and
// consonant runs of 3 or more down to consTo.
func squeeze(s string, consTo, vowelMin int) string {
	var b strings.Builder
	runes := []rune(s)
	for i := 0; i < len(runes); {
		j := i + 1
		for j < len(runes) && runes[j] == runes[i] {
			j++
		}
		n := j - i
		keep := n
		if isVowel(runes[i]) && n >= vowelMin {
			keep = 1
		} else if !isVowel(runes[i]) && n >= 3 {
			keep = consTo
		}
		for k := 0; k < keep; k++ {
			b.WriteRune(runes[i])
		}
		i = j
	}
	return b.String()
}

func collapseConsonantPairs(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i := 0; i < len(runes); {
		j := i + 1
		for j < len(runes) && runes[j] == runes[i] {
			j++
		}
		keep := j - i
		if !isVowel(runes[i]) && keep >= 2 {
			keep = 1
		}
		for k := 0; k < keep; k++ {
			b.WriteRune(runes[i])
		}
		i = j
	}
	return b.String()
}

func isVowel(r rune) bool {
	return r == 'a' || r == 'e' || r == 'i' || r == 'o' || r == 'u'
}

var suffixes = []struct{ cut, add string }{
	{"ies", "y"},
	{"ing", ""},
	{"ers", ""},
	{"er", ""},
	{"ed", ""},
	{"es", ""},
	{"s", ""},
	{"in", ""},
}

func stemForms(s string) []string {
	var out []string
	for _, suf := range suffixes {
		if !strings.HasSuffix(s, suf.cut) || len(s) <= len(suf.cut) {
			continue
		}
		stem := strings.TrimSuffix(s, suf.cut) + suf.add
		// "in" is only for spellings like "fuckin". A 3-letter stem would turn
		// "cumin" into "cum".
		minLen := minStemLen
		if suf.cut == "in" {
			minLen = 4
		}
		if builtinKind[stem] == "slur" && suf.cut != "s" && suf.cut != "ies" {
			continue
		}
		if len(stem) >= minLen {
			out = append(out, stem)
		}
	}
	return out
}

// Exclamation marks can spell an i inside a word (sh!t). At a word boundary
// they are punctuation. Use an equal-width delimiter so byte and rune offsets
// still point into the original caption when masking subtitles.
func separateExclamations(text string) string {
	if !strings.Contains(text, "!") {
		return text
	}
	runes := []rune(text)
	alphanumeric := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for i := 0; i < len(runes); {
		if runes[i] != '!' {
			i++
			continue
		}
		first := i
		for i < len(runes) && runes[i] == '!' {
			i++
		}
		if first > 0 && i < len(runes) && alphanumeric(runes[first-1]) && alphanumeric(runes[i]) {
			continue
		}
		for j := first; j < i; j++ {
			runes[j] = '.'
		}
	}
	return string(runes)
}

func scanGroups(text string) []group {
	runes := []rune(separateExclamations(text))
	var groups []group
	bytePos := 0
	i := 0
	for i < len(runes) {
		if !isTokenRune(runes[i]) {
			bytePos += utf8.RuneLen(runes[i])
			i++
			continue
		}
		g := group{r0: i, b0: bytePos}
		var parts []piece
		for i < len(runes) && isTokenRune(runes[i]) {
			if runes[i] == '-' {
				bytePos += utf8.RuneLen(runes[i])
				i++
				continue
			}
			p := piece{r0: i, b0: bytePos}
			var raw strings.Builder
			for i < len(runes) && isTokenRune(runes[i]) && runes[i] != '-' {
				raw.WriteRune(runes[i])
				bytePos += utf8.RuneLen(runes[i])
				i++
			}
			p.raw = raw.String()
			p.r1 = i
			p.b1 = bytePos
			parts = append(parts, p)
		}
		g.r1 = i
		g.b1 = bytePos
		g.parts = parts
		g.raw = string(runes[g.r0:g.r1])
		if g.raw != "" && len(parts) > 0 {
			groups = append(groups, g)
		}
	}
	return groups
}

func isTokenRune(r rune) bool {
	switch r {
	case '\'', '\u2019', '\u2018', '$', '#', '*', '_', '@', '-', '!':
		return true
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

type simpleError string

func (e simpleError) Error() string { return string(e) }

func errf(s string) error { return simpleError(s) }
