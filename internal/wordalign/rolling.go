package wordalign

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

// recoverRolling is limited to historical automatic imports. Never rewrite a
// manual cue, editable project, speaker field or an existing word interval.
// The caller publishes the patch through the normal leased backup and CAS.
func (t *Transcript) recoverRolling(raw []json.RawMessage, opt censor.Options) map[int]json.RawMessage {
	if t.sourceKind != "yt_auto" || t.StoredLang != "en" {
		return nil
	}
	candidate := false
	for i := range t.Align {
		c := t.Cues[i]
		if len(c.Words) == 0 && c.End-c.Start < .05 {
			candidate = true
			break
		}
	}
	if !candidate {
		return nil
	}
	var original []captions.Cue
	if json.Unmarshal(t.BaseRaw, &original) != nil || len(original) != len(raw) {
		return nil
	}
	restored, _, err := captions.RecoverRollingTimings(original, t.rawVTT)
	if err != nil {
		restored = original
	}
	if id, err := uuid.Parse(t.VideoID); err == nil {
		path := filepath.Join(filepath.Dir(t.Path), id.String()+".captions.en.src.vtt")
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() <= 32<<20 {
			if data, err := os.ReadFile(path); err == nil {
				if next, _, err := captions.RecoverRollingTimings(restored, string(data)); err == nil {
					restored = next
				}
			}
		}
	}
	out := make(map[int]json.RawMessage)
	for i := range t.Align {
		c := restored[i]
		if len(original[i].Words) != 0 || len(c.Words) == 0 || c.End == original[i].End {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw[i], &fields) != nil {
			continue
		}
		// An annotated cue could have a manually adjusted boundary. Only
		// correct pristine display echoes with their exact original VTT.
		pristine := true
		for key := range fields {
			switch key {
			case "start", "end", "text", "words":
			default:
				pristine = false
			}
		}
		if !pristine {
			continue
		}
		fields["start"], _ = json.Marshal(c.Start)
		fields["end"], _ = json.Marshal(c.End)
		fields["words"], _ = json.Marshal(c.Words)
		b, err := json.Marshal(fields)
		var rich censor.RichCue
		if err != nil || json.Unmarshal(b, &rich) != nil || censor.CueNeedsAlignment(rich, opt) {
			continue
		}
		valid := true
		for _, w := range rich.Words {
			if !censor.WordValid(w, rich.Start, rich.End) {
				valid = false
				break
			}
		}
		if valid {
			out[i] = b
		}
	}
	return out
}

func (t *Transcript) displayEcho(i int) bool {
	c := t.Cues[i]
	return t.sourceKind == "yt_auto" && len(c.Words) == 0 && c.End-c.Start < .05
}
