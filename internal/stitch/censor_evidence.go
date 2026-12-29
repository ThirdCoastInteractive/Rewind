package stitch

import (
	"encoding/json"

	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

// censorCueEvidence binds a forced-alignment receipt to the cue and source file.
// Stored word times are already enough to bleep. Rewriting them changes the
// transcript fingerprint and supersedes context windows the clipper is using.
func censorCueEvidence(cue map[string]json.RawMessage, t *alignmentTranscript) string {
	return wordalign.CueEvidence(cue, t.path, t.lang, t.mediaStamp)
}

// Short isolated words can align to a similar sound in the padding. Anchor
// them with adjacent transcript phrases, while persisting only the target cue.
func censorAlignmentContext(cues []censor.RichCue, index int, options censor.Options) (string, float64, float64, int, int) {
	return wordalign.CueContext(cues, index, options)
}

func selectCensorAlignmentCues(t *alignmentTranscript, options censor.Options, cut censor.Cut) error {
	var raw []map[string]json.RawMessage
	if err := json.Unmarshal(t.baseRaw, &raw); err != nil {
		return err
	}
	for i, cue := range t.cues {
		// Include boundary context: existing ASR timestamps can drift beyond
		// the cut even though the spoken word is audible within it.
		_, readEnd := cut.SourceRead()
		if cue.End < cut.SourceStart-1.25 || cue.Start > readEnd+1.25 {
			continue
		}
		// A cue whose flagged words already have times renders from those times.
		// Sending it through the aligner again moves the bleep onto neighboring
		// speech, and writing the cue back invalidated clipping analysis.
		if !cueHasUntimedFlaggedWord(cue, options) {
			continue
		}
		var receipt string
		_ = json.Unmarshal(raw[i]["censor_alignment"], &receipt)
		if receipt != censorCueEvidence(raw[i], t) {
			t.align[i] = struct{}{}
		}
	}
	return nil
}

// cueHasUntimedFlaggedWord reports a swear in the cue that has no usable
// stored time. Timed swears already match the stitch preview and must not be
// sent through the aligner.
func cueHasUntimedFlaggedWord(cue censor.RichCue, options censor.Options) bool {
	for _, hit := range censor.WordHits([]censor.RichCue{cue}, options) {
		if !hit.Aligned {
			return true
		}
	}
	return false
}
