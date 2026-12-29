package main

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/voicecampaign"
)

func TestVoiceCampaignContextSuppressesUnrelatedFollowOns(t *testing.T) {
	base := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"ml.paused": true, "diarize.model": "off", "audio_events.model": "off", "ml.context_model": "original"})
	before := runtimecfg.Bool(base, "ml.paused")
	scoped := voiceCampaignContext(base)
	if !voicecampaign.Scoped(scoped) || runtimecfg.Bool(scoped, "ml.paused") != before || runtimecfg.String(scoped, "ml.context_model") != "original" {
		t.Fatal("scope changed global controls or unrelated model")
	}
	if !diarizeEnabled(scoped) || !audioEventsEnabled(scoped) {
		t.Fatal("explicit chain disabled its own prerequisite")
	}
	if err := enqueueEnrichedContext(scoped, nil, pgtype.UUID{Valid: true}); err != nil {
		t.Fatal(err)
	}
	if err := queueVoiceMatch(scoped, nil, pgtype.UUID{Valid: true}, "source", "turns"); err != nil {
		t.Fatal(err)
	}
	if runtimecfg.String(base, "diarize.model") != "off" || voicecampaign.Scoped(base) {
		t.Fatal("scope leaked into ordinary work")
	}
}
