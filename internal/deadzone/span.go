// Package deadzone stores manual time ranges that transcription, context,
// speakers, sound events, visual search, and face detection leave alone.
// The range is chosen per episode. The video file stays.
package deadzone

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/pkg/captions"
)

// Span is one closed-open source interval in seconds.
type Span struct {
	Start float64
	End   float64
}

// ParseClock reads seconds or a clock. "32:15" and "1935" are the same instant.
func ParseClock(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("enter a time")
	}
	parts := strings.Split(raw, ":")
	if len(parts) > 3 {
		return 0, fmt.Errorf("enter a time as seconds or HH:MM:SS")
	}
	var total float64
	for i, part := range parts {
		n, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || (i > 0 && n >= 60) {
			return 0, fmt.Errorf("enter a time as seconds or HH:MM:SS")
		}
		total = total*60 + n
	}
	return total, nil
}

// Validate reports whether start and end are a usable skip inside duration.
// A zero duration means the file length is still unknown.
func Validate(start, end, duration float64) error {
	if math.IsNaN(start) || math.IsNaN(end) || start < 0 || end <= start {
		return fmt.Errorf("the end time has to be after the start")
	}
	if duration > 0 && end > duration+1 {
		return fmt.Errorf("that end time is past the end of the video")
	}
	if duration <= 0 && end > 48*3600 {
		return fmt.Errorf("that end time is too far out")
	}
	return nil
}

// Clock renders seconds as m:ss, or h:mm:ss at an hour or more.
func Clock(seconds float64) string {
	if seconds < 0 || math.IsNaN(seconds) {
		seconds = 0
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

// Merge joins overlapping and touching spans.
func Merge(in []Span) []Span {
	if len(in) == 0 {
		return nil
	}
	spans := append([]Span(nil), in...)
	sort.Slice(spans, func(i, j int) bool { return spans[i].Start < spans[j].Start })
	out := []Span{spans[0]}
	for _, span := range spans[1:] {
		last := &out[len(out)-1]
		if span.Start <= last.End {
			if span.End > last.End {
				last.End = span.End
			}
			continue
		}
		out = append(out, span)
	}
	return out
}

// CoveredSeconds is the union of spans inside [0, limit]. A non-positive limit
// does not clip the end.
func CoveredSeconds(zones []Span, limit float64) float64 {
	total := 0.0
	for _, zone := range Merge(zones) {
		start, end := zone.Start, zone.End
		if start < 0 {
			start = 0
		}
		if limit > 0 && end > limit {
			end = limit
		}
		if end > start {
			total += end - start
		}
	}
	return total
}

// IndexesOutside returns the indexes of times that fall outside every zone.
// An empty zone list keeps every index.
func IndexesOutside(times []float64, zones []Span) []int {
	out := make([]int, 0, len(times))
	for i, t := range times {
		if !PointInside(t, zones) {
			out = append(out, i)
		}
	}
	return out
}

// NextGridOutside returns the first uniform-grid index at or after next whose
// timestamp is outside every zone. The grid is start+index*interval. The
// returned index may equal the grid length when every remaining sample is inside.
func NextGridOutside(start, end, interval float64, next int, zones []Span) int {
	if interval <= 0 || !(end > start) || next < 0 {
		return next
	}
	total := int(math.Ceil((end - start) / interval))
	if len(zones) == 0 || next >= total {
		if next < 0 {
			return 0
		}
		return next
	}
	for next < total {
		t := start + float64(next)*interval
		if t >= end || !PointInside(t, zones) {
			return next
		}
		next++
	}
	return next
}

// PointInside reports whether t falls in a span. The end instant is outside.
func PointInside(t float64, zones []Span) bool {
	for _, zone := range zones {
		if t >= zone.Start && t < zone.End {
			return true
		}
	}
	return false
}

// ClipSpan removes zones from [start, end] and keeps the longest remaining piece.
// ok is false when nothing lasting at least 50 milliseconds remains.
func ClipSpan(start, end float64, zones []Span) (float64, float64, bool) {
	if !(end > start) {
		return 0, 0, false
	}
	pieces := []Span{{Start: start, End: end}}
	for _, zone := range Merge(zones) {
		next := make([]Span, 0, len(pieces)+1)
		for _, piece := range pieces {
			next = append(next, subtract(piece, zone)...)
		}
		pieces = next
	}
	best := Span{}
	for _, piece := range pieces {
		if piece.End-piece.Start > best.End-best.Start {
			best = piece
		}
	}
	if best.End-best.Start < 0.05 {
		return 0, 0, false
	}
	return best.Start, best.End, true
}

func subtract(piece, zone Span) []Span {
	if zone.End <= piece.Start || zone.Start >= piece.End {
		return []Span{piece}
	}
	var out []Span
	if zone.Start > piece.Start {
		out = append(out, Span{Start: piece.Start, End: zone.Start})
	}
	if zone.End < piece.End {
		out = append(out, Span{Start: zone.End, End: piece.End})
	}
	return out
}

// Subtract removes zone from each range. Touching edges stay split.
func Subtract(ranges [][2]float64, zone Span) [][2]float64 {
	var out [][2]float64
	for _, span := range ranges {
		for _, piece := range subtract(Span{Start: span[0], End: span[1]}, zone) {
			if piece.End > piece.Start {
				out = append(out, [2]float64{piece.Start, piece.End})
			}
		}
	}
	return out
}

// MergePairs unions ranges and zones.
func MergePairs(ranges [][2]float64) [][2]float64 {
	spans := make([]Span, 0, len(ranges))
	for _, span := range ranges {
		if span[1] > span[0] {
			spans = append(spans, Span{Start: span[0], End: span[1]})
		}
	}
	merged := Merge(spans)
	out := make([][2]float64, len(merged))
	for i, span := range merged {
		out[i] = [2]float64{span.Start, span.End}
	}
	return out
}

// ParseCoverage reads coverage JSON. A third "empty" marker is ignored.
func ParseCoverage(raw []byte) ([][2]float64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil {
		return nil, err
	}
	out := make([][2]float64, 0, len(rows))
	for _, row := range rows {
		var parts []any
		if err := json.Unmarshal(row, &parts); err != nil || len(parts) < 2 {
			continue
		}
		start, sok := parts[0].(float64)
		end, eok := parts[1].(float64)
		if sok && eok && end > start {
			out = append(out, [2]float64{start, end})
		}
	}
	return out, nil
}

// ClipCueJSON drops cues that start inside zones and keeps the others.
// Words that start inside a zone are removed, and the cue text is the words that remain.
func ClipCueJSON(raw []byte, zones []Span) (kept []byte, removed int, err error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return []byte("[]"), 0, nil
	}
	var rows []json.RawMessage
	if err = json.Unmarshal([]byte(trimmed), &rows); err != nil {
		return nil, 0, err
	}
	out := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		next, ok, clipErr := clipCueObject(row, zones)
		if clipErr != nil {
			return nil, 0, clipErr
		}
		if !ok {
			removed++
			continue
		}
		out = append(out, next)
	}
	kept, err = json.Marshal(out)
	return kept, removed, err
}

func clipCueObject(raw json.RawMessage, zones []Span) (json.RawMessage, bool, error) {
	var cue struct {
		Start float64         `json:"start"`
		End   float64         `json:"end"`
		Text  string          `json:"text"`
		Words []captions.Word `json:"words"`
	}
	if err := json.Unmarshal(raw, &cue); err != nil {
		return nil, false, err
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, false, err
	}
	if obj == nil {
		return nil, false, nil
	}
	if len(cue.Words) > 0 {
		words := make([]captions.Word, 0, len(cue.Words))
		for _, word := range cue.Words {
			if strings.TrimSpace(word.Text) == "" || !(word.End > word.Start) {
				continue
			}
			if PointInside(word.Start, zones) {
				continue
			}
			words = append(words, word)
		}
		if len(words) == 0 {
			return nil, false, nil
		}
		obj["start"] = words[0].Start
		obj["end"] = words[len(words)-1].End
		obj["text"] = joinWords(words)
		obj["words"] = words
		encoded, err := json.Marshal(obj)
		return encoded, err == nil, err
	}
	if PointInside(cue.Start, zones) || !(cue.End > cue.Start) {
		return nil, false, nil
	}
	start, end, ok := ClipSpan(cue.Start, cue.End, zones)
	if !ok {
		return nil, false, nil
	}
	obj["start"] = start
	obj["end"] = end
	encoded, err := json.Marshal(obj)
	return encoded, err == nil, err
}

func joinWords(words []captions.Word) string {
	parts := make([]string, 0, len(words))
	for _, word := range words {
		text := strings.TrimSpace(word.Text)
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}

// CoverageAfterTrim is the coverage to store after cues in zone are removed.
// A transcript that already covered the file stays covered through duration.
// A partial transcript covers through the later of the zone and the last kept cue.
func CoverageAfterTrim(stored, cuesBefore []byte, keptEnd, duration float64, zone Span) ([]byte, error) {
	if duration > 0 && transcriptCovered(duration, stored, cuesBefore) {
		return json.Marshal([][2]float64{{0, duration}})
	}
	ranges, err := ParseCoverage(stored)
	if err != nil {
		return nil, err
	}
	if len(ranges) == 0 {
		// A finished row stores empty coverage. Speech that reaches the end of
		// the file stays finished, or the next pass reopens the ending.
		if duration > 0 && speechReachesEnd(cuesBefore, duration) {
			return json.Marshal([][2]float64{{0, duration}})
		}
		end := zone.End
		if keptEnd > end {
			end = keptEnd
		}
		if end <= 0 {
			return []byte("[]"), nil
		}
		return json.Marshal([][2]float64{{0, end}})
	}
	ranges = MergePairs(append(ranges, [2]float64{zone.Start, zone.End}))
	return json.Marshal(ranges)
}

func speechReachesEnd(cues []byte, duration float64) bool {
	if duration <= 0 || !captions.TranscriptHasSpeech("", cues) {
		return false
	}
	var parsed []captions.Cue
	if json.Unmarshal(cues, &parsed) != nil {
		return false
	}
	end := 0.0
	for _, cue := range parsed {
		if captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		if cue.End > end {
			end = cue.End
		}
	}
	return end >= duration-60
}

func transcriptCovered(duration float64, coverage, cues []byte) bool {
	ranges, err := ParseCoverage(coverage)
	if err != nil {
		return false
	}
	if len(ranges) > 0 {
		return contiguous(ranges) >= duration-1
	}
	return cueUnion(cues, duration) >= duration*0.95
}

func contiguous(ranges [][2]float64) float64 {
	cursor := 0.0
	for _, span := range MergePairs(ranges) {
		if span[1] <= cursor {
			continue
		}
		if span[0] > cursor+1 {
			break
		}
		if span[1] > cursor {
			cursor = span[1]
		}
	}
	return cursor
}

func cueUnion(raw []byte, duration float64) float64 {
	var cues []captions.Cue
	if json.Unmarshal(raw, &cues) != nil {
		return 0
	}
	spans := make([]Span, 0, len(cues))
	speech := false
	for _, cue := range cues {
		if captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		start, end := cue.Start, cue.End
		if start < 0 {
			start = 0
		}
		if duration > 0 && end > duration {
			end = duration
		}
		if end > start {
			speech = true
			spans = append(spans, Span{Start: start, End: end})
		}
	}
	if !speech {
		return 0
	}
	return CoveredSeconds(spans, duration)
}
