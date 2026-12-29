package main

import (
	"errors"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

var errDisputedRepeat = errors.New("repair did not confirm both copies of a flagged phrase; saved transcript retained")

// Pick at most one local pair per repair. Disagreement about several repeats
// needs a smaller range. Count the positions as well as the words so a flag
// hallucinated elsewhere in a long pass cannot stand in for a lost occurrence.
func disputedRepeat(saved, fresh []captions.Cue, start, end float64) (int, bool) {
	found := -1
	for i := 1; i < len(saved); i++ {
		a, b := saved[i-1], saved[i]
		if a.Start < start || b.End > end || a.End > b.Start || b.Start-a.End > 0.25 || b.End-a.Start > 10 ||
			i > 1 && saved[i-2].End > a.Start || i+1 < len(saved) && saved[i+1].Start < b.End ||
			normalizedRepairPhrase(a.Text) != normalizedRepairPhrase(b.Text) {
			continue
		}
		phrase, flag := repairFlaggedPhrase(a)
		other, _ := repairFlaggedPhrase(b)
		if phrase == "" || phrase != other {
			continue
		}
		var heardA, heardB bool
		for _, cue := range fresh {
			if cue.End <= a.Start || cue.Start >= b.End {
				continue
			}
			for _, word := range cue.Words {
				if normalizedRepairPhrase(word.Text) != normalizedRepairPhrase(flag.Text) || word.End <= word.Start {
					continue
				}
				heardA = heardA || word.Start >= a.Start && word.End <= a.End
				heardB = heardB || word.Start >= b.Start && word.End <= b.End
			}
		}
		if heardA && heardB {
			continue
		}
		if found >= 0 {
			return -1, true
		}
		found = i - 1
	}
	return found, found >= 0
}

// confirmDuplicateEvent checks whether one of two consecutive copies of a
// flagged utterance is actually a sound caption. Whisper must hear the same
// sound and the same surviving utterance jointly and on isolated source audio.
// Return only the event: the surviving cue already has corroborated word times.
func confirmDuplicateEvent(pair, joint []captions.Cue, recognize func(float64, float64) ([]captions.Cue, error)) (int, captions.Cue, error) {
	var empty captions.Cue
	if len(joint) != 2 {
		return -1, empty, nil
	}
	eventSlot := 0
	if repairSound(joint[0]) == "" {
		eventSlot = 1
	}
	event, speech := pair[eventSlot], pair[1-eventSlot]
	sound := repairSound(joint[eventSlot])
	jointEvent, jointSpeech := joint[eventSlot], joint[1-eventSlot]
	if sound == "" || jointEvent.Start < event.Start || jointEvent.End > event.End ||
		joint[0].End > joint[1].Start {
		return -1, empty, nil
	}
	phrase, oldFlag := repairFlaggedPhrase(speech)
	heard, jointFlag := repairFlaggedPhrase(jointSpeech)
	if phrase == "" || phrase != heard || jointFlag.Start < speech.Start || jointFlag.End > speech.End ||
		min(oldFlag.End, jointFlag.End) <= max(oldFlag.Start, jointFlag.Start) {
		return -1, empty, nil
	}
	isolatedEvent, err := recognize(event.Start, event.End)
	if err != nil {
		return -1, empty, err
	}
	if len(isolatedEvent) != 1 || repairSound(isolatedEvent[0]) != sound {
		return -1, empty, nil
	}
	confirmed := isolatedEvent[0]
	if confirmed.Start < event.Start || confirmed.End > event.End ||
		min(jointEvent.End, confirmed.End) <= max(jointEvent.Start, confirmed.Start) {
		return -1, empty, nil
	}
	isolatedSpeech, err := recognize(speech.Start, speech.End)
	if err != nil || len(isolatedSpeech) != 1 {
		return -1, empty, err
	}
	heard, isolatedFlag := repairFlaggedPhrase(isolatedSpeech[0])
	if heard != phrase || isolatedFlag.Start < speech.Start || isolatedFlag.End > speech.End {
		return -1, empty, nil
	}
	// At least half the shorter of the two single-cue word readings must
	// also lie in the joint pass. A grazing boundary overlap is ambiguous.
	common := min(oldFlag.End, jointFlag.End, isolatedFlag.End) - max(oldFlag.Start, jointFlag.Start, isolatedFlag.Start)
	if common < 0.5*min(oldFlag.End-oldFlag.Start, isolatedFlag.End-isolatedFlag.Start) {
		return -1, empty, nil
	}
	return eventSlot, confirmed, nil
}

func normalizedRepairPhrase(text string) string {
	fields := strings.Fields(text)
	for i, word := range fields {
		fields[i] = strings.ToLower(strings.TrimFunc(word, unicode.IsPunct))
	}
	return strings.Join(fields, " ")
}

// Only explicit, unambiguous sound annotations are evidence. In particular,
// an empty result, an arbitrary parenthetical, or the spoken word "laughs"
// cannot authorize removing a flagged utterance.
func repairSound(cue captions.Cue) string {
	text := strings.ToLower(strings.TrimSpace(cue.Text))
	if len(text) < 3 || !(text[0] == '[' && text[len(text)-1] == ']' || text[0] == '(' && text[len(text)-1] == ')') {
		return ""
	}
	if len(cue.Words) != 1 || !strings.EqualFold(strings.TrimSpace(cue.Words[0].Text), text) ||
		!(cue.Start <= cue.Words[0].Start && cue.Words[0].Start < cue.Words[0].End && cue.Words[0].End <= cue.End) {
		return ""
	}
	switch strings.TrimSpace(text[1 : len(text)-1]) {
	case "laughs", "laughing", "laughter":
		return "laughter"
	case "clapping", "applause":
		return "applause"
	case "coughs", "coughing":
		return "coughing"
	}
	return ""
}

// Require every spoken word to have a matching timed token and exactly one
// flagged token. More complex alignments stay under the ordinary repair guard.
func repairFlaggedPhrase(cue captions.Cue) (string, captions.Word) {
	fields := strings.Fields(cue.Text)
	var empty captions.Word
	if len(fields) == 0 || len(fields) != len(cue.Words) {
		return "", empty
	}
	hits := censor.WordHits([]censor.RichCue{{Text: cue.Text}}, censor.TranscriptRepairOptions())
	if len(hits) != 1 {
		return "", empty
	}
	var flagged captions.Word
	for i, w := range cue.Words {
		fields[i] = normalizedRepairPhrase(fields[i])
		if fields[i] == "" || fields[i] != normalizedRepairPhrase(w.Text) || !(cue.Start <= w.Start && w.Start < w.End && w.End <= cue.End) {
			return "", empty
		}
		if fields[i] == normalizedRepairPhrase(hits[0].Word) {
			flagged = w
		}
	}
	if flagged.Text == "" {
		return "", empty
	}
	return strings.Join(fields, " "), flagged
}
