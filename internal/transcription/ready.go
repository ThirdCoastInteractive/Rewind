package transcription

import (
	"encoding/json"
	"math"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/pkg/captions"
)

// TranscriptFinished reports whether captions cover durationSeconds.
// Missing coverage counts only when merged speech and silence cues cover at least 95% of
// the duration. Stored coverage must run from the start to within a second of the end.
func TranscriptFinished(durationSeconds float64, coverageJSON, cuesJSON []byte) bool {
	return TranscriptFinishedWithThreshold(durationSeconds, coverageJSON, cuesJSON, 0.95)
}

// TranscriptFinishedWithThreshold evaluates legacy transcripts without stored
// coverage by the merged span of their cues. Explicit coverage keeps the
// stricter contiguous-range completion rule.
func TranscriptFinishedWithThreshold(durationSeconds float64, coverageJSON, cuesJSON []byte, minCoverage float64) bool {
	if durationSeconds <= 0 || math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) {
		return false
	}
	ranges, empty, ok := parseCoverage(coverageJSON)
	if !ok {
		return false
	}
	if empty {
		if math.IsNaN(minCoverage) || math.IsInf(minCoverage, 0) || minCoverage <= 0 || minCoverage > 1 {
			minCoverage = 0.95
		}
		return cueCoverage(cuesJSON, durationSeconds) >= minCoverage
	}
	return ContiguousCovered(ranges, durationSeconds) >= durationSeconds-1
}

func cueCoverage(cuesJSON []byte, duration float64) float64 {
	trimmed := strings.TrimSpace(string(cuesJSON))
	if trimmed == "" || trimmed == "null" {
		return 0
	}
	var cues []captions.Cue
	if json.Unmarshal([]byte(trimmed), &cues) != nil || len(cues) == 0 {
		return 0
	}
	spans := make([][2]float64, 0, len(cues))
	hasSpeech := false
	for _, cue := range cues {
		start := math.Max(0, cue.Start)
		end := math.Min(duration, cue.End)
		if end > start {
			if !captions.IsSilencePlaceholder(cue.Text) {
				hasSpeech = true
			}
			spans = append(spans, [2]float64{start, end})
		}
	}
	if len(spans) == 0 || !hasSpeech {
		return 0
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	covered, start, end := 0.0, spans[0][0], spans[0][1]
	for _, span := range spans[1:] {
		if span[0] <= end {
			if span[1] > end {
				end = span[1]
			}
			continue
		}
		covered += end - start
		start, end = span[0], span[1]
	}
	covered += end - start
	return covered / duration
}

func parseCoverage(coverageJSON []byte) (ranges [][2]float64, empty, ok bool) {
	trimmed := strings.TrimSpace(string(coverageJSON))
	if trimmed == "" || trimmed == "null" {
		return nil, true, true
	}
	if err := json.Unmarshal([]byte(trimmed), &ranges); err != nil {
		return nil, false, false
	}
	if len(ranges) == 0 {
		return nil, true, true
	}
	return ranges, false, true
}

func joinedCueText(cuesJSON []byte) string {
	trimmed := strings.TrimSpace(string(cuesJSON))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var cues []captions.Cue
	if err := json.Unmarshal([]byte(trimmed), &cues); err != nil {
		return ""
	}
	parts := make([]string, len(cues))
	for i, c := range cues {
		parts[i] = c.Text
	}
	return strings.Join(parts, " ")
}

// cueReachesEnd is true when a parsed cue ends within EndSlackSeconds of duration.
// Unparsed cues do not.
func cueReachesEnd(cuesJSON []byte, duration float64) bool {
	trimmed := strings.TrimSpace(string(cuesJSON))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var cues []captions.Cue
	if err := json.Unmarshal([]byte(trimmed), &cues); err != nil {
		return false
	}
	limit := duration - EndSlackSeconds
	for _, c := range cues {
		if c.End >= limit {
			return true
		}
	}
	return false
}
