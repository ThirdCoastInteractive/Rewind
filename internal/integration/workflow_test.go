//go:build integration

package integration

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func TestDurableWorkflow(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	var err error
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	builtin.Defaults(dbc)
	q := dbc.Queries(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	user, video := id(), id()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'fixture','video','/fixture.mp4',120)", video, video.String(), user)
	// The speech cue is brief, but transcription finished processing the whole file.
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,coverage) VALUES($1,'en','vtt','hello world','', '[{"start":0,"end":1,"text":"hello world"}]','[[0,120]]')`, video)
	first, err := q.GetTranscriptFingerprint(ctx, video)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := q.ListMLJobsForVideo(ctx, video)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("transcript import unexpectedly enqueued ML work: %v %d", err, len(jobs))
	}
	if err := q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: video, Kind: "context_windows", Priority: 100, TranscriptHash: first, ModelDigest: "fixture", PromptVersion: contextwindow.PromptVersion}); err != nil {
		t.Fatal("explicit demand enqueue:", err)
	}
	jobs, err = q.ListMLJobsForVideo(ctx, video)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("explicit enqueue: %v %d", err, len(jobs))
	}
	exec(`UPDATE video_transcripts SET cues='[{"start":2,"end":3,"text":"hello world"}]' WHERE video_id=$1`, video)
	second, err := q.GetTranscriptFingerprint(ctx, video)
	if err != nil || first == second {
		t.Fatal("timing fingerprint unchanged", err)
	}
	jobs, err = q.ListMLJobsForVideo(ctx, video)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("timing update unexpectedly enqueued ML work: %v %d", err, len(jobs))
	}
	if err := q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: video, Kind: "context_windows", Priority: 100, TranscriptHash: second, ModelDigest: "fixture", PromptVersion: contextwindow.PromptVersion}); err != nil {
		t.Fatal("explicit refreshed enqueue:", err)
	}
	jobs, err = q.ListMLJobsForVideo(ctx, video)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("explicit refreshed enqueue: %v %d", err, len(jobs))
	}
	exec(`UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1`, video)
	window, err := q.CreateContextWindow(ctx, &db.CreateContextWindowParams{VideoID: video, StartTs: 2, EndTs: 20, Title: "old", Summary: "old", Topics: []string{}, Entities: []string{}, Origin: "mcp", TranscriptCueEvidence: []byte("[]"), BoundaryQuality: "cue", CreatedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	zero, empty := 0.0, ""
	edited, err := contextwindow.Edit(ctx, dbc, window.ID, contextwindow.Patch{Start: &zero, Summary: &empty})
	if err != nil || edited.StartTs != 0 || edited.Summary != "" || !edited.OverrideBounds || !edited.OverrideSummary {
		t.Fatalf("optional edits: %+v %v", edited, err)
	}
	vector, err := vision.Normalize("[1," + strings.Repeat("0,", 510) + "0]")
	if err != nil {
		t.Fatal(err)
	}
	modelID := uuid.NewString()
	exec("INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES($1,'fixture','1','1',512,'test')", modelID)
	setID := id()
	exec("INSERT INTO visual_index_sets(id,video_id,model_id,asset_fingerprint,end_ts,status,active,next_sample) VALUES($1,$2,$3,'fixture',120,'succeeded',true,24)", setID, video, modelID)
	exec("INSERT INTO visual_frame_embeddings(set_id,sample_index,sample_ts,frame_ref,embedding) VALUES($1,0,0,'fixture',$2::vector)", setID, vector)
	hits, err := q.SearchVisualEmbeddings(ctx, &db.SearchVisualEmbeddingsParams{ModelID: modelID, Embedding: vector, VideoID: video, CandidateLimit: 20})
	if err != nil || len(hits) != 1 || hits[0].Similarity < .999 {
		t.Fatal("vector query", err, fmt.Sprint(hits))
	}
	if err = contextwindow.Enqueue(ctx, dbc, video); err != nil {
		t.Fatal(err)
	}
	jobs, err = q.ListMLJobsForVideo(ctx, video)
	if err != nil || len(jobs) == 0 {
		t.Fatal("enqueue current transcript", err)
	}
	exec("UPDATE ml_jobs SET status='failed' WHERE video_id=$1 AND kind='context_windows'", video)
	n, err := q.RetryMLJob(ctx, jobs[0].ID)
	if err != nil || n == 0 {
		t.Fatal("operator retry", err, n)
	}
	// Face identification was restored in migration 151. A current face job
	// can be queued alongside the independently retired visual routes.
	if _, err := pool.Exec(ctx, "INSERT INTO ml_jobs(video_id,kind,transcript_hash) VALUES($1,'face_index','restoration-test')", video); err != nil {
		t.Fatalf("restored face job rejected: %v", err)
	}

}
