package wordalign

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestRecoverRollingOnlyPristineAutomaticEchoes(t *testing.T) {
	const source = "WEBVTT\n\n00:01.000 --> 00:02.000\nhello<00:01.500><c> world</c>\n\n00:02.000 --> 00:02.010\nhello world\n\n"
	for _, tc := range []struct {
		name, kind, extra string
		disk, want        bool
	}{
		{"source", "yt_auto", "", false, true}, {"disk", "yt_auto", "", true, true}, {"manual", "yt_manual", "", false, false},
		{"annotated", "yt_auto", `,"speaker_id":9007199254740993`, false, false},
		{"timed", "yt_auto", `,"words":[{"text":"hello","start":2,"end":2.01}]`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := []byte(`[{"start":2,"end":2.01,"text":"hello world"` + tc.extra + `}]`)
			c, err := censor.LoadRich(b)
			if err != nil {
				t.Fatal(err)
			}
			v := Transcript{Cues: c, VideoID: "ac7627a7-1c4b-4c7d-a4e9-e1d037461771", Path: filepath.Join(t.TempDir(), "source.mp4"), StoredLang: "en", rawVTT: source, sourceKind: tc.kind, BaseRaw: b, Align: map[int]struct{}{0: {}}}
			if tc.disk {
				v.rawVTT = ""
				if err := os.WriteFile(filepath.Join(filepath.Dir(v.Path), v.VideoID+".captions.en.src.vtt"), []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var raw []json.RawMessage
			if err := json.Unmarshal(b, &raw); err != nil {
				t.Fatal(err)
			}
			got := v.recoverRolling(raw, censor.Options{Enabled: true})
			if (got[0] != nil) != tc.want {
				t.Fatalf("unexpected recovery: %s", got[0])
			}
			if tc.want {
				var cue censor.RichCue
				if json.Unmarshal(got[0], &cue) != nil || cue.Start != 1 || cue.End != 2 || len(cue.Words) != 2 || cue.Text != "hello world" {
					t.Fatalf("%s", got[0])
				}
			}
		})
	}
}
