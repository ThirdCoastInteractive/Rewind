package mcp

import (
	"encoding/json"
	"testing"
)

func TestStitchApplyLegacyCardObjectSchema(t *testing.T) {
	schema := stitchApplyInputSchema()
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"font":"UnifrakturCook","font_size":56,"text":"Hello","extension":{"x":1}}`, `null`} {
		var legacy any
		if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
			t.Fatal(err)
		}
		input := map[string]any{"project_id": "fixture", "expected_revision": float64(1), "operation_key": "fixture", "summary": "title", "operations": []any{map[string]any{"type": "update_segment", "target_id": "card", "segment": map[string]any{"id": "card", "type": "title", "video_id": "", "clip_id": "", "export_job_id": "", "start_us": float64(0), "source_in_us": float64(0), "duration_us": float64(4000000), "legacy": legacy}}}}
		if err := resolved.Validate(input); err != nil {
			t.Fatalf("legacy %s rejected: %v", raw, err)
		}
		input["operations"].([]any)[0].(map[string]any)["segment"].(map[string]any)["legacy"] = []any{float64(123)}
		if err := resolved.Validate(input); err == nil {
			t.Fatal("legacy byte array was accepted")
		}
	}
}
