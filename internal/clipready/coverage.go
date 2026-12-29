package clipready

import (
	"encoding/json"
	"math"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	defaultMinTranscriptCoverage = 0.95
	// coverageEndSlack is how far the covered span may sit from either end.
	coverageEndSlack = 60
	// coverageGapLimit is the longest unexplained hole that still counts as covered.
	coverageGapLimit = 5 * 60
)

// Span is one coverage interval in seconds.
type Span struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// CoverageReport is one transcript measured against the full video duration.
// Ranges is never nil. CoveredS includes the bounded union of ranges and
// explicit silence, so an unexplained hole is not counted as covered time.
type CoverageReport struct {
	Complete bool
	Ranges   []Span
	CoveredS float64
}

// TranscriptCoverage reports whether a transcript covers durationS. Stored
// coverage uses the strict end and gap checks. Missing or empty coverage uses
// merged cue spans and the default 95% threshold.
func TranscriptCoverage(durationS float64, coverageJSON, cuesJSON []byte, silence []Span) CoverageReport {
	return TranscriptCoverageWithThreshold(durationS, coverageJSON, cuesJSON, silence, defaultMinTranscriptCoverage)
}

// TranscriptCoverageWithThreshold measures stored ranges strictly and legacy
// transcripts without stored coverage by their merged cue-span union.
func TranscriptCoverageWithThreshold(durationS float64, coverageJSON, cuesJSON []byte, silence []Span, minCoverage float64) CoverageReport {
	speech, cueSilence := cueSpans(cuesJSON)
	speech = clipSpans(speech, durationS)
	quiet := clipSpans(append(append([]Span{}, silence...), cueSilence...), durationS)
	ranges, explicit := storedRanges(coverageJSON)
	ranges = clipSpans(ranges, durationS)
	if !explicit {
		if emptyCoverage(coverageJSON) {
			ranges = speech
		} else {
			ranges = nil
		}
	}
	if ranges == nil {
		ranges = []Span{}
	}
	boundedCoverage := mergeSpans(append(append([]Span{}, ranges...), quiet...))
	complete := coverageComplete(durationS, ranges, quiet)
	if !explicit && emptyCoverage(coverageJSON) {
		complete = len(speech) > 0 && durationS > 0 && coveredSeconds(boundedCoverage)/durationS >= clampCoverageThreshold(minCoverage)
	} else if !explicit {
		complete = false
	}
	return CoverageReport{
		Complete: complete,
		Ranges:   ranges,
		CoveredS: coveredSeconds(boundedCoverage),
	}
}

func emptyCoverage(raw []byte) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "" || trimmed == "null" || trimmed == "[]"
}

func clipSpans(spans []Span, duration float64) []Span {
	clipped := make([]Span, 0, len(spans))
	for _, span := range spans {
		span.Start = math.Max(0, span.Start)
		span.End = math.Min(duration, span.End)
		if validSpan(span) {
			clipped = append(clipped, span)
		}
	}
	return mergeSpans(clipped)
}

func clampCoverageThreshold(threshold float64) float64 {
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold <= 0 || threshold > 1 {
		return defaultMinTranscriptCoverage
	}
	return threshold
}

// transcriptReadinessStatus turns a finished-but-incomplete transcript into
// partial. A missing transcript keeps the job status AnalysisStatus already chose.
func transcriptReadinessStatus(base string, hasTranscript, complete bool) string {
	if hasTranscript && !complete {
		return "partial"
	}
	return base
}

func secondsOrZero(v *int32) float64 {
	if v == nil || *v <= 0 {
		return 0
	}
	return float64(*v)
}

func coverageComplete(duration float64, ranges, silence []Span) bool {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return false
	}
	explained := mergeSpans(append(append([]Span{}, ranges...), silence...))
	if len(explained) == 0 {
		return false
	}
	if explained[0].Start > coverageEndSlack {
		return false
	}
	if duration-explained[len(explained)-1].End > coverageEndSlack {
		return false
	}
	prev := explained[0].End
	for _, sp := range explained[1:] {
		if sp.Start-prev > coverageGapLimit {
			return false
		}
		if sp.End > prev {
			prev = sp.End
		}
	}
	return true
}

func coveredSeconds(ranges []Span) float64 {
	sum := 0.0
	for _, sp := range ranges {
		sum += sp.End - sp.Start
	}
	return sum
}

func storedRanges(raw []byte) ([]Span, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil, false
	}
	var pairs [][2]float64
	if err := json.Unmarshal([]byte(trimmed), &pairs); err == nil {
		if spans := mergeSpans(spansFromPairs(pairs)); len(spans) > 0 {
			return spans, true
		}
	}
	var objs []Span
	if err := json.Unmarshal([]byte(trimmed), &objs); err == nil {
		if spans := mergeSpans(objs); len(spans) > 0 {
			return spans, true
		}
	}
	return nil, false
}

func spansFromPairs(pairs [][2]float64) []Span {
	out := make([]Span, 0, len(pairs))
	for _, pair := range pairs {
		out = append(out, Span{Start: pair[0], End: pair[1]})
	}
	return out
}

func cueSpans(raw []byte) (speech, silence []Span) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var cues []captions.Cue
	if json.Unmarshal([]byte(trimmed), &cues) != nil {
		return nil, nil
	}
	for _, cue := range cues {
		sp := Span{Start: cue.Start, End: cue.End}
		if !validSpan(sp) {
			continue
		}
		if captions.IsSilencePlaceholder(cue.Text) {
			silence = append(silence, sp)
			continue
		}
		speech = append(speech, sp)
	}
	return speech, silence
}

func mergeSpans(in []Span) []Span {
	cleaned := make([]Span, 0, len(in))
	for _, sp := range in {
		if validSpan(sp) {
			cleaned = append(cleaned, sp)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	sort.Slice(cleaned, func(i, j int) bool {
		if cleaned[i].Start == cleaned[j].Start {
			return cleaned[i].End < cleaned[j].End
		}
		return cleaned[i].Start < cleaned[j].Start
	})
	out := []Span{cleaned[0]}
	for _, sp := range cleaned[1:] {
		last := &out[len(out)-1]
		if sp.Start <= last.End {
			if sp.End > last.End {
				last.End = sp.End
			}
			continue
		}
		out = append(out, sp)
	}
	return out
}

func validSpan(sp Span) bool {
	if math.IsNaN(sp.Start) || math.IsNaN(sp.End) || math.IsInf(sp.Start, 0) || math.IsInf(sp.End, 0) {
		return false
	}
	return sp.End > sp.Start
}
