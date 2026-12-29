package mcp

import (
	"fmt"
	"strings"

	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
)

var (
	errPhraseQueryExclusive     = fmt.Errorf("use query_groups or query/queries, not both")
	errPhraseTooManyGroups      = fmt.Errorf("at most 8 topic groups")
	errPhraseQueryOrQueries     = fmt.Errorf("supply query or queries, not both")
	errPhraseQueryCount         = fmt.Errorf("supply 1–8 alternative queries")
	errPhraseQueryLength        = fmt.Errorf("each query must be at most 500 bytes")
	errPhraseQueryEmpty         = fmt.Errorf("each query needs a positive searchable word")
	errInvalidPlanSegmentBounds = fmt.Errorf("invalid segment bounds")
)

// transcriptWord is one timed token stored on a transcript cue.
type transcriptWord struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// Accept legacy w and word keys just like the context worker.
func (w *transcriptWord) UnmarshalJSON(raw []byte) error {
	var token captions.Word
	if err := token.UnmarshalJSON(raw); err != nil {
		return err
	}
	*w = transcriptWord{Text: token.Text, Start: token.Start, End: token.End}
	return nil
}

// transcriptCueIn is a stored cue, including word times when the JSON has them.
type transcriptCueIn struct {
	Start float64          `json:"start"`
	End   float64          `json:"end"`
	Text  string           `json:"text"`
	Words []transcriptWord `json:"words,omitempty"`
}

// transcriptCueOut is a get_transcript cue. speaker_id and person stay even when blank.
type transcriptCueOut struct {
	Start      float64                `json:"start"`
	End        float64                `json:"end"`
	Text       string                 `json:"text"`
	SpeakerID  string                 `json:"speaker_id"`
	Person     string                 `json:"person"`
	Activity   []transcriptActivity   `json:"speaker_activity,omitempty"`
	Concurrent []transcriptSpeechSpan `json:"concurrent_speech,omitempty"`
	Spans      []transcriptSpeechSpan `json:"speaker_spans,omitempty"`
	Words      []transcriptWord       `json:"words,omitempty"`
}

func cuesFromRich(cues []transcriptCueIn) []captions.Cue {
	out := make([]captions.Cue, len(cues))
	for i, cue := range cues {
		out[i] = captions.Cue{Start: cue.Start, End: cue.End, Text: cue.Text}
		for _, w := range cue.Words {
			out[i].Words = append(out[i].Words, captions.Word{Text: w.Text, Start: w.Start, End: w.End})
		}
	}
	return out
}

// transcriptCuesForResponse copies speaker fields and attaches word times.
// Cues dropped by the speaker filter are skipped. A cue with no words omits the field.
func transcriptCuesForResponse(spoken []speakerTranscriptCue, src []transcriptCueIn) []transcriptCueOut {
	out := make([]transcriptCueOut, len(spoken))
	used := 0
	for i, spokenCue := range spoken {
		var words []transcriptWord
		for used < len(src) {
			cue := src[used]
			used++
			if cue.Start == spokenCue.Start && cue.End == spokenCue.End && cue.Text == spokenCue.Text {
				if len(cue.Words) > 0 {
					words = cue.Words
				}
				break
			}
		}
		out[i] = spokenCue
		out[i].Words = words
	}
	return out
}

func filterRichCues(cues []transcriptCueIn, lo, hi float64, bounded bool) []transcriptCueIn {
	if !bounded {
		return cues
	}
	filtered := make([]transcriptCueIn, 0, len(cues))
	for _, cue := range cues {
		if cue.End >= lo && cue.Start <= hi {
			filtered = append(filtered, cue)
		}
	}
	return filtered
}

// cueTextHasPhrase reports an exact case-insensitive substring match.
func cueTextHasPhrase(text, phrase string) bool {
	phrase = strings.TrimSpace(phrase)
	if phrase == "" {
		return false
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(phrase))
}

func cueMatchesPhrase(text string, phrases []string, groups [][]string) bool {
	if len(groups) > 0 {
		for _, group := range groups {
			matched := false
			for _, phrase := range group {
				if cueTextHasPhrase(text, phrase) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
		return true
	}
	for _, phrase := range phrases {
		if cueTextHasPhrase(text, phrase) {
			return true
		}
	}
	return false
}

// Split mixed captions for speaker-filtered search only. Keep surrounding
// dialogue available for review, but never let it satisfy a speaker filter.
func speakerSearchCues(cues []captions.Cue, state speakeridentity.State, speaker string) ([]captions.Cue, []bool) {
	index := analysistimeline.NewSpeakerIndex(state.Turns)
	var out []captions.Cue
	var keep []bool
	for _, cue := range cues {
		c := index.Attribute(cue)
		if len(c.Spans) == 0 {
			out = append(out, cue)
			keep = append(keep, labelMatchesSpeaker(c.Speaker, state, speaker))
			continue
		}
		for _, span := range c.Spans {
			out = append(out, captions.Cue{Start: span.Start, End: span.End, Text: span.Text})
			keep = append(keep, labelMatchesSpeaker(span.Speaker, state, speaker))
		}
	}
	return out, keep
}

func labelMatchesSpeaker(label string, state speakeridentity.State, speaker string) bool {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" {
		return true
	}
	if label == "" {
		return false
	}
	if strings.EqualFold(label, speaker) {
		return true
	}
	id, ok := reliableSpeaker(label, state.Identities, nil)
	return ok && speakerNameEquals(id, speaker)
}

func speakerNameEquals(id speakeridentity.Identity, speaker string) bool {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" {
		return false
	}
	for _, name := range []string{id.DisplayName, id.CreatorName, id.WikiTitle, effectiveSpeakerName(id, nil)} {
		if strings.EqualFold(strings.TrimSpace(name), speaker) {
			return true
		}
	}
	return false
}

func collectTranscriptPhrases(query string, queries []string, groupsIn [][]string) ([]string, [][]string, error) {
	if len(groupsIn) > 0 {
		if strings.TrimSpace(query) != "" || len(queries) != 0 {
			return nil, nil, errPhraseQueryExclusive
		}
		if len(groupsIn) > 8 {
			return nil, nil, errPhraseTooManyGroups
		}
		groups := make([][]string, 0, len(groupsIn))
		for _, alternatives := range groupsIn {
			cleaned, err := cleanPhrases(alternatives)
			if err != nil {
				return nil, nil, err
			}
			groups = append(groups, cleaned)
		}
		return nil, groups, nil
	}
	if strings.TrimSpace(query) != "" {
		if len(queries) != 0 {
			return nil, nil, errPhraseQueryOrQueries
		}
		queries = []string{query}
	}
	cleaned, err := cleanPhrases(queries)
	if err != nil {
		return nil, nil, err
	}
	return cleaned, nil, nil
}

func cleanPhrases(queries []string) ([]string, error) {
	if len(queries) == 0 || len(queries) > 8 {
		return nil, errPhraseQueryCount
	}
	out := make([]string, 0, len(queries))
	for _, query := range queries {
		if len(query) > 500 {
			return nil, errPhraseQueryLength
		}
		query = strings.TrimSpace(query)
		if query == "" {
			return nil, errPhraseQueryEmpty
		}
		out = append(out, query)
	}
	return out, nil
}

func allPhraseTexts(phrases []string, groups [][]string) []string {
	out := []string{}
	if len(groups) == 0 {
		return append(out, phrases...)
	}
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

// clampPlanSegmentEnd keeps an end that is at most one second past the stored
// duration by clamping it to that duration. Further past is an error.
func clampPlanSegmentEnd(start, end float64, durationSeconds *int32) (float64, error) {
	if start < 0 {
		return 0, errInvalidPlanSegmentBounds
	}
	if durationSeconds != nil {
		dur := float64(*durationSeconds)
		if end-dur > 1 {
			return 0, errInvalidPlanSegmentBounds
		}
		if end > dur {
			end = dur
		}
	}
	if end <= start {
		return 0, errInvalidPlanSegmentBounds
	}
	return end, nil
}
