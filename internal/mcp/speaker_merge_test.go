package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestMergeSpeakerDryRunDoesNotSave(t *testing.T) {
	ctx := dryRunWriteCtx()
	if _, _, err := mergeSpeakers(nil)(context.Background(), nil, &mergeSpeakerArgs{
		VideoID: dryRunVideoID, From: "speaker_3", Into: "speaker_4", DryRun: true,
	}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err := mergeSpeakers(nil)(read, nil, &mergeSpeakerArgs{
		VideoID: dryRunVideoID, From: "speaker_3", Into: "speaker_4", DryRun: true,
	}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}

	person, err := parseUUID("33333333-3333-3333-3333-333333333333")
	if err != nil {
		t.Fatal(err)
	}
	creator, err := parseUUID("44444444-4444-4444-4444-444444444444")
	if err != nil {
		t.Fatal(err)
	}
	loaded := speakerMergeLoaded{
		SourceFingerprint: "fp",
		TurnHash:          "hash",
		Turns: []analysistimeline.Turn{
			{Start: 0, End: 2, Speaker: "speaker_3"},
			{Start: 1, End: 3, Speaker: "speaker_4"},
		},
		Tags: map[string]speakerMergeTag{
			"speaker_3": {DisplayName: "Devan Costa", PersonID: person, WikiTree: "creator", WikiSlug: "from-wiki"},
			"speaker_4": {DisplayName: "Devan Costa", CreatorID: creator, WikiTree: "creator", WikiSlug: "devan"},
		},
	}
	saves := 0
	var saved []speakeridentity.SaveInput
	fn := runMergeSpeakers(nil,
		func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) {
			return &db.Video{}, nil
		},
		func(context.Context, *db.Queries, pgtype.UUID) (speakerMergeLoaded, error) {
			return loaded, nil
		},
		func(_ context.Context, in speakeridentity.SaveInput) (speakeridentity.State, error) {
			saves++
			saved = append(saved, in)
			return speakeridentity.State{}, nil
		},
	)
	res, _, err := fn(ctx, nil, &mergeSpeakerArgs{VideoID: dryRunVideoID, From: "speaker_3", Into: "speaker_4", DryRun: true})
	if err != nil || saves != 0 {
		t.Fatalf("dry_run err=%v saves=%d", err, saves)
	}
	got := assertWould(t, res, wouldMerge)
	if got["from"] != "speaker_3" || got["into"] != "speaker_4" || got["person_moved"] != true || got["video_id"] != dryRunVideoID {
		t.Fatalf("%v", got)
	}

	res, _, err = fn(ctx, nil, &mergeSpeakerArgs{VideoID: dryRunVideoID, From: "speaker_3", Into: "speaker_4"})
	if err != nil || saves != 2 {
		t.Fatalf("write err=%v saves=%d", err, saves)
	}
	if toolObject(t, res)["dry_run"] == true || toolObject(t, res)["person_moved"] != true {
		t.Fatalf("body %v", toolObject(t, res))
	}
	if saved[0].Speaker != "speaker_4" || saved[0].DisplayName != "Devan Costa" || uuidString(saved[0].PersonID) != uuidString(person) {
		t.Fatalf("into save %+v", saved[0])
	}
	if uuidString(saved[0].CreatorID) != uuidString(creator) || saved[0].WikiTree != "creator" || saved[0].WikiSlug != "devan" {
		t.Fatalf("into links were not kept %+v", saved[0])
	}
	if saved[1].Speaker != "speaker_3" || saved[1].DisplayName != "" || saved[1].PersonID.Valid || saved[1].CreatorID.Valid || saved[1].WikiSlug != "" || saved[1].WikiTree != "" {
		t.Fatalf("from label was not cleared %+v", saved[1])
	}
	if saved[0].SourceFingerprint != "fp" || saved[0].TurnHash != "hash" || !saved[0].ActorID.Valid || saved[1].VideoID != saved[0].VideoID {
		t.Fatalf("save scope %+v %+v", saved[0], saved[1])
	}
}

func TestMergeSpeakerUnknownWritesNothing(t *testing.T) {
	ctx := dryRunWriteCtx()
	saves := 0
	save := func(context.Context, speakeridentity.SaveInput) (speakeridentity.State, error) {
		saves++
		return speakeridentity.State{}, nil
	}
	if _, _, err := runMergeSpeakers(nil,
		func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) {
			return nil, pgx.ErrNoRows
		},
		func(context.Context, *db.Queries, pgtype.UUID) (speakerMergeLoaded, error) {
			t.Fatal("load ran for a missing video")
			return speakerMergeLoaded{}, nil
		},
		save,
	)(ctx, nil, &mergeSpeakerArgs{VideoID: dryRunVideoID, From: "speaker_3", Into: "speaker_4"}); err == nil || err.Error() != "not found" || saves != 0 {
		t.Fatalf("missing video err=%v saves=%d", err, saves)
	}

	loaded := speakerMergeLoaded{
		SourceFingerprint: "fp",
		TurnHash:          "hash",
		Turns:             []analysistimeline.Turn{{Start: 0, End: 1, Speaker: "speaker_3"}},
	}
	fn := runMergeSpeakers(nil,
		func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) { return &db.Video{}, nil },
		func(context.Context, *db.Queries, pgtype.UUID) (speakerMergeLoaded, error) { return loaded, nil },
		save,
	)
	if _, _, err := fn(ctx, nil, &mergeSpeakerArgs{VideoID: dryRunVideoID, From: "speaker_3", Into: "speaker_9", DryRun: true}); err == nil || !strings.Contains(err.Error(), "unknown speaker") || saves != 0 {
		t.Fatalf("unknown speaker err=%v saves=%d", err, saves)
	}
	if _, _, err := fn(ctx, nil, &mergeSpeakerArgs{VideoID: dryRunVideoID, From: "speaker_3", Into: "speaker_3"}); err == nil || !strings.Contains(err.Error(), "same speaker") || saves != 0 {
		t.Fatalf("same id err=%v saves=%d", err, saves)
	}
	if _, _, err := fn(ctx, nil, &mergeSpeakerArgs{VideoID: dryRunVideoID, From: "Speaker_3", Into: "speaker_3", DryRun: true}); err == nil || !strings.Contains(err.Error(), "same speaker") || saves != 0 {
		t.Fatalf("same id folded err=%v saves=%d", err, saves)
	}
}

func TestMergeSpeakerStaysOffLiveAllowlist(t *testing.T) {
	if _, listed := liveMCPToolAllowlist()["merge_speakers"]; listed {
		t.Fatal("merge_speakers is on the Live allowlist")
	}
	srv := newServer(nil)
	registerMergeSpeakerTools(srv, nil)
	names := listedToolDescriptions(t, srv)
	desc, ok := names["merge_speakers"]
	if !ok || !strings.Contains(desc, "mcp:write") || !strings.Contains(desc, "dry_run") || !strings.Contains(desc, "would_merge") {
		t.Fatalf("description %q", desc)
	}
	live := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerMergeSpeakerTools(live, nil)
	live.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	if _, ok := listedToolDescriptions(t, live)["merge_speakers"]; ok {
		t.Fatal("Live catalog exposed merge_speakers")
	}
}
