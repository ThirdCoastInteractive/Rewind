//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	dblanguage "thirdcoast.systems/rewind/pkg/utils/language"
)

func TestAnalysisAudioDemandScopeAndPaging(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	createVideo := func(active, recent, archived bool) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		var path any
		if archived {
			path = "/fixture.mp4"
		}
		if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path,created_at) VALUES($1,$2,$3,'demand fixture','file',$4,CASE WHEN $5 THEN now() ELSE now()-interval '1 year' END)", id, id.String(), user, path, recent); err != nil {
			t.Fatal(err)
		}
		if active {
			if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(video_id,kind,status,priority) VALUES($1,'context_windows','queued',100)", id); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	activeJobVideo := createVideo(true, false, true)
	for i := 1; i < 59; i++ {
		createVideo(true, false, true)
	}
	recent := createVideo(false, true, true)
	cold := createVideo(false, false, true)
	missing := createVideo(true, false, false)
	complete := createVideo(false, false, true)
	if _, err := tx.Exec(ctx, "INSERT INTO context_window_sets(video_id,transcript_hash,model_digest,prompt_version,status,updated_at) VALUES($1,'','context','fixture','succeeded',now()-interval '30 days')", cold); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO context_windows(video_id,start_ts,end_ts,title,created_by,created_at,updated_at) VALUES($1,0,1,'old context',$2,now()-interval '30 days',now()-interval '30 days')", cold, user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO playback_positions(user_id,video_id,updated_at) VALUES($1,$2,now()-interval '30 days')", user, cold); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO clips(video_id,start_ts,end_ts,duration,created_by,updated_at) VALUES($1,0,1,1,$2,now()-interval '30 days')", cold, user); err != nil {
		t.Fatal(err)
	}
	recentPlayback := createVideo(false, false, true)
	if _, err := tx.Exec(ctx, "INSERT INTO playback_positions(user_id,video_id,updated_at) VALUES($1,$2,now())", user, recentPlayback); err != nil {
		t.Fatal(err)
	}
	recentClip := createVideo(false, false, true)
	if _, err := tx.Exec(ctx, "INSERT INTO clips(video_id,start_ts,end_ts,duration,created_by,updated_at) VALUES($1,0,1,1,$2,now())", recentClip, user); err != nil {
		t.Fatal(err)
	}
	paused := createVideo(false, false, true)
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(video_id,kind,status,priority,retry_at) VALUES($1,'context_windows','paused',100,now())", paused); err != nil {
		t.Fatal(err)
	}
	cancelled := createVideo(false, false, true)
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(video_id,kind,status,priority,retry_at) VALUES($1,'context_windows','cancelled',100,now())", cancelled); err != nil {
		t.Fatal(err)
	}
	futureRetry := createVideo(false, false, true)
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(video_id,kind,status,priority,retry_at) VALUES($1,'context_windows','queued',100,now()+interval '1 hour')", futureRetry); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpsertAudioEventSet(ctx, &db.UpsertAudioEventSetParams{VideoID: complete, SourceFingerprint: "fixture", ModelDigest: "yamnet-fixture", ConfigHash: "config-fixture", Status: "succeeded", Coverage: []byte(`{"start_ts":0,"end_ts":1}`)}); err != nil {
		t.Fatal(err)
	}
	completed, err := q.AudioEventSetSucceeded(ctx, &db.AudioEventSetSucceededParams{
		VideoID: complete, SourceFingerprint: "fixture", ModelDigest: "yamnet-fixture", ConfigHash: "config-fixture",
	})
	if err != nil || !completed {
		t.Fatalf("exact completed source/model/config was not reusable: done=%v err=%v", completed, err)
	}
	changedSource, err := q.AudioEventSetSucceeded(ctx, &db.AudioEventSetSucceededParams{
		VideoID: complete, SourceFingerprint: "changed-source", ModelDigest: "yamnet-fixture", ConfigHash: "config-fixture",
	})
	if err != nil || changedSource {
		t.Fatalf("different media source must remain eligible: done=%v err=%v", changedSource, err)
	}
	changedModel, err := q.AudioEventSetSucceeded(ctx, &db.AudioEventSetSucceededParams{
		VideoID: complete, SourceFingerprint: "fixture", ModelDigest: "different-model", ConfigHash: "config-fixture",
	})
	if err != nil || changedModel {
		t.Fatalf("different model must remain eligible: done=%v err=%v", changedModel, err)
	}
	changedConfig, err := q.AudioEventSetSucceeded(ctx, &db.AudioEventSetSucceededParams{
		VideoID: complete, SourceFingerprint: "fixture", ModelDigest: "yamnet-fixture", ConfigHash: "different-config",
	})
	if err != nil || changedConfig {
		t.Fatalf("different config must remain eligible: done=%v err=%v", changedConfig, err)
	}
	params := &db.ListVideosForAudioEventDemandParams{RowLimit: 50}
	first, err := q.ListVideosForAudioEventDemand(ctx, params)
	if err != nil || len(first) != 50 {
		t.Fatalf("first bounded page: count=%d err=%v", len(first), err)
	}
	params.AfterVideoID = first[len(first)-1]
	second, err := q.ListVideosForAudioEventDemand(ctx, params)
	if err != nil || len(second) != 13 {
		t.Fatalf("second page must reach all active videos: count=%d err=%v", len(second), err)
	}
	seen := map[pgtype.UUID]bool{}
	for _, id := range append(first, second...) {
		if seen[id] || id == cold || id == missing || id == complete || id == paused || id == cancelled {
			t.Fatalf("unexpected or repeated demand video %s", id.String())
		}
		seen[id] = true
	}
	if !seen[recent] || !seen[recentPlayback] || !seen[recentClip] || !seen[futureRetry] {
		t.Fatal("new files, recent activity, and requested work awaiting retry must be selected")
	}
	if _, err := tx.Exec(ctx, "INSERT INTO ml_runtime_health(kind,failures,last_error,retry_at) VALUES('context_windows',1,'fixture cooldown',now()+interval '1 hour')"); err != nil {
		t.Fatal(err)
	}
	duringCooldown, err := q.ListVideosForAudioEventDemand(ctx, &db.ListVideosForAudioEventDemandParams{RowLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	cooldownSeen := map[pgtype.UUID]bool{}
	for _, id := range duringCooldown {
		cooldownSeen[id] = true
	}
	if !cooldownSeen[activeJobVideo] || !cooldownSeen[futureRetry] {
		t.Fatal("requested audio prerequisites must be prepared while the downstream context runtime cools down or awaits retry")
	}

	all, err := q.ListVideosForAudioEventBackfill(ctx, &db.ListVideosForAudioEventBackfillParams{ModelDigest: "yamnet-fixture", ConfigHash: "config-fixture", RowLimit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range all {
		if id == cold {
			return
		}
	}
	t.Fatal("explicit archive backfill must include the cold archived video")
}

func TestAnalysisInputIdentityAndExactRequeue(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'analysis fixture','video','/fixture.mp4',120)", video, video.String(), user); err != nil {
		t.Fatal(err)
	}

	job := &db.EnqueueMLJobParams{VideoID: video, Kind: "context_windows", Priority: 100, TranscriptHash: "transcript", ModelDigest: "model-a", PromptVersion: "context-v6-timeline", InputHash: "evidence-a"}
	for i := 0; i < 2; i++ {
		if err := q.EnqueueMLJob(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	job.InputHash = "evidence-b"
	if err := q.EnqueueMLJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	job.ModelDigest = "model-b"
	if err := q.EnqueueMLJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	var jobs int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM ml_jobs WHERE video_id=$1", video).Scan(&jobs); err != nil || jobs != 3 {
		t.Fatalf("distinct evidence and models must survive deduplication: jobs=%d err=%v", jobs, err)
	}
	if _, err := tx.Exec(ctx, "UPDATE ml_jobs SET status='failed' WHERE video_id=$1", video); err != nil {
		t.Fatal(err)
	}
	if err := q.RequeueMLJob(ctx, &db.RequeueMLJobParams{VideoID: video, Kind: job.Kind, TranscriptHash: job.TranscriptHash, InputHash: "evidence-b", ModelDigest: "model-a", PromptVersion: job.PromptVersion}); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND status='queued'", video).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("exact requeue revived obsolete evidence/model jobs: queued=%d err=%v", queued, err)
	}

	setArgs := &db.CreateContextWindowSetParams{VideoID: video, TranscriptHash: "transcript", ModelDigest: "model-a", PromptVersion: job.PromptVersion, InputHash: "evidence-a", Status: "processing", Metrics: []byte(`{}`)}
	first, err := q.CreateContextWindowSet(ctx, setArgs)
	if err != nil {
		t.Fatal(err)
	}
	again, err := q.CreateContextWindowSet(ctx, setArgs)
	if err != nil || again.ID != first.ID {
		t.Fatalf("same context input did not reuse its set: %v", err)
	}
	setArgs.InputHash = "evidence-b"
	enriched, err := q.CreateContextWindowSet(ctx, setArgs)
	if err != nil || enriched.ID == first.ID {
		t.Fatalf("new audio evidence did not create a new context set: %v", err)
	}

	// Existing range transcription must still target a valid conflict index.
	transcribe := &db.EnqueueTranscriptionParams{VideoID: video, RequestKey: "full"}
	asr, err := q.EnqueueTranscription(ctx, transcribe)
	if err != nil {
		t.Fatal(err)
	}
	asrAgain, err := q.EnqueueTranscription(ctx, transcribe)
	if err != nil || asrAgain.ID != asr.ID {
		t.Fatalf("transcription conflict compatibility failed: %v", err)
	}
	for _, kind := range []string{"audio_events", "clip_judgment"} {
		job.Kind = kind
		if err := q.EnqueueMLJob(ctx, job); err != nil {
			t.Fatalf("new job kind %s rejected: %v", kind, err)
		}
	}

	// A completed event set with zero detections is still reusable evidence.
	audioSet, err := q.UpsertAudioEventSet(ctx, &db.UpsertAudioEventSetParams{
		VideoID: video, SourceFingerprint: "media", ModelDigest: "yamnet-digest", ConfigHash: "events-v1",
		Status: "succeeded", Coverage: []byte(`{"start_ts":0,"end_ts":120}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	events, err := q.ListMediaEventsForSet(ctx, audioSet)
	if err != nil || len(events) != 0 {
		t.Fatalf("empty successful event set was not preserved: %v", err)
	}

	window := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if err := q.UpsertVideoTranscript(ctx, &db.UpsertVideoTranscriptParams{VideoID: video, Lang: dblanguage.Tag(language.English), Format: "vtt", Text: "Fixture speech.", Raw: "WEBVTT\n", Cues: []byte(`[{"start":10,"end":30,"text":"Fixture speech."}]`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO context_windows(id,video_id,start_ts,end_ts,title,created_by,transcript_version) SELECT $1,id,10,30,'fixture',$3,transcript_version FROM videos WHERE id=$2", window, video, user); err != nil {
		t.Fatal(err)
	}
	for i, rank := range []float64{0.9, 0.2} {
		if _, err := tx.Exec(ctx, `INSERT INTO context_window_analyses
			(window_id,input_hash,evidence_fingerprint,transcript_hash,transcript_version,provider,model_digest,rubric_version,start_ts,end_ts,policy_version,rank,status,updated_at)
			SELECT $1,$2,'old-evidence',transcript_fingerprint(video_id),transcript_version,'ollama',$2,'rubric',10,30,'policy',$3,'succeeded',NOW()+$4*interval '1 second' FROM context_windows WHERE id=$1`,
			window, uuid.NewString(), rank, float64(i)); err != nil {
			t.Fatal(err)
		}
	}
	judgments, err := q.ListCurrentClipJudgmentsForVideo(ctx, video)
	if err != nil || len(judgments) != 1 || judgments[0].Rank != 0.2 {
		t.Fatalf("an older higher rank displaced the current judgment: %v, %v", judgments, err)
	}
	if _, err := tx.Exec(ctx, "UPDATE context_windows SET end_ts=31 WHERE id=$1", window); err != nil {
		t.Fatal(err)
	}
	judgments, err = q.ListCurrentClipJudgmentsForVideo(ctx, video)
	if err != nil || len(judgments) != 0 {
		t.Fatalf("judgment survived changed clip bounds: %v", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE context_windows SET end_ts=30 WHERE id=$1", window); err != nil {
		t.Fatal(err)
	}
	if err := q.MarkClipJudgmentsStaleForVideo(ctx, &db.MarkClipJudgmentsStaleForVideoParams{VideoID: video, TimelineHash: "new-evidence"}); err != nil {
		t.Fatal(err)
	}
	judgments, err = q.ListCurrentClipJudgmentsForVideo(ctx, video)
	if err != nil || len(judgments) != 0 {
		t.Fatalf("judgment survived changed analysis evidence: %v", err)
	}
}
