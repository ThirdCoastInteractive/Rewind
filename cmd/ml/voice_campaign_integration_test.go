//go:build integration

package main

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/voicematch"
)

func TestVoiceCampaignPlansOnlyNecessaryStagesAndSkipsCurrentZeroMatches(t *testing.T) {
	ctx := voiceCampaignContext(context.Background())
	const dsn = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "voice_campaign_plan_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+ident+" CASCADE") }()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	var ext string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname),','),'') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&ext); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + ext + ",public"
	cfg.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	goose.SetTableName(schema + ".goose_db_version")
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	actor, video, person, profile, reference := id(), id(), id(), id(), id()
	path := filepath.Join(t.TempDir(), "media.mp4")
	if err = os.WriteFile(path, []byte("disposable media identity fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$2,'fixture',true)`, actor, actor.String())
	exec(`INSERT INTO videos(id,src,archived_by,video_path,title) VALUES($1,$2,$3,$4,'Fixture')`, video, video.String(), actor, path)
	spec, complete, err := planVoiceCampaign(ctx, dbc, video, "")
	if err != nil || complete || spec.Kind != "audio_events" {
		t.Fatalf("missing audio plan=%+v complete=%v err=%v", spec, complete, err)
	}
	source := spec.InputHash
	exec(`INSERT INTO audio_event_sets(video_id,source_fingerprint,model_digest,config_hash,status,coverage,config_version) VALUES($1,$2,'yamnet',$3,'succeeded','{}',$4)`, video, source, audioevents.ConfigHash(), audioevents.ConfigVersion)
	spec, complete, err = planVoiceCampaign(ctx, dbc, video, "")
	if err != nil || complete || spec.Kind != "diarize" || !strings.HasPrefix(spec.InputHash, source+":") {
		t.Fatalf("missing speakers plan=%+v complete=%v err=%v", spec, complete, err)
	}
	turns := []byte(`[{"start":0,"end":13,"speaker":"speaker_0"}]`)
	_, hash, err := validatedStoredTurns(turns)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO speaker_turns(video_id,model,fingerprint,turns,source,source_fingerprint,turn_hash) VALUES($1,'nemotron-3','weights',$2,'diarized',$3,$4)`, video, turns, source, hash)
	exec(`INSERT INTO people(id,name) VALUES($1,'Host')`, person)
	exec(`INSERT INTO video_speaker_identities(video_id,source_fingerprint,turn_hash,speaker,actor_id,person_id) VALUES($1,$2,$3,'speaker_0',$4,$5)`, video, source, hash, actor, person)
	exec(`INSERT INTO voice_profiles(id,tenant_id,person_id,eligibility,actor_id) VALUES($1,'00000000-0000-0000-0000-000000000000',$2,'public_figure',$3)`, profile, person, actor)
	exec(`INSERT INTO voice_profile_references(id,profile_id,video_id,source_fingerprint,turn_hash,speaker,actor_id) VALUES($1,$2,$3,$4,$5,'speaker_0',$6)`, reference, profile, video, source, hash, actor)
	spec, complete, err = planVoiceCampaign(ctx, dbc, video, "")
	if err != nil || complete || spec.Kind != "voice_match" || spec.InputHash != source+":"+hash {
		t.Fatalf("voice plan=%+v complete=%v err=%v", spec, complete, err)
	}
	job := id()
	exec(`INSERT INTO ml_jobs(id,video_id,kind,status,input_hash,model_digest,prompt_version) VALUES($1,$2,'voice_match','succeeded',$3,'resemblyzer',$4)`, job, video, spec.InputHash, voicematch.PromptVersion)
	// No voice_auto_matches row: a successful zero-match comparison is still current.
	spec, complete, err = planVoiceCampaign(ctx, dbc, video, "")
	if err != nil || !complete {
		t.Fatalf("successful zero-match comparison requeued: %+v %v %v", spec, complete, err)
	}
	gallery, _, err := voiceCampaignGallery(ctx, dbc, video)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE ml_jobs SET checkpoint=jsonb_build_object('voice_campaign_gallery',$2::text) WHERE id=$1`, job, gallery)
	exec(`INSERT INTO voice_reference_embeddings(reference_id,model_fingerprint,embedding_index,vector_json,sample_count,speech_seconds) VALUES($1,'resemblyzer-v1',0,'[1,0]',3,13)`, reference)
	spec, complete, err = planVoiceCampaign(ctx, dbc, video, "")
	if err != nil || complete || spec.Kind != "voice_match" {
		t.Fatalf("gallery change ignored: %+v %v %v", spec, complete, err)
	}
	var jobs int
	if err = dbc.QueryRow(ctx, `SELECT count(*) FROM ml_jobs`).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("planner mutated queue: %d %v", jobs, err)
	}
}
