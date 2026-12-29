package captions

import (
	"strings"
	"testing"
)

func TestParseWhisperJSONErrorObjectIsNotSilence(t *testing.T) {
	cases := []string{
		`{"error":"x"}`,
		`{"error":"x","segments":[]}`,
		`{"error":"x","text":""}`,
		`{"error":{"message":"decoder broke"}}`,
	}
	for _, raw := range cases {
		cues, err := ParseWhisperJSON([]byte(raw))
		if err == nil || len(cues) != 0 {
			t.Fatalf("%s cues=%#v err=%v", raw, cues, err)
		}
		if strings.Contains(raw, `"x"`) && !strings.Contains(err.Error(), "x") {
			t.Fatalf("%s err = %v", raw, err)
		}
		if strings.Contains(raw, "decoder broke") && !strings.Contains(err.Error(), "decoder broke") {
			t.Fatalf("%s err = %v", raw, err)
		}
		if strings.Contains(err.Error(), "missing transcript fields") {
			t.Fatalf("%s was treated as a missing payload: %v", raw, err)
		}
	}
}

func TestParseWhisperJSONSilentSliceIsEmpty(t *testing.T) {
	cases := []string{
		`{}`,
		`{"segments":[]}`,
		`{"text":""}`,
		`{"text":"","segments":[]}`,
		`{"transcription":[]}`,
	}
	for _, raw := range cases {
		cues, err := ParseWhisperJSON([]byte(raw))
		if err != nil || len(cues) != 0 {
			t.Fatalf("%s cues=%#v err=%v", raw, cues, err)
		}
	}
}
