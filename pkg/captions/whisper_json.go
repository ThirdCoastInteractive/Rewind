package captions

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// ParseWhisperJSON converts whisper.cpp full JSON or verbose_json into timed
// cues. It accepts both explicit word arrays and timestamped token arrays.
func ParseWhisperJSON(raw []byte) ([]Cue, error) {
	var shape map[string]json.RawMessage
	if err := json.Unmarshal(raw, &shape); err != nil {
		return nil, fmt.Errorf("parse whisper JSON: %w", err)
	}
	if msg, ok := whisperExplicitError(shape["error"]); ok {
		return nil, fmt.Errorf("parse whisper JSON: %s", msg)
	}
	if _, segments := shape["segments"]; !segments {
		if _, transcription := shape["transcription"]; !transcription {
			if _, text := shape["text"]; !text {
				// A bare object is a silent slice, not a malformed payload.
				if len(shape) == 0 {
					return []Cue{}, nil
				}
				return nil, fmt.Errorf("parse whisper JSON: missing transcript fields")
			}
		}
	}
	type segment struct {
		Start   float64           `json:"start"`
		End     float64           `json:"end"`
		Text    string            `json:"text"`
		Words   []json.RawMessage `json:"words"`
		Tokens  []json.RawMessage `json:"tokens"`
		Offsets struct {
			From float64 `json:"from"`
			To   float64 `json:"to"`
		} `json:"offsets"`
	}
	var doc struct {
		Text          string            `json:"text"`
		Words         []json.RawMessage `json:"words"`
		Segments      []segment         `json:"segments"`
		Transcription []segment         `json:"transcription"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse whisper JSON: %w", err)
	}
	segments := append(doc.Segments, doc.Transcription...)
	out := make([]Cue, 0, len(segments))
	hasUntimedText := false
	// Some verbose_json responses provide one ordered word list alongside
	// the segments. Assign each measured word once, even at a shared edge.
	remaining := normalizeWhisperWords(parseWhisperWords(doc.Words, false, 0, 0))
	for _, segment := range segments {
		start, end := segment.Start, segment.End
		if end <= start && segment.Offsets.To > segment.Offsets.From {
			start, end = segment.Offsets.From/1000, segment.Offsets.To/1000
		}
		text := strings.TrimSpace(segment.Text)
		words := normalizeWhisperWords(parseWhisperWords(segment.Words, isWhisperCPPTokenWords(segment.Tokens, segment.Words, text), start, end))
		if len(words) == 0 {
			words = normalizeWhisperWords(parseWhisperWords(segment.Tokens, true, start, end))
		}
		if end > start {
			useDocumentWords := len(words) == 0
			for len(remaining) > 0 {
				word := remaining[0]
				mid := (word.Start + word.End) / 2
				if mid >= end {
					break
				}
				if useDocumentWords && mid >= start {
					words = append(words, word)
				}
				remaining = remaining[1:]
			}
		}
		// A failed timestamp must not erase speech. The repair worker needs
		// the original text to discover the gap and align it against audio.
		if text == "" {
			text = LineText(words)
		}
		if text != "" && end <= start {
			hasUntimedText = true
		}
		if text != "" && end > start {
			out = append(out, Cue{Start: start, End: end, Text: text, Words: words})
		}
	}
	// Ignore isolated untimed Whisper artifacts when the response otherwise
	// contains valid cues. There is no defensible timestamp to attach to them.
	// If all reported text is untimed, fail rather than silently lose the transcript.
	if (hasUntimedText && len(out) == 0) || (len(out) == 0 && strings.TrimSpace(doc.Text) != "") {
		return nil, fmt.Errorf("whisper JSON contains text without timed segments")
	}
	return out, nil
}

// isWhisperCPPTokenWords identifies whisper.cpp's verbose JSON shape, where
// `words` contains subword tokens and `tokens` contains the matching token IDs.
// Conventional verbose_json word arrays have independent word boundaries and
// must not be joined merely because an entry lacks leading whitespace.
func isWhisperCPPTokenWords(tokens, words []json.RawMessage, text string) bool {
	var pieces strings.Builder
	for _, word := range words {
		var fields struct {
			DTW  json.RawMessage `json:"t_dtw"`
			Word string          `json:"word"`
		}
		if json.Unmarshal(word, &fields) != nil {
			continue
		}
		if len(fields.DTW) > 0 {
			return true
		}
		pieces.WriteString(fields.Word)
	}
	// Conventional word lists can also include numeric token IDs. Joining
	// their independent words would collapse "hello world" into "helloworld".
	if len(tokens) == 0 || text == "" || strings.TrimSpace(pieces.String()) != text {
		return false
	}
	for _, token := range tokens {
		var id int
		if json.Unmarshal(token, &id) != nil {
			return false
		}
	}
	return true
}

func whisperExplicitError(raw json.RawMessage) (string, bool) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		text = strings.TrimSpace(text)
		if text == "" {
			return "", false
		}
		return clipRunes(text, 512), true
	}
	var obj struct {
		Message json.RawMessage `json:"message"`
		Error   json.RawMessage `json:"error"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		for _, nested := range []json.RawMessage{obj.Message, obj.Error, obj.Detail} {
			var nestedText string
			if json.Unmarshal(nested, &nestedText) != nil {
				continue
			}
			nestedText = strings.TrimSpace(nestedText)
			if nestedText != "" {
				return clipRunes(nestedText, 512), true
			}
		}
	}
	return clipRunes(string(raw), 512), true
}

func clipRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if n <= 0 || len(rs) <= n {
		return s
	}
	return string(rs[:n])
}

// Each spoken subtoken can have a DTW point in centiseconds on the input audio clock.
// Punctuation sometimes lands in the silence after a word. Only speech supplies anchors.
type dtwPoints struct {
	first, last int64
}

// LongWordSeconds is the point at which a Whisper word interval can include
// a substantial pause. It triggers a boundary check, never a duration cap.
const LongWordSeconds = 1

func parseWhisperWords(items []json.RawMessage, joinTokens bool, cueStart, cueEnd float64) []Word {
	var out []Word
	var points []dtwPoints
	for _, item := range items {
		var value struct {
			Text        string          `json:"word"`
			Token       string          `json:"text"`
			Start       json.RawMessage `json:"start"`
			End         json.RawMessage `json:"end"`
			P           float64         `json:"p"`
			Probability float64         `json:"probability"`
			T0          float64         `json:"t0"`
			T1          float64         `json:"t1"`
			DTW         json.RawMessage `json:"t_dtw"`
			Timestamps  struct {
				From json.RawMessage `json:"from"`
				To   json.RawMessage `json:"to"`
			} `json:"timestamps"`
			Offsets struct {
				From float64 `json:"from"`
				To   float64 `json:"to"`
			} `json:"offsets"`
		}
		if json.Unmarshal(item, &value) != nil {
			continue
		}
		text := value.Text
		if text == "" {
			text = value.Token
		}
		start, okStart := whisperSeconds(value.Start)
		end, okEnd := whisperSeconds(value.End)
		if !okStart || !okEnd {
			start, okStart = whisperSeconds(value.Timestamps.From)
			end, okEnd = whisperSeconds(value.Timestamps.To)
		}
		if (!okStart || !okEnd) && (value.T1 > value.T0) {
			start, end, okStart, okEnd = value.T0/100, value.T1/100, true, true
		}
		if (!okStart || !okEnd) && value.Offsets.To > value.Offsets.From {
			start, end, okStart, okEnd = value.Offsets.From/1000, value.Offsets.To/1000, true, true
		}
		var point int64 = -1
		if joinTokens && containsWordRune(text) && len(value.DTW) > 0 && string(value.DTW) != "null" {
			if err := json.Unmarshal(value.DTW, &point); err != nil {
				point = -1
			}
		}
		// whisper.cpp can emit an inverted or missing interval alongside a
		// valid DTW point. Keep it until the neighboring words are available.
		if point >= 0 && (!okStart || !okEnd || end < start) {
			start = float64(point) / 100
			end, okStart, okEnd = start, true, true
		}
		if !okStart || !okEnd || end < start || isWhisperSpecialToken(text) ||
			(end == start && !containsWordRune(text)) {
			continue
		}
		p := value.P
		if p == 0 {
			p = value.Probability
		}
		if joinTokens && len(out) > 0 && !startsWithSpace(text) {
			last := &out[len(out)-1]
			last.Text += text
			// A period can occupy the silence after a timed word. Keep its
			// spelling without extending the word or averaging its confidence.
			if !containsWordRune(text) && last.End > last.Start {
				continue
			}
			last.Start = min(last.Start, start)
			last.End = max(last.End, end)
			last.Probability = (last.Probability + p) / 2
		} else {
			out = append(out, Word{Text: text, Start: start, End: end, Probability: p})
			if joinTokens {
				points = append(points, dtwPoints{-1, -1})
			}
		}
		if point >= 0 {
			w := &points[len(points)-1]
			if w.first < 0 {
				w.first = point
			}
			w.last = point
		}
	}
	applyWhisperDTW(out, points, cueStart, cueEnd)
	return out
}

func applyWhisperDTW(words []Word, points []dtwPoints, cueStart, cueEnd float64) {
	left, middle := -1, -1
	for right := range points {
		if !containsWordRune(words[right].Text) {
			continue
		}
		if left >= 0 {
			points[middle].correctInterval(&words[middle], points[left].last, points[right].first, cueStart, cueEnd)
		} else if middle >= 0 {
			points[middle].correctEdge(&words[middle], points[right].first, true, cueStart, cueEnd)
		}
		left, middle = middle, right
	}
	if left >= 0 {
		points[middle].correctEdge(&words[middle], points[left].last, false, cueStart, cueEnd)
	}
}

// At a sentence edge only one neighboring spoken token supplies a midpoint.
// Use its spacing on the open side only for close neighbors, never across a
// pause. An interval already containing the anchors can only grow on that side.
func (p dtwPoints) correctEdge(w *Word, neighbor int64, first bool, cueStart, cueEnd float64) {
	if p.first < 0 || p.last < p.first || neighbor < 0 {
		return
	}
	gap := p.first - neighbor
	if first {
		gap = neighbor - p.last
	}
	if gap <= 0 || gap > 50 {
		return
	}
	lo, hi := float64(p.first)/100, float64(p.last)/100
	if lo < cueStart || hi > cueEnd {
		return
	}
	halfGap := float64(gap) / 200
	start, end := max(cueStart, lo-halfGap), min(cueEnd, hi+halfGap)
	if w.Start < w.End && w.Start <= lo && hi <= w.End {
		if w.End-w.Start > LongWordSeconds {
			// Only the edge facing the neighboring spoken token has a boundary
			// estimate. Preserve the open edge, including a drawn-out vowel.
			if first {
				start, end = w.Start, min(w.End, end)
			} else {
				start, end = max(w.Start, start), w.End
			}
		} else if first {
			// A trailing punctuation token can give a zero-length spoken token
			// an apparent duration entirely to the right of its acoustic point.
			start, end = min(start, w.Start), w.End
		} else {
			start, end = w.Start, max(end, w.End)
		}
	}
	if end > start && (start != w.Start || end != w.End) {
		w.Start, w.End, w.DTWCorrected = start, end, true
	}
}

func (p dtwPoints) correctInterval(w *Word, prev, next int64, cueStart, cueEnd float64) {
	// All four points must be ordered. A neighbor across a pause of more
	// than two seconds provides little evidence about where this word ends.
	if prev < 0 || prev >= p.first || p.first > p.last || p.last >= next || p.first-prev > 200 || next-p.last > 200 {
		return
	}
	if w.Start < w.End && w.Start <= float64(p.first)/100 && float64(p.last)/100 <= w.End {
		if w.End-w.Start <= LongWordSeconds || p.first-prev > 50 || next-p.last > 50 {
			return
		}
	}
	start := (float64(prev) + float64(p.first)) / 200
	end := (float64(p.last) + float64(next)) / 200
	if start >= cueStart && end <= cueEnd {
		w.Start, w.End = start, end
		w.DTWCorrected = true
	}
}

func containsWordRune(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}

func isWhisperSpecialToken(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return true
	}
	return (strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]")) ||
		(strings.HasPrefix(text, "<|") && strings.HasSuffix(text, "|>"))
}

// LineText reconstructs a missing caption line from the available words.
func LineText(words []Word) string {
	var b strings.Builder
	for _, word := range words {
		text := word.Text
		if strings.TrimSpace(text) == "" {
			continue
		}
		if b.Len() == 0 {
			text = strings.TrimLeft(text, " \t\r\n")
		} else if !startsWithSpace(text) {
			b.WriteByte(' ')
		}
		b.WriteString(text)
	}
	return strings.TrimSpace(b.String())
}

func startsWithSpace(text string) bool {
	for _, r := range text {
		return unicode.IsSpace(r)
	}
	return false
}

func normalizeWhisperWords(words []Word) []Word {
	out := make([]Word, 0, len(words))
	for _, word := range words {
		word.Text = strings.TrimSpace(word.Text)
		if word.Text == "" || math.IsNaN(word.Start) || math.IsNaN(word.End) ||
			math.IsInf(word.Start, 0) || math.IsInf(word.End, 0) || !(word.End > word.Start) {
			continue
		}
		// Keep the timestamps the aligner supplied. Clamping to cue bounds or
		// a previous word can turn an overlapping word into a false short span.
		out = append(out, word)
	}
	return out
}

func whisperSeconds(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return 0, false
	}
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64); err == nil {
		return n, true
	}
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	h, e1 := strconv.ParseFloat(parts[0], 64)
	m, e2 := strconv.ParseFloat(parts[1], 64)
	sec, e3 := strconv.ParseFloat(strings.ReplaceAll(parts[2], ",", "."), 64)
	return h*3600 + m*60 + sec, e1 == nil && e2 == nil && e3 == nil
}
