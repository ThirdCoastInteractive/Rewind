package main

import (
	"context"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
)

func TestEffectiveCaptionDeviceForAllTranscribePaths(t *testing.T) {
	cases := []struct {
		name, prompt, configured, ingest, want string
	}{
		{"short ingest inherits cuda", transcription.CPUPromptVersion, "cuda", "", "cuda"},
		{"ranged ingest inherits cuda", transcription.CPUPromptVersion, "cuda", "", "cuda"},
		{"legacy ingest explicit cpu", transcription.CPUPromptVersion, "cuda", "cpu", "cpu"},
		{"live uses configured device", "asr-v1", "cuda", "cpu", "cuda"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			snapshot := runtimecfg.Snapshot{"whisper.device": tt.configured}
			if tt.ingest != "" {
				snapshot["whisper.ingest_device"] = tt.ingest
			}
			ctx := runtimecfg.WithSnapshot(context.Background(), snapshot)
			if got := effectiveWhisperDevice(ctx, tt.prompt); got != tt.want {
				t.Fatalf("effectiveWhisperDevice = %q, want %q", got, tt.want)
			}
		})
	}
}
