package stitch

import (
	"bytes"
	"encoding/json"
)

// MarkExplicitCaptionPositions marks coordinates supplied by a new operation
// request while leaving legacy stored documents untouched. An explicit
// position_set value always wins, including false.
func MarkExplicitCaptionPositions(raw []byte, operations []Operation) error {
	var payload struct {
		Operations []json.RawMessage `json:"operations"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return err
	}
	for i := range operations {
		if i >= len(payload.Operations) {
			break
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(payload.Operations[i], &fields); err != nil {
			return err
		}
		if captionHasExplicitPosition(fields["caption"]) && operations[i].Caption != nil {
			operations[i].Caption.Style.PositionSet = true
		}
		markCaptionList := func(key string, captions []Caption) {
			var rawCaptions []json.RawMessage
			if json.Unmarshal(fields[key], &rawCaptions) != nil {
				return
			}
			for j := range captions {
				if j < len(rawCaptions) && captionHasExplicitPosition(rawCaptions[j]) {
					operations[i].Captions[j].Style.PositionSet = true
				}
			}
		}
		markCaptionList("captions", operations[i].Captions)
		markImported := func() {
			var rawCaptions []json.RawMessage
			if json.Unmarshal(fields["imported_captions"], &rawCaptions) != nil {
				return
			}
			for j := range operations[i].ImportedCaptions {
				if j < len(rawCaptions) && captionHasExplicitPosition(rawCaptions[j]) {
					operations[i].ImportedCaptions[j].Style.PositionSet = true
				}
			}
		}
		markImported()
	}
	return nil
}

func captionHasExplicitPosition(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var caption map[string]json.RawMessage
	if json.Unmarshal(raw, &caption) != nil {
		return false
	}
	var style map[string]json.RawMessage
	if json.Unmarshal(caption["style"], &style) != nil {
		return false
	}
	if _, explicitMarker := style["position_set"]; explicitMarker {
		return false
	}
	return hasCoordinate(style["x"]) || hasCoordinate(style["y"])
}

func hasCoordinate(raw json.RawMessage) bool {
	return len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
