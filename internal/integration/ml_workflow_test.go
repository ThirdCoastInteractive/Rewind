//go:build integration

package integration

import (
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"slices"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
)

func TestMLWorkflowDependenciesDoNotConsumeAttempts(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO runtime_settings(key,value) VALUES('diarize.model','"nemotron-3"') ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`)
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'workflow fixture','file','/fixture.mp4',3600)", video, video.String(), user)
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage) VALUES($1,'en','vtt','conversation',to_tsvector('conversation'),'','[{"start":0,"end":600,"text":"conversation"}]','[[0,600]]')`, video)
	exec("INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'diarize','queued','source')", video)
	var diarizeID pgtype.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM ml_jobs WHERE video_id=$1 AND kind='diarize'", video).Scan(&diarizeID); err != nil {
		t.Fatal(err)
	}
	blocked := func(kind, reason string) {
		t.Helper()
		_, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "workflow-test", Kinds: []string{kind}, SlotLimit: 1})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("%s claimed before prerequisite: %v", kind, err)
		}
		var got string
		if err := tx.QueryRow(ctx, "SELECT rewind_ml_dependency_reason(video_id,kind,input_hash) FROM ml_jobs WHERE video_id=$1 AND kind=$2", video, kind).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != reason {
			t.Fatalf("wait reason %q want %q", got, reason)
		}
		var consumed int
		if err := tx.QueryRow(ctx, "SELECT sum(attempts+attempt_cap_count+failure_count) FROM ml_jobs WHERE video_id=$1 AND kind=$2", video, kind).Scan(&consumed); err != nil {
			t.Fatal(err)
		}
		if consumed != 0 {
			t.Fatalf("dependency wait consumed %d attempts", consumed)
		}
	}
	// Audio events and diarization are independent. Downstream jobs still
	// wait for required inputs without spending attempts.
	exec("INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'audio_events','processing','source')", video)
	diarized, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: diarizeID, WorkerID: "workflow-test"})
	if err != nil {
		t.Fatal(err)
	}
	if diarized.Attempts != 1 || diarized.AttemptCapCount != 1 {
		t.Fatalf("first actual claim %+v", diarized)
	}
	exec("INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'voice_match','queued','source:turn-hash'),($1,'context_windows','queued','')", video)
	blocked("voice_match", "dependency:diarize")
	blocked("context_windows", "dependency:audio_events")
	exec(`INSERT INTO audio_event_sets(video_id,source_fingerprint,model_digest,config_hash,status,coverage,config_version)
		VALUES($1,'source','yamnet','fixture','succeeded','{"start_ts":0,"end_ts":3600}','yamnet-events-v2')`, video)
	exec("UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND kind='audio_events'", video)
	blocked("context_windows", "dependency:diarize")
	exec("UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND kind='diarize'", video)
	exec("INSERT INTO speaker_turns(video_id,model,fingerprint,turns,source,source_fingerprint,turn_hash) VALUES($1,'nemotron-3','model','[]','audio','source','turn-hash')", video)
	voice, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "workflow-test", Kinds: []string{"voice_match"}, SlotLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if voice.Kind != "voice_match" {
		t.Fatal(voice.Kind)
	}
	blocked("context_windows", "dependency:transcribe")
	exec("UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND kind='voice_match'", video)
	blocked("context_windows", "dependency:transcribe")
	exec("UPDATE video_transcripts SET coverage='[[0,1800],[1800,3600]]' WHERE video_id=$1", video)
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "workflow-test", Kinds: []string{"context_windows"}, SlotLimit: 1}); err != nil {
		t.Fatal(err)
	}
	// Stale voice generations do not hold the current workflow forever.
	exec("UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND kind='context_windows'", video)
	exec("INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'voice_match','queued','old-source:old-turns')", video)
	var ready bool
	if err := tx.QueryRow(ctx, "SELECT rewind_ml_dependencies_ready($1,'context_windows','')", video).Scan(&ready); err != nil || !ready {
		t.Fatalf("stale voice row blocked context: %v, %v", ready, err)
	}
	stale, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "stale-test", Kinds: []string{"voice_match"}, SlotLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if stale.InputHash != "old-source:old-turns" {
		t.Fatal(stale.InputHash)
	}
	exec("UPDATE ml_jobs SET status='superseded' WHERE id=$1", stale.ID)
	// An old source diarize job can be claimed solely to fail its handler's source fence.
	exec("INSERT INTO ml_jobs(video_id,kind,status,input_hash,created_at) VALUES($1,'diarize','queued','old-source',now()-interval '1 day')", video)
	stale, err = q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "stale-test", Kinds: []string{"diarize"}, SlotLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE ml_jobs SET status='superseded' WHERE id=$1", stale.ID)
	// Legacy end timestamps cannot pretend that a mostly missing transcript is complete.
	exec(`UPDATE video_transcripts SET coverage=NULL,cues='[{"start":3500,"end":3600,"text":"one final cue"}]' WHERE video_id=$1`, video)
	if err := tx.QueryRow(ctx, "SELECT analysis_ready FROM video_transcripts WHERE video_id=$1", video).Scan(&ready); err != nil || ready {
		t.Fatalf("last cue incorrectly completed legacy transcript: %v, %v", ready, err)
	}
	exec(`UPDATE video_transcripts SET cues='[{"start":0,"end":1800,"text":"conversation"},{"start":1700,"end":3500,"text":"conversation"}]' WHERE video_id=$1`, video)
	if err := tx.QueryRow(ctx, "SELECT analysis_ready FROM video_transcripts WHERE video_id=$1", video).Scan(&ready); err != nil || !ready {
		t.Fatalf("95 percent cue union not complete: %v, %v", ready, err)
	}
	exec(`INSERT INTO runtime_settings(key,value) VALUES('audio_events.model','"off"') ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`)
	exec(`UPDATE runtime_settings SET value='"off"' WHERE key='diarize.model'`)
	exec("INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'diarize','paused','disabled'),($1,'audio_events','paused','disabled')", video)
	if err := tx.QueryRow(ctx, "SELECT rewind_ml_dependencies_ready($1,'context_windows','')", video).Scan(&ready); err != nil || !ready {
		t.Fatalf("disabled stages blocked context: %v, %v", ready, err)
	}

}

func TestMLQueueRules(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'queue rules','file','/fixture.mp4',3600)", video, video.String(), user)
	checkDependency := func(kind, want string) {
		t.Helper()
		var ready bool
		var reason string
		if err := tx.QueryRow(ctx, "SELECT rewind_ml_dependencies_ready($1,$2,''), rewind_ml_dependency_reason($1,$2,'')", video, kind).Scan(&ready, &reason); err != nil {
			t.Fatal(err)
		}
		if ready != (want == "") || reason != want {
			t.Fatalf("%s ready=%t reason=%q, want %q", kind, ready, reason, want)
		}
	}
	checkDependency("diarize", "")
	checkDependency("voice_match", "dependency:diarize")
	exec("INSERT INTO speaker_turns(video_id,model,fingerprint,turns,source,source_fingerprint,turn_hash) VALUES($1,'example','model','[]','audio','source','turn-hash')", video)
	checkDependency("voice_match", "")
	exec("INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'transcribe','cancelled','source')", video)
	checkDependency("context_windows", "cancelled:transcribe")
	// The UI and operator retry must agree when an audio job already owns the slot.
	var failedID, activeID pgtype.UUID
	if err := tx.QueryRow(ctx, "INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'audio_events','failed','qa-failed') RETURNING id", video).Scan(&failedID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, "INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'audio_events','queued','qa-active') RETURNING id", video).Scan(&activeID); err != nil {
		t.Fatal(err)
	}
	checkRetry := func(want bool) {
		t.Helper()
		row, err := q.GetMLJobCard(ctx, failedID)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(row.AllowedActions, "retry"); got != want {
			t.Fatalf("retry offered=%t want %t", got, want)
		}
		n, err := q.RetryMLJob(ctx, failedID)
		if err != nil || (n == 1) != want {
			t.Fatalf("retry changed %d rows, want allowed %t: %v", n, want, err)
		}
	}
	checkRetry(false)
	var pausedID pgtype.UUID
	if err := tx.QueryRow(ctx, "INSERT INTO ml_jobs(video_id,kind,status,input_hash) VALUES($1,'audio_events','paused','qa-paused') RETURNING id", video).Scan(&pausedID); err != nil {
		t.Fatal(err)
	}
	checkResume := func(want bool) {
		t.Helper()
		row, err := q.GetMLJobCard(ctx, pausedID)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(row.AllowedActions, "resume"); got != want {
			t.Fatalf("resume offered=%t want %t", got, want)
		}
		n, err := q.ResumeMLJob(ctx, pausedID)
		if err != nil || (n == 1) != want {
			t.Fatalf("resume changed %d rows, want %t: %v", n, want, err)
		}
	}
	checkResume(false)
	if _, err := q.CancelMLJob(ctx, activeID); err != nil {
		t.Fatal(err)
	}
	checkResume(true)
	checkRetry(false)
	if _, err := q.CancelMLJob(ctx, pausedID); err != nil {
		t.Fatal(err)
	}
	checkRetry(true)

}
