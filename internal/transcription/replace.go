package transcription

import (
	"encoding/json"
	"log/slog"
	"math"
	"regexp"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	SourceWhisper  = "whisper"
	SourceYTManual = "yt_manual"
	SourceYTAuto   = "yt_auto"
	SourceUpload   = "upload"
	SourceUnknown  = "unknown"

	// AutoLangSuffix marks a YouTube auto-caption track. It is not the primary transcript.
	AutoLangSuffix = "-x-ytauto"
	// SliverCueSeconds is the cue length YouTube auto-captions collapse to.
	SliverCueSeconds = 0.05
)

var speakerLabelText = regexp.MustCompile(`(?i)^\s*speaker[_ ]?\d+\s*:`)

// TinyCueFraction is the share of cues shorter than 50ms.
// An empty cue list is 0.
func TinyCueFraction(cues []captions.Cue) float64 {
	if len(cues) == 0 {
		return 0
	}
	tiny := 0
	for _, cue := range cues {
		if cue.End-cue.Start < SliverCueSeconds {
			tiny++
		}
	}
	return float64(tiny) / float64(len(cues))
}

// TinyCueFractionJSON is TinyCueFraction for stored cue JSON.
// Unparsed cues are 0 so a bad payload is not treated as slivers.
func TinyCueFractionJSON(cuesJSON []byte) float64 {
	cues, ok := decodeCues(cuesJSON)
	if !ok {
		return 0
	}
	return TinyCueFraction(cues)
}

// IsCaptionSlivers is true when more than half of the cues are under 50ms.
func IsCaptionSlivers(cues []captions.Cue) bool {
	return TinyCueFraction(cues) > 0.5
}

// IsCaptionSliversJSON is IsCaptionSlivers for stored cue JSON.
func IsCaptionSliversJSON(cuesJSON []byte) bool {
	return TinyCueFractionJSON(cuesJSON) > 0.5
}

// PrimaryCaptionsClean is the stored-primary captions_clean flag.
// The sidecar is not consulted. Speech is required, and fewer than 5% of cues
// may be under 50ms.
func PrimaryCaptionsClean(text string, cuesJSON []byte) bool {
	if !captions.TranscriptHasSpeech(text, cuesJSON) {
		return false
	}
	return TinyCueFractionJSON(cuesJSON) < 0.05
}

// IsAutoTrackLang reports a language tag that stores YouTube auto-captions.
func IsAutoTrackLang(lang string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(lang)), AutoLangSuffix)
}

// MayReplace reports whether incoming cues may overwrite current.
// A nil current row, or one without speech, may be written.
// explicitReplace bypasses the guards only for a whisper replacement.
// The reason is empty when the write is allowed.
func MayReplace(current *db.VideoTranscript, incomingSource string, incoming []captions.Cue, duration float64, explicitReplace bool) (bool, string) {
	if explicitReplace && incomingSource == SourceWhisper {
		return true, ""
	}
	if current == nil || !captions.TranscriptHasSpeech(current.Text, current.Cues) {
		return true, ""
	}
	if TranscriptFinished(duration, current.Coverage, current.Cues) {
		return false, "finished"
	}
	if duration > 0 {
		currentFraction := CoverageFraction(current.Coverage, current.Cues, duration)
		incomingFraction := CoverageFraction(nil, marshalCues(incoming), duration)
		if currentFraction >= incomingFraction {
			return false, "coverage"
		}
	}
	if current.Source == SourceWhisper && incomingSource != SourceWhisper {
		return false, "whisper"
	}
	if IsCaptionSlivers(incoming) {
		return false, "caption_slivers"
	}
	return true, ""
}

// CoverageFraction is the share of duration covered by stored ranges, or by
// the cue span when coverage is empty. duration <= 0 yields 0.
func CoverageFraction(coverage, cuesJSON []byte, duration float64) float64 {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0
	}
	ranges, empty, ok := parseCoverage(coverage)
	if ok && !empty {
		covered := 0.0
		for _, span := range mergeIntervals(ranges) {
			start := math.Max(0, span[0])
			end := math.Min(duration, span[1])
			if end > start {
				covered += end - start
			}
		}
		if covered > duration {
			covered = duration
		}
		return covered / duration
	}
	return cueCoverage(cuesJSON, duration)
}

// ReplacementCoverage is whisper progress a forced pass may continue.
// Slivers, a non-whisper source, and empty coverage are not progress.
func ReplacementCoverage(source string, coverage, cues []byte) []byte {
	if source != SourceWhisper || IsCaptionSliversJSON(cues) {
		return nil
	}
	trimmed := strings.TrimSpace(string(coverage))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil
	}
	return coverage
}

// ReplaceCaptionPlan plans a forced Whisper pass from in-progress replacement
// coverage. Nil coverage starts at the beginning so sliver ranges are not done.
func ReplaceCaptionPlan(duration, sliceSeconds float64, inProgress []byte) (CaptionPlan, error) {
	if len(bytesTrim(inProgress)) == 0 {
		return PlanCaptionWorkSlice(false, nil, duration, sliceSeconds)
	}
	return PlanCaptionWorkSlice(true, inProgress, duration, sliceSeconds)
}

func bytesTrim(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}

// LogPrimarySlivers emits an error when a primary-track write is caption slivers.
func LogPrimarySlivers(videoID, lang, source string, cues []captions.Cue) {
	if IsAutoTrackLang(lang) || !IsCaptionSlivers(cues) {
		return
	}
	slog.Error("caption_slivers", "video_id", videoID, "lang", lang, "source", source, "tiny_cue_pct", TinyCueFraction(cues)*100)
}

// Quality is one primary transcript's caption check.
type Quality struct {
	CueCount    int     `json:"cue_count"`
	TinyCuePct  float64 `json:"tiny_cue_pct"`
	SpeakerPct  float64 `json:"speaker_pct"`
	CoveragePct float64 `json:"coverage_pct"`
	Source      string  `json:"source"`
	Flag        string  `json:"flag"`
}

// MeasureQuality scores stored cues. caption_slivers wins over low_coverage.
func MeasureQuality(cuesJSON, coverage []byte, duration float64, source string) Quality {
	cues, _ := decodeCues(cuesJSON)
	tiny := TinyCueFraction(cues)
	coveragePct := CoverageFraction(coverage, cuesJSON, duration) * 100
	flag := "ok"
	switch {
	case tiny > 0.5:
		flag = "caption_slivers"
	case coveragePct < 90:
		flag = "low_coverage"
	case spokenCuesLackWords(cues):
		flag = "missing_word_timings"
	}
	return Quality{
		CueCount:    len(cues),
		TinyCuePct:  tiny * 100,
		SpeakerPct:  speakerPercent(cuesJSON),
		CoveragePct: coveragePct,
		Source:      source,
		Flag:        flag,
	}
}

// spokenCuesLackWords reports a spoken cue stored with an empty word array.
// A cue that has some timed words and one omitted token is not this flag.
func spokenCuesLackWords(cues []captions.Cue) bool {
	for _, cue := range cues {
		if strings.TrimSpace(cue.Text) == "" || captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		if len(cue.Words) == 0 {
			return true
		}
	}
	return false
}

func speakerPercent(cuesJSON []byte) float64 {
	trimmed := strings.TrimSpace(string(cuesJSON))
	if trimmed == "" || trimmed == "null" {
		return 0
	}
	var cues []struct {
		Text    string `json:"text"`
		Speaker string `json:"speaker"`
	}
	if json.Unmarshal([]byte(trimmed), &cues) != nil || len(cues) == 0 {
		return 0
	}
	labelled := 0
	for _, cue := range cues {
		if strings.TrimSpace(cue.Speaker) != "" || speakerLabelText.MatchString(cue.Text) {
			labelled++
		}
	}
	return float64(labelled) * 100 / float64(len(cues))
}

func decodeCues(cuesJSON []byte) ([]captions.Cue, bool) {
	trimmed := strings.TrimSpace(string(cuesJSON))
	if trimmed == "" || trimmed == "null" {
		return nil, true
	}
	var cues []captions.Cue
	if json.Unmarshal([]byte(trimmed), &cues) != nil {
		return nil, false
	}
	return cues, true
}

func marshalCues(cues []captions.Cue) []byte {
	if len(cues) == 0 {
		return []byte("[]")
	}
	raw, err := json.Marshal(cues)
	if err != nil {
		return []byte("[]")
	}
	return raw
}
