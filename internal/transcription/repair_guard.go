package transcription

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

var ErrErasedFlag = errors.New("repair erased flagged word")

// RejectUnsafeReplacement reports a Whisper splice that must not replace saved cues.
// The saved transcript stays in place when this returns an error. Repeated short
// phrases, a collapsed token count, and flagged words that disappear from the
// text are rejected.
func RejectUnsafeReplacement(previous, replacement []captions.Cue, start, end float64, frozen ...censor.Options) error {
	if len(replacement) == 0 {
		return fmt.Errorf("repair recognized no speech; original transcript retained")
	}
	prior := cuesOverlapping(previous, start, end)
	if err := rejectRepeatedPhrase(replacement); err != nil {
		return err
	}
	if err := rejectCollapsedText(prior, replacement); err != nil {
		return err
	}
	for _, opt := range append([]censor.Options{censor.TranscriptRepairOptions()}, frozen...) {
		if err := rejectErasedFlags(prior, replacement, opt); err != nil {
			return err
		}
	}
	return nil
}

func cuesOverlapping(cues []captions.Cue, start, end float64) []captions.Cue {
	if end <= start {
		return cues
	}
	var out []captions.Cue
	for _, cue := range cues {
		if cue.End > start && cue.Start < end {
			out = append(out, cue)
		}
	}
	return out
}

func rejectRepeatedPhrase(cues []captions.Cue) error {
	if len(cues) < 3 {
		return nil
	}
	counts := map[string]int{}
	for _, cue := range cues {
		counts[normalizeRepairText(cue.Text)]++
	}
	for phrase, n := range counts {
		if phrase == "" || n < 3 {
			continue
		}
		words := len(strings.Fields(phrase))
		known := phrase == "i'm sorry" || phrase == "i didnt respond quick enough" || phrase == "i didn't respond quick enough"
		if known && n*5 >= len(cues)*2 {
			return fmt.Errorf("repair repeated %q %d times; original transcript retained", phrase, n)
		}
		if words > 0 && words <= 8 && n*2 >= len(cues) && n >= 4 {
			return fmt.Errorf("repair repeated %q %d times; original transcript retained", phrase, n)
		}
	}
	return nil
}

func rejectCollapsedText(previous, replacement []captions.Cue) error {
	before := tokenCount(previous)
	after := tokenCount(replacement)
	if before >= 20 && after*10 < before*3 {
		return fmt.Errorf("repair collapsed %d words to %d; original transcript retained", before, after)
	}
	return nil
}

func rejectErasedFlags(previous, replacement []captions.Cue, opt censor.Options) error {
	before := flaggedCounts(previous, opt)
	after := flaggedCounts(replacement, opt)
	for token, n := range before {
		if after[token] < n {
			return fmt.Errorf("%w %q; original transcript retained", ErrErasedFlag, token)
		}
	}
	return nil
}

func flaggedCounts(cues []captions.Cue, opt censor.Options) map[string]int {
	opt.Normalize()
	rich := make([]censor.RichCue, len(cues))
	for i, cue := range cues {
		rich[i] = censor.RichCue{Start: cue.Start, End: cue.End, Text: cue.Text}
	}
	counts := map[string]int{}
	for _, hit := range censor.WordHits(rich, opt) {
		key := strings.ToLower(strings.TrimSpace(hit.Word))
		// A masked caption and the same spoken word must debit the same
		// counter. Both spellings must be blocked under this exact policy.
		if spoken, ok := censor.CanonicalAlignmentToken(key, opt); ok {
			key = spoken
		}
		if key != "" {
			counts[key]++
		}
	}
	return counts
}

func tokenCount(cues []captions.Cue) int {
	n := 0
	for _, cue := range cues {
		n += len(strings.Fields(cue.Text))
	}
	return n
}

func normalizeRepairText(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	text = strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsPunct(r) || unicode.IsSpace(r)
	})
	return strings.Join(strings.Fields(text), " ")
}
