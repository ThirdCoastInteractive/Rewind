package clip_api

import (
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestCutExportProcessing(t *testing.T) {
	framing := []ffmpeg.FilterSpec{{Type: "crop"}, {Type: "scale"}}
	stack := []byte(`[{"type":"brightness"}]`)
	saved := censor.Options{Enabled: true, Mode: "tone", ToneHz: 800}
	for _, tc := range []struct {
		body     string
		censored bool
		count    int
	}{
		{`{"format":"mp4"}`, true, 3},
		{`{"format":"mp4","censor":null,"skip_filters":true}`, true, 2},
		{`{"format":"mp4","censor":{"mode":"silence"}}`, true, 3},
		{`{"format":"webm","censor":{"enabled":false}}`, false, 3},
		{`{"format":"mp4","censor":{"enabled":false},"skip_filters":true}`, false, 2},
		{`{"format":"gif"}`, false, 3},
	} {
		var req exportRequest
		if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
			t.Fatal(err)
		}
		spec, err := req.exportSpec(framing, stack, saved)
		if err != nil || len(spec.Filters) != tc.count || spec.Filters[0].Type != "crop" || spec.Filters[1].Type != "scale" {
			t.Fatalf("%s: filters %#v, error %v", tc.body, spec.Filters, err)
		}
		if (spec.Censor != nil) != tc.censored || (spec.Censor != nil && (!spec.Censor.Enabled || spec.Censor.Mode != "tone" || spec.Censor.ToneHz != 800)) {
			t.Fatalf("%s: censor %#v", tc.body, spec.Censor)
		}
	}
}

func TestCropOnlyBypassesInvalidSavedSettings(t *testing.T) {
	var req exportRequest
	if err := json.Unmarshal([]byte(`{"format":"mp4","censor":{"enabled":false},"skip_filters":true}`), &req); err != nil {
		t.Fatal(err)
	}
	spec, err := req.exportSpec([]ffmpeg.FilterSpec{{Type: "crop"}}, []byte("invalid"), censor.Options{Enabled: true, Mode: "clip"})
	if err != nil || spec.Censor != nil || len(spec.Filters) != 1 {
		t.Fatalf("crop only: %#v, error %v", spec, err)
	}
}

func TestClipFilterSpecs(t *testing.T) {
	empty, err := clipFilterSpecs(nil)
	if err != nil || empty != nil {
		t.Fatalf("empty: %#v %v", empty, err)
	}
	nullSpecs, err := clipFilterSpecs([]byte("null"))
	if err != nil || nullSpecs != nil {
		t.Fatalf("null: %#v %v", nullSpecs, err)
	}
	specs, err := clipFilterSpecs([]byte(`[{"type":"brightness","params":{"amount":0.2}}]`))
	if err != nil || len(specs) != 1 || specs[0].Type != "brightness" {
		t.Fatalf("specs: %#v %v", specs, err)
	}
	if _, err := clipFilterSpecs([]byte(`{"type":"brightness"}`)); err == nil {
		t.Fatal("expected an object stack to fail")
	}
}
