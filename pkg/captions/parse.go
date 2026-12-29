// Package captions parses, cleans, and re-emits WebVTT subtitle files.
//
// YouTube auto-captions arrive with karaoke timing tags, cue settings, HTML
// entities, and a rolling two-line window that repeats every phrase. This
// package strips that markup and collapses duplicates so transcripts can be
// indexed and shown as readable cues.
package captions

import (
	"bufio"
	"encoding/json"
	"html"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Cue is one cleaned subtitle cue with times in seconds.
type Cue struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
	Words []Word  `json:"words,omitempty"`
}

// Word is a timed Whisper token or word. Probability is omitted when the
// source format does not provide one.
// Text is stored as both "text" and "w" so readers of either key keep the
// token. A blank token is not a stored word.
type Word struct {
	Text           string  `json:"w"`
	Start          float64 `json:"start"`
	End            float64 `json:"end"`
	Probability    float64 `json:"p,omitempty"`
	SourceMeasured bool    `json:"source_measured,omitempty"`
	// DTWCorrected keeps slice publication from moving a repaired boundary
	// onto the preceding word. Only the final source times need to be stored.
	DTWCorrected bool `json:"-"`
}

func (w Word) MarshalJSON() ([]byte, error) {
	text := strings.TrimSpace(w.Text)
	wire := struct {
		Text           string  `json:"text,omitempty"`
		W              string  `json:"w,omitempty"`
		Start          float64 `json:"start"`
		End            float64 `json:"end"`
		Probability    float64 `json:"p,omitempty"`
		SourceMeasured bool    `json:"source_measured,omitempty"`
	}{Text: text, W: text, Start: w.Start, End: w.End, Probability: w.Probability, SourceMeasured: w.SourceMeasured}
	return json.Marshal(wire)
}

// UnmarshalJSON reads a token stored as text, w, or word.
func (w *Word) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Text           string  `json:"text"`
		W              string  `json:"w"`
		Word           string  `json:"word"`
		Start          float64 `json:"start"`
		End            float64 `json:"end"`
		Probability    float64 `json:"p"`
		Confidence     float64 `json:"probability"`
		SourceMeasured bool    `json:"source_measured"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	text := strings.TrimSpace(wire.Text)
	if text == "" {
		text = strings.TrimSpace(wire.W)
	}
	if text == "" {
		text = strings.TrimSpace(wire.Word)
	}
	prob := wire.Probability
	if prob == 0 {
		prob = wire.Confidence
	}
	*w = Word{Text: text, Start: wire.Start, End: wire.End, Probability: prob, SourceMeasured: wire.SourceMeasured}
	return nil
}

// Document is a parsed, cleaned WebVTT.
type Document struct {
	Cues    []Cue
	Rolling bool // a timed line followed by a short YouTube display echo
	Dirty   bool // original had karaoke tags, cue settings, or entities worth rewriting
}

type rawCue struct {
	start, end float64
	lines      []string
	karaoke    bool
	settings   bool
}

var (
	karaokeRe    = regexp.MustCompile(`<\d{1,2}:\d{2}(?::\d{2})?(?:\.\d+)?>|<c[.\s>]|</c>`)
	tagRe        = regexp.MustCompile(`<[^>]*>`)
	cueSettingRe = regexp.MustCompile(`\b(align|position|line|size|vertical|region):`)
	headerKeyRe  = regexp.MustCompile(`^(Kind|Language|Style):`)
)

// Parse reads a WebVTT (or VTT-like) stream and returns cleaned cues.
func Parse(r io.Reader) (*Document, error) {
	cues, dirty, err := scanRaw(r)
	if err != nil {
		return nil, err
	}
	cleaned, rolling := collapse(cues, &dirty)
	return &Document{Cues: cleaned, Dirty: dirty, Rolling: rolling}, nil
}

func scanRaw(r io.Reader) ([]rawCue, bool, error) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 16*1024*1024)

	var (
		cues      []rawCue
		inHeader  = true
		sawWEBVTT bool
		dirty     bool
		pendingID string
	)

	flushCue := func(start, end float64, settings bool, textLines []string) {
		if start < 0 || end < 0 {
			return
		}
		joined := strings.Join(textLines, "\n")
		karaoke := karaokeRe.MatchString(joined)
		if karaoke || settings {
			dirty = true
		}
		cues = append(cues, rawCue{start: start, end: end, lines: textLines, karaoke: karaoke, settings: settings})
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		trim := strings.TrimSpace(line)

		if inHeader {
			if !sawWEBVTT {
				if strings.HasPrefix(trim, "WEBVTT") {
					sawWEBVTT = true
					continue
				}
				// Tolerate files that skip the header.
				if strings.Contains(trim, "-->") {
					inHeader = false
				} else {
					if trim == "" {
						inHeader = false
					}
					continue
				}
			} else {
				if trim == "" {
					inHeader = false
					continue
				}
				if strings.EqualFold(trim, "NOTE") || strings.HasPrefix(strings.ToUpper(trim), "NOTE ") ||
					strings.EqualFold(trim, "STYLE") || headerKeyRe.MatchString(trim) {
					continue
				}
				if strings.Contains(trim, "-->") {
					inHeader = false
				} else {
					continue
				}
			}
		}

		if trim == "" {
			pendingID = ""
			continue
		}
		if strings.EqualFold(trim, "NOTE") || strings.HasPrefix(strings.ToUpper(trim), "NOTE ") ||
			strings.EqualFold(trim, "STYLE") {
			// Skip until blank; handled by empty-line continue on subsequent rows.
			for scanner.Scan() {
				if strings.TrimSpace(scanner.Text()) == "" {
					break
				}
			}
			pendingID = ""
			continue
		}
		if !strings.Contains(trim, "-->") {
			pendingID = trim
			_ = pendingID
			continue
		}

		start, end, settings := parseTimestampLine(trim)
		if settings {
			dirty = true
		}
		var textLines []string
		for scanner.Scan() {
			t := strings.TrimRight(scanner.Text(), "\r")
			// YouTube uses a single space for the empty upper line of
			// a rolling cue. A truly empty line terminates the cue.
			if t == "" || (len(textLines) > 0 && strings.TrimSpace(t) == "") {
				break
			}
			textLines = append(textLines, t)
		}
		flushCue(start, end, settings, textLines)
		pendingID = ""
	}
	return cues, dirty, scanner.Err()
}

// ParseString is Parse over a string.
func ParseString(s string) (*Document, error) {
	return Parse(strings.NewReader(s))
}

// PlainText concatenates cue text into a single searchable blob.
func PlainText(cues []Cue) string {
	parts := make([]string, 0, len(cues))
	for _, c := range cues {
		t := strings.TrimSpace(c.Text)
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

func parseTimestampLine(line string) (start, end float64, settings bool) {
	parts := strings.SplitN(line, "-->", 2)
	if len(parts) != 2 {
		return -1, -1, false
	}
	startFields := strings.Fields(strings.TrimSpace(parts[0]))
	if len(startFields) == 0 {
		return -1, -1, false
	}
	start = parseVTTTime(startFields[0])
	rest := strings.TrimSpace(parts[1])
	endFields := strings.Fields(rest)
	if len(endFields) == 0 {
		return start, -1, false
	}
	end = parseVTTTime(endFields[0])
	if len(endFields) > 1 || cueSettingRe.MatchString(rest) {
		settings = true
	}
	return start, end, settings
}

func parseVTTTime(t string) float64 {
	t = strings.TrimSpace(t)
	// HH:MM:SS.mmm or MM:SS.mmm
	parts := strings.Split(t, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return -1
	}
	var hh, mm float64
	var ssPart string
	if len(parts) == 3 {
		h, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			return -1
		}
		hh = h
		m, err := strconv.ParseFloat(parts[1], 64)
		if err != nil {
			return -1
		}
		mm = m
		ssPart = parts[2]
	} else {
		m, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			return -1
		}
		mm = m
		ssPart = parts[1]
	}
	ss, err := strconv.ParseFloat(ssPart, 64)
	if err != nil {
		return -1
	}
	return hh*3600 + mm*60 + ss
}

func stripCueText(s string) string {
	s = tagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	// Collapse internal whitespace but keep it one line for index/display.
	fields := strings.Fields(s)
	return strings.TrimSpace(strings.Join(fields, " "))
}

var inlineTime = regexp.MustCompile(`<(\d{1,2}:\d{2}(?::\d{2})?\.\d{3})>`)

// Inline timestamps delimit displayed fragments. Keep single words only.
// A multi-word fragment has no evidence for its internal boundaries.
func inlineWords(line string, start, end float64) []Word {
	matches := inlineTime.FindAllStringSubmatchIndex(line, -1)
	if len(matches) == 0 {
		return nil
	}
	var words []Word
	at, pos := start, 0
	for i := 0; i <= len(matches); i++ {
		until, stop, next := end, len(line), len(line)
		if i < len(matches) {
			m := matches[i]
			until, stop, next = parseVTTTime(line[m[2]:m[3]]), m[0], m[1]
		}
		if until < at || until > end {
			return nil
		}
		word := strings.TrimSpace(strings.TrimPrefix(stripCueText(line[pos:stop]), ">>"))
		if word != "" {
			if until <= at {
				return nil
			}
			if len(strings.Fields(word)) == 1 {
				words = append(words, Word{Text: word, Start: at, End: until})
			}
		}
		at, pos = until, next
	}
	return words
}

func rollingEcho(r, echo rawCue) (string, bool) {
	if !r.karaoke || echo.karaoke || echo.start != r.end || echo.end <= echo.start || echo.end-echo.start >= 0.05 {
		return "", false
	}
	last := r.lines[len(r.lines)-1]
	text := stripCueText(last)
	return last, text != "" && text == stripCueText(strings.Join(echo.lines, " "))
}

func collapse(raw []rawCue, dirty *bool) ([]Cue, bool) {
	out := make([]Cue, 0, len(raw))
	rolling := false
	for i := 0; i < len(raw); i++ {
		r := raw[i]
		line := strings.Join(r.lines, " ")
		// YouTube repeats the previous subtitle above the new line, then
		// commits the new line in a tiny plain cue. Use the spoken interval,
		// not the commit time. Require the text and boundary to agree.
		if i+1 < len(raw) {
			if last, ok := rollingEcho(r, raw[i+1]); ok {
				upper := stripCueText(strings.Join(r.lines[:len(r.lines)-1], " "))
				if upper == "" || (len(out) > 0 && upper == out[len(out)-1].Text) {
					line = last
				}
				rolling = true
				i++
			}
		}
		text := stripCueText(line)
		if text == "" {
			continue
		}
		if strings.Contains(line, "&") && text != line {
			*dirty = true
		}
		c := Cue{Start: r.start, End: r.end, Text: text}
		if r.karaoke {
			c.Words = inlineWords(line, r.start, r.end)
		}
		out = append(out, c)
	}
	return dedupConsecutive(out), rolling
}

func dedupConsecutive(cues []Cue) []Cue {
	if len(cues) == 0 {
		return cues
	}
	out := make([]Cue, 0, len(cues))
	var last string
	for _, c := range cues {
		if len(out) > 0 && c.Text == last && len(c.Words) == 0 && len(out[len(out)-1].Words) == 0 {
			if n := len(out); n > 0 && c.End > out[n-1].End {
				out[n-1].End = c.End
			}
			continue
		}
		out = append(out, c)
		last = c.Text
	}
	return out
}
