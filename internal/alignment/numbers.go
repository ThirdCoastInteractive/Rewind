package alignment

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The wav2vec aligner leaves digit tokens untimed. A cue such as
// "500 million" comes back partial_unalignable and fails the export.
// Spell the number for the service, then map those times onto the
// original tokens ("500", or "10" and "000" for "10,000").

type alignmentSpell struct {
	originals []string
	spoken    int
	identity  bool
}

type spellWord struct {
	Text  string
	Start *float64
	End   *float64
	Score *float64
}

var (
	numberPattern  = regexp.MustCompile(`\d{1,3}(?:,\d{3})+|\d+`)
	ordinalPattern = regexp.MustCompile(`(?i)^(\d+)(?:st|nd|rd|th)$`)
	decadePattern  = regexp.MustCompile(`(?i)^(\d0)'?s$`)
)

// alignmentSplitTokens keeps a comma-grouped number together so a long cue
// is not split into "10" and "000", which would be spoken as ten and zero.
func alignmentSplitTokens(text string) []string {
	_, items := spellAlignment(text)
	tokens := make([]string, 0, len(items))
	for _, item := range items {
		if len(item.originals) > 1 {
			tokens = append(tokens, strings.Join(item.originals, ","))
			continue
		}
		tokens = append(tokens, item.originals...)
	}
	return tokens
}

func spellAlignment(text string) (string, []alignmentSpell) {
	text = normalizeApostrophes(text)
	spans := numberSpans(text)
	locs := tokenPattern.FindAllStringIndex(text, -1)
	var spoken []string
	var items []alignmentSpell
	for i := 0; i < len(locs); {
		n := spanIndex(locs[i], spans)
		if n < 0 {
			word := text[locs[i][0]:locs[i][1]]
			if words := spellSpecialNumberToken(word); len(words) > 0 {
				spoken = append(spoken, words...)
				items = append(items, alignmentSpell{originals: []string{word}, spoken: len(words)})
				i++
				continue
			}
			spoken = append(spoken, word)
			items = append(items, alignmentSpell{originals: []string{word}, spoken: 1, identity: true})
			i++
			continue
		}
		var originals []string
		for i < len(locs) && spanIndex(locs[i], spans) == n {
			originals = append(originals, text[locs[i][0]:locs[i][1]])
			i++
		}
		raw := text[spans[n][0]:spans[n][1]]
		value, err := strconv.ParseInt(strings.ReplaceAll(raw, ",", ""), 10, 64)
		words := spellCardinal(value)
		if err != nil || len(words) == 0 || len(originals) == 0 {
			spoken = append(spoken, originals...)
			for _, word := range originals {
				items = append(items, alignmentSpell{originals: []string{word}, spoken: 1, identity: true})
			}
			continue
		}
		spoken = append(spoken, words...)
		items = append(items, alignmentSpell{originals: originals, spoken: len(words)})
	}
	return strings.Join(spoken, " "), items
}

func numberSpans(text string) [][2]int {
	var spans [][2]int
	for _, loc := range numberPattern.FindAllStringIndex(text, -1) {
		if !tokenBoundary(text, loc[0], loc[1]) {
			continue
		}
		spans = append(spans, [2]int{loc[0], loc[1]})
	}
	return spans
}

func spanIndex(loc []int, spans [][2]int) int {
	for i, span := range spans {
		if loc[0] >= span[0] && loc[1] <= span[1] {
			return i
		}
	}
	return -1
}

func tokenBoundary(text string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		if isAlignRune(r) {
			return false
		}
	}
	if end < len(text) {
		r, _ := utf8.DecodeRuneInString(text[end:])
		if isAlignRune(r) {
			return false
		}
	}
	return true
}

func isAlignRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '\''
}

func collapseSpelled(words []spellWord, items []alignmentSpell) ([]spellWord, error) {
	need := 0
	for _, item := range items {
		need += item.spoken
	}
	if len(words) != need {
		return nil, fmt.Errorf("alignment: expected %d timed tokens, got %d", need, len(words))
	}
	out := make([]spellWord, 0, len(words))
	at := 0
	for _, item := range items {
		chunk := words[at : at+item.spoken]
		at += item.spoken
		if item.identity {
			out = append(out, chunk...)
			continue
		}
		out = append(out, distributeNumber(item.originals, chunk)...)
	}
	return out, nil
}

func distributeNumber(originals []string, chunk []spellWord) []spellWord {
	if len(chunk) == 0 || len(originals) == 0 {
		return nil
	}
	if len(originals) == 1 {
		w := chunk[0]
		w.Text = originals[0]
		if chunk[0].Start != nil && chunk[len(chunk)-1].End != nil {
			w.End = floatPtr(*chunk[len(chunk)-1].End)
		}
		return []spellWord{w}
	}
	if len(chunk) >= len(originals) && chunk[0].Start != nil && chunk[len(chunk)-1].End != nil {
		counts := spreadCounts(len(chunk), len(originals))
		out := make([]spellWord, len(originals))
		pos := 0
		for i, orig := range originals {
			part := chunk[pos : pos+counts[i]]
			pos += counts[i]
			w := part[0]
			w.Text = orig
			if part[0].Start != nil && part[len(part)-1].End != nil {
				w.End = floatPtr(*part[len(part)-1].End)
			}
			out[i] = w
		}
		return out
	}
	if chunk[0].Start == nil || chunk[len(chunk)-1].End == nil {
		out := make([]spellWord, len(originals))
		for i, orig := range originals {
			w := chunk[0]
			w.Text = orig
			out[i] = w
		}
		return out
	}
	start, end := *chunk[0].Start, *chunk[len(chunk)-1].End
	span := end - start
	if span <= 0 {
		span = 0.001 * float64(len(originals))
		end = start + span
	}
	out := make([]spellWord, len(originals))
	for i, orig := range originals {
		a := start + (end-start)*float64(i)/float64(len(originals))
		b := start + (end-start)*float64(i+1)/float64(len(originals))
		if b <= a {
			b = a + 0.001
		}
		out[i] = spellWord{Text: orig, Start: floatPtr(a), End: floatPtr(b), Score: chunk[0].Score}
	}
	return out
}

func spreadCounts(n, bins int) []int {
	counts := make([]int, bins)
	base, extra := n/bins, n%bins
	for i := range counts {
		counts[i] = base
		if i < extra {
			counts[i]++
		}
	}
	return counts
}

func floatPtr(v float64) *float64 { return &v }

func spellCardinal(n int64) []string {
	if n < 0 {
		n = -n
	}
	if n == 0 {
		return []string{"zero"}
	}
	var parts []string
	for _, scale := range []struct {
		value int64
		name  string
	}{
		{1_000_000_000_000, "trillion"},
		{1_000_000_000, "billion"},
		{1_000_000, "million"},
		{1_000, "thousand"},
	} {
		if n < scale.value {
			continue
		}
		parts = append(parts, spellHundreds(n/scale.value)...)
		parts = append(parts, scale.name)
		n %= scale.value
	}
	if n > 0 {
		parts = append(parts, spellHundreds(n)...)
	}
	return parts
}

func spellHundreds(n int64) []string {
	var parts []string
	if n >= 100 {
		parts = append(parts, smallCardinal[n/100], "hundred")
		n %= 100
	}
	if n >= 20 {
		parts = append(parts, tensCardinal[n/10])
		if n%10 > 0 {
			parts = append(parts, smallCardinal[n%10])
		}
		return parts
	}
	if n > 0 {
		parts = append(parts, smallCardinal[n])
	}
	return parts
}

var smallCardinal = []string{
	"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine",
	"ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen",
}

var tensCardinal = []string{"", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety"}

var smallOrdinal = []string{
	"zeroth", "first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth",
	"tenth", "eleventh", "twelfth", "thirteenth", "fourteenth", "fifteenth", "sixteenth", "seventeenth", "eighteenth", "nineteenth",
}

var tensOrdinal = []string{"", "", "twentieth", "thirtieth", "fortieth", "fiftieth", "sixtieth", "seventieth", "eightieth", "ninetieth"}

var tensPlural = []string{"", "", "twenties", "thirties", "forties", "fifties", "sixties", "seventies", "eighties", "nineties"}

func spellSpecialNumberToken(word string) []string {
	if m := ordinalPattern.FindStringSubmatch(word); len(m) == 2 {
		value, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil && value >= 0 && value <= 1_000_000 {
			return spellOrdinal(value)
		}
	}
	if m := decadePattern.FindStringSubmatch(word); len(m) == 2 {
		value, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil && value >= 20 && value <= 90 && value%10 == 0 {
			return []string{tensPlural[value/10]}
		}
	}
	return nil
}

func spellOrdinal(n int64) []string {
	if n < 20 {
		return []string{smallOrdinal[n]}
	}
	if n < 100 {
		if n%10 == 0 {
			return []string{tensOrdinal[n/10]}
		}
		return []string{tensCardinal[n/10], smallOrdinal[n%10]}
	}
	parts := spellCardinal(n)
	if len(parts) == 0 {
		return nil
	}
	last := parts[len(parts)-1]
	switch last {
	case "hundred":
		parts[len(parts)-1] = "hundredth"
	case "thousand":
		parts[len(parts)-1] = "thousandth"
	case "million":
		parts[len(parts)-1] = "millionth"
	default:
		for i, name := range smallCardinal {
			if name == last {
				parts[len(parts)-1] = smallOrdinal[i]
				return parts
			}
		}
		for i, name := range tensCardinal {
			if name != "" && name == last {
				parts[len(parts)-1] = tensOrdinal[i]
				return parts
			}
		}
	}
	return parts
}
