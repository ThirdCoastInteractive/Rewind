package main

import (
	"context"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestRetrySliceGaps(t *testing.T) {
	plan := transcription.CaptionPlan{Start: 900, End: 1800}
	cfg := whisperConfig{Prompt: "prior text"}
	bad := captions.Cue{Start: 10, End: 16, Text: "I", Words: []captions.Word{{Text: "I", Start: 10, End: 16}}}
	for _, tc := range []string{"recover", "lost flag", "no speech", "error", "still broken", "over budget", "clean"} {
		t.Run(tc, func(t *testing.T) {
			c := bad
			switch tc {
			case "lost flag":
				c.Text = "I fucking agree"
			case "over budget":
				c.End = 320
			case "clean":
				c.Words = []captions.Word{{Text: "I", Start: 10, End: 10.2}}
			}
			calls := 0
			run := func(_ context.Context, p transcription.CaptionPlan, _ string, config whisperConfig, audioStart float64) (*captions.Document, string, error) {
				calls++
				if p.Start != 910 || p.End != 916 || audioStart != 910 || config.Prompt != "" || !config.ResetTextContext || config.Language != "en" {
					t.Fatal("wrong audio or decoder context")
				}
				fresh := captions.Cue{Start: .1, End: 1, Text: "I agree", Words: []captions.Word{{Text: "I", Start: .1, End: .3}, {Text: "agree", Start: .4, End: 1}}}
				switch tc {
				case "error":
					return nil, "", errors.New("unavailable")
				case "no speech":
					return &captions.Document{}, "en", nil
				case "still broken":
					fresh.Words = nil
				}
				return &captions.Document{Cues: []captions.Cue{fresh}}, "en", nil
			}
			got := retrySliceGaps(context.Background(), []captions.Cue{c}, plan, t.TempDir(), cfg, "en", run)
			if tc == "recover" {
				if len(got) != 1 || got[0].Text != "I agree" || got[0].Start != 10.1 || got[0].Words[1].End != 11 {
					t.Fatalf("bad slice clock: %+v", got)
				}
			} else if len(got) != 1 || got[0].Text != c.Text || got[0].Start != 10 {
				t.Fatalf("original lost: %+v", got)
			}
			want := 1
			if tc == "clean" || tc == "over budget" {
				want = 0
			}
			if calls != want {
				t.Fatalf("calls=%d want %d", calls, want)
			}
		})
	}
}
