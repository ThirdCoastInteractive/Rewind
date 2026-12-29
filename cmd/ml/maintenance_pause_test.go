package main

import (
	"context"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestPausedMaintenanceDoesNotEnqueueDependencies(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"ml.paused": true, "audio_events.model": "yamnet", "diarize.model": "nemotron-3", "diarize.backfill": true})
	for name, run := range map[string]func(context.Context, *db.DatabaseConnection) error{
		"live analysis": recoverLiveAnalysis,
		"sound demand":  enqueueAudioEventsBackfill, "speaker demand": enqueueSpeakerDependenciesWithoutEvents, "speaker backfill": enqueueDiarizeBackfill, "context demand": enqueueDemandContext, "open speech tone": enqueueOpenSpeechTone,
	} {
		t.Run(name, func(t *testing.T) {
			if err := run(ctx, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
