package transcription

import "testing"

func TestHasMissingWordTiming(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{"empty transcript", `[]`, false},
		{"spoken cue without words", `[{"start":1,"end":2,"text":"hello world"}]`, true},
		{"full valid words", `[{"start":1,"end":2,"text":"hello world","words":[{"w":"hello","start":1,"end":1.4},{"w":"world","start":1.5,"end":2}]}]`, false},
		{"unicode word coverage", `[{"start":1,"end":2,"text":"你好 世界","words":[{"w":"你好","start":1,"end":1.4},{"w":"世界","start":1.5,"end":2}]}]`, false},
		{"word near cue edge", `[{"start":1,"end":2,"text":"hello","words":[{"w":"hello","start":0.8,"end":1.4}]}]`, false},
		{"word far outside cue", `[{"start":10,"end":11,"text":"hello","words":[{"w":"hello","start":0.8,"end":1.4}]}]`, true},
		{"partial word coverage", `[{"start":1,"end":2,"text":"hello world","words":[{"text":"hello","start":1,"end":1.4}]}]`, false},
		{"long single token", `[{"start":1,"end":8,"text":"Um","words":[{"w":"Um","start":1,"end":8}]}]`, false},
		{"music bed", `[{"start":0,"end":10,"text":"[music]","words":[{"text":"[music]","start":0,"end":10}]}]`, false},
		{"unspoken cue", `[{"start":1,"end":2,"text":"   "}]`, false},
		{"silence placeholder", `[{"start":1,"end":2,"text":"[no audio]"}]`, false},
		{"no transcript data", `null`, true},
		{"invalid json", `{`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HasMissingWordTiming([]byte(tt.raw)); got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

func TestBackfillSelectionAndLegacyPlayableBounds(t *testing.T) {
	valid := []byte(`[{"start":1,"end":2,"text":"hello","words":[{"w":"hello","start":1,"end":2}]}]`)
	if NeedsWordTimingBackfill(true, valid) {
		t.Fatal("valid timed transcript selected")
	}
	if !NeedsWordTimingBackfill(false, nil) {
		t.Fatal("video without a transcript was skipped")
	}
	path := "archive/video.mp4"
	duration := int32(120)
	if !playableVideoBounds(nil, &duration, &path, false) {
		t.Fatal("closed legacy video with known path and duration was blocked")
	}
	if playableVideoBounds(nil, &duration, &path, true) {
		t.Fatal("open ingest was treated as ready without a playable bound")
	}
	if playableVideoBounds(nil, nil, &path, false) {
		t.Fatal("unknown closed video bounds were treated as ready")
	}
}
