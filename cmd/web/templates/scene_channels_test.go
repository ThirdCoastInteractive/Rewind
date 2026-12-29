package templates

import (
	"strings"
	"testing"
)

func TestSceneChannelDropdownIgnoresInOperator(t *testing.T) {
	filter := map[string]any{
		"channel": map[string]any{
			"$in": []any{"chan-quartering", "chan-clips"},
		},
		"$in": []any{"not-a-channel"},
	}
	names := map[string]string{
		"chan-quartering": "The Quartering",
		"chan-clips":      "Kino &amp; Clips",
		"$in":             "$in",
	}
	options := SceneChannelOptions(filter, names)
	if len(options) != 2 {
		t.Fatalf("%+v", options)
	}
	for _, option := range options {
		if strings.HasPrefix(option.Label, "$") || strings.HasPrefix(option.ID, "$") {
			t.Fatalf("operator became an option: %+v", option)
		}
	}
	if options[0].ID != "chan-quartering" || options[0].Label != "The Quartering" {
		t.Fatalf("%+v", options[0])
	}
	if options[1].Label != "Kino & Clips" {
		t.Fatalf("%+v", options[1])
	}

	bare := SceneChannelOptions(map[string]any{"$in": []any{"$in", "real-id"}}, map[string]string{"real-id": "Real"})
	if len(bare) != 1 || bare[0].Label != "Real" || strings.HasPrefix(bare[0].Label, "$") {
		t.Fatalf("%+v", bare)
	}
}
