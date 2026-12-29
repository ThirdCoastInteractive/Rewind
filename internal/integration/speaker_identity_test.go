//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestSpeakerIdentityIsScopedToCurrentDiarizationAndTenant(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{
		DatabaseDSN:     "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable",
		DatabaseRetries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	tenantA := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	tenantB := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	creator := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	otherCreator := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	pageSlug := "speaker-" + uuid.NewString()
	otherTenantPageSlug := "other-tenant-speaker-" + uuid.NewString()
	actorName := "speaker-test-" + uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, actorName); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,tenant_id) VALUES($1,$2,$3,'speaker identity fixture',$4)`, video, video.String(), user, tenantA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO creators(id,name) VALUES($1,'identity fixture'),($2,'other identity fixture')", creator, otherCreator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO wiki_pages(tenant_id,tree,slug,title,creator_id) VALUES($1,'creator',$2,'same tenant',$3),($4,'creator',$5,'other tenant',$3)`, tenantA, pageSlug, creator, tenantB, otherTenantPageSlug); err != nil {
		t.Fatal(err)
	}
	turns := []byte(`[{"start":0,"end":2,"speaker":"speaker_0"},{"start":1,"end":3,"speaker":"speaker_1"}]`)
	if _, err := pool.Exec(ctx, `INSERT INTO speaker_turns(video_id,model,fingerprint,turns,source,source_fingerprint,turn_hash)
		VALUES($1,'fixture','fixture',$2,'diarized','media-a','turns-a')`, video, turns); err != nil {
		t.Fatal(err)
	}

	state, err := speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-a", Speaker: "speaker_0",
		DisplayName: "Confirmed Speaker", CreatorID: creator, ActorID: user,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Label("speaker_0"); got.DisplayName != "Confirmed Speaker" || got.CreatorID != creator.String() {
		t.Fatalf("saved identity = %#v", got)
	}
	state, err = speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-a", Speaker: "speaker_0", ActorID: user,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := state.Identities["speaker_0"]; ok {
		t.Fatal("cleared identity remained effective")
	}
	var clearActor pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT actor_id FROM video_speaker_identities WHERE video_id=$1 AND speaker='speaker_0'`, video).Scan(&clearActor); err != nil || clearActor != user {
		t.Fatalf("clear audit actor = %s, err=%v", clearActor.String(), err)
	}
	state, err = speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-a", Speaker: "speaker_0",
		DisplayName: "Confirmed Speaker", CreatorID: creator, ActorID: user,
	})
	if err != nil {
		t.Fatal(err)
	}
	if speakers := speakeridentity.SpeakersInRange(state.Turns, 1.5, 2.5); len(speakers) != 2 {
		t.Fatalf("overlapping turns lost a candidate: %#v", speakers)
	}
	otherVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,tenant_id) VALUES($1,$2,$3,'other speaker fixture',$4)`, otherVideo, otherVideo.String(), user, tenantA); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO speaker_turns(video_id,model,fingerprint,turns,source,source_fingerprint,turn_hash)
		VALUES($1,'fixture','fixture',$2,'diarized','media-a','turns-a')`, otherVideo, turns); err != nil {
		t.Fatal(err)
	}
	otherState, err := speakeridentity.Load(ctx, dbc.Queries(ctx), otherVideo)
	if err != nil || len(otherState.Identities) != 0 {
		t.Fatalf("identity leaked across videos: identities=%#v err=%v", otherState.Identities, err)
	}

	if _, err := dbc.Pool.Exec(ctx, `UPDATE speaker_turns SET turn_hash='turns-b',turns=$2 WHERE video_id=$1`, video,
		[]byte(`[{"start":0,"end":2,"speaker":"speaker_1"}]`)); err != nil {
		t.Fatal(err)
	}
	state, err = speakeridentity.Load(ctx, dbc.Queries(ctx), video)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := state.Identities["speaker_0"]; ok {
		t.Fatal("identity remained effective after the diarization hash changed")
	}
	if _, err := speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-a", Speaker: "speaker_0",
		DisplayName: "Forged", ActorID: user,
	}); !errors.Is(err, speakeridentity.ErrStale) {
		t.Fatalf("saving an old turn hash returned %v, want ErrStale", err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE speaker_turns SET source_fingerprint='media-b' WHERE video_id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-b", Speaker: "speaker_1",
		DisplayName: "Forged", ActorID: user,
	}); !errors.Is(err, speakeridentity.ErrStale) {
		t.Fatalf("saving an old source fingerprint returned %v, want ErrStale", err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE speaker_turns SET source_fingerprint='media-a' WHERE video_id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-b", Speaker: "speaker_0",
		DisplayName: "Forged", ActorID: user,
	}); !errors.Is(err, speakeridentity.ErrInvalidSpeaker) {
		t.Fatalf("saving a forged label returned %v, want ErrInvalidSpeaker", err)
	}
	if _, err := speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-b", Speaker: "speaker_1",
		WikiTree: "creator", WikiSlug: otherTenantPageSlug, ActorID: user,
	}); !errors.Is(err, speakeridentity.ErrInvalidReference) {
		t.Fatalf("linking a cross-tenant wiki page returned %v, want ErrInvalidReference", err)
	}
	if _, err := speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-b", Speaker: "speaker_1",
		CreatorID: otherCreator, WikiTree: "creator", WikiSlug: pageSlug, ActorID: user,
	}); !errors.Is(err, speakeridentity.ErrInvalidReference) {
		t.Fatalf("linking an unrelated creator and page returned %v, want ErrInvalidReference", err)
	}
	state, err = speakeridentity.Save(ctx, dbc, speakeridentity.SaveInput{
		VideoID: video, SourceFingerprint: "media-a", TurnHash: "turns-b", Speaker: "speaker_1",
		CreatorID: creator, WikiTree: "creator", WikiSlug: pageSlug, ActorID: user,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Label("speaker_1"); got.CreatorID != creator.String() || got.WikiURL == "" {
		t.Fatalf("linked creator/wiki identity = %#v", got)
	}
}
