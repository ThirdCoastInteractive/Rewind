package main

import (
	"context"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
)

func effectiveWhisperDevice(ctx context.Context, promptVersion string) string {
	return transcription.EffectiveDevice(
		promptVersion,
		runtimecfg.Env(ctx, "WHISPER_DEVICE"),
		runtimecfg.Env(ctx, "WHISPER_INGEST_DEVICE"),
	)
}
