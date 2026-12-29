package archive

import (
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/db"
)

func TestRuntimeHealthViewListsTextclsSentimentToxicity(t *testing.T) {
	reason := "textcls runtime is down: dial tcp 127.0.0.1:3004: connect: connection refused"
	rows := []*db.MlRuntimeHealth{
		{Kind: "textcls", LastError: reason},
		{Kind: "ollama"},
		{Kind: "vision"},
		{Kind: "diarize"},
		{Kind: "audio_events"},
		{Kind: "whisper"},
		{Kind: "voice_match"},
	}
	view := RuntimeHealthViewFrom(rows, time.Now())
	if len(view.Runtimes) != len(CanonicalRuntimes) {
		t.Fatalf("runtimes=%d want %d", len(view.Runtimes), len(CanonicalRuntimes))
	}
	got := map[string]RuntimeView{}
	for _, rt := range view.Runtimes {
		if rt.Status != "up" && rt.Status != "down" {
			t.Fatalf("%s status=%s", rt.Name, rt.Status)
		}
		got[rt.Name] = rt
	}
	for _, name := range []string{"textcls", "sentiment", "toxicity"} {
		rt, ok := got[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		if rt.Status != "down" || !strings.Contains(rt.LastError, "runtime is down") {
			t.Fatalf("%s = %+v", name, rt)
		}
	}
	if got["ollama"].Status != "up" || got["ollama"].LastError != "" {
		t.Fatalf("ollama = %+v", got["ollama"])
	}
}

func TestRuntimeHealthViewMissingIsDown(t *testing.T) {
	view := RuntimeHealthViewFrom(nil, time.Now())
	for _, rt := range view.Runtimes {
		if rt.Status != "down" || !strings.Contains(rt.LastError, "health not reported") {
			t.Fatalf("%s = %+v", rt.Name, rt)
		}
	}
}

func TestRuntimeHealthViewJobFailureIsUp(t *testing.T) {
	rows := make([]*db.MlRuntimeHealth, 0, len(CanonicalRuntimes))
	for _, name := range CanonicalRuntimes {
		rows = append(rows, &db.MlRuntimeHealth{Kind: name, LastError: "cuda driver mismatch"})
	}
	view := RuntimeHealthViewFrom(rows, time.Now())
	if len(view.Runtimes) != len(CanonicalRuntimes) {
		t.Fatalf("runtimes=%d", len(view.Runtimes))
	}
	for _, rt := range view.Runtimes {
		if rt.Status != "up" || rt.LastError != "" {
			t.Fatalf("%s = %+v", rt.Name, rt)
		}
	}
}

func TestRuntimeJobKinds(t *testing.T) {
	for runtime, want := range map[string][]string{
		"textcls":      {"comment_classify", "speech_tone"},
		"diarize":      {"diarize", "voice_match"},
		"audio_events": {"audio_events"},
		"vision":       {"visual_index", "face_index"},
		"ollama":       {"context_windows", "clip_judgment"},
	} {
		got := runtimeJobKinds(runtime)
		if len(got) != len(want) {
			t.Fatalf("%s kinds=%v want %v", runtime, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s kinds=%v want %v", runtime, got, want)
			}
		}
	}
	if got := runtimeJobKinds("whisper"); len(got) != 0 {
		t.Fatalf("whisper should not park a queue: %v", got)
	}
}
