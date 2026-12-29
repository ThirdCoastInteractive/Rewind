//go:build integration

package integration

import (
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"os"
	"path/filepath"
	"testing"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func TestMLStoppedPolicyAliasesAndExplicitRunMissing(t *testing.T) {
	dbc, baseCtx := creatorTestDB(t)
	ctx := runtimecfg.WithSnapshot(baseCtx, runtimecfg.Snapshot{"ml.paused": true, "audio_events.model": "yamnet", "diarize.model": "nemotron-3"})
	t.Setenv("AUDIO_EVENTS_URL", "")
	t.Setenv("DIARIZE_URL", "")
	previous := plugin.Current()
	plugin.Reset()
	plugin.Use(plugin.Set{ML: &builtin.LocalML{DB: dbc}})
	defer func() { plugin.Reset(); plugin.Use(previous) }()
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	other := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	path := filepath.Join(t.TempDir(), "fixture.mp4")
	if err := os.WriteFile(path, []byte("fixture media"), 0600); err != nil {
		t.Fatal(err)
	}
	source, err := audioevents.FingerprintFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []pgtype.UUID{video, other} {
		exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'selected fixture','file',$4,30)", id, id.String(), user, path)
	}
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage) VALUES($1,'en','vtt','keep these captions',to_tsvector('captions'),'','[{"start":0,"end":30,"text":"keep these captions"}]','[[0,30]]')`, video)
	q := dbc.Queries(ctx)
	transcriptHash, err := q.GetTranscriptFingerprint(ctx, video)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO ml_jobs(video_id,kind,status,model_digest,prompt_version,input_hash) VALUES($1,'audio_events','cancelled','actual-yamnet-digest',$2,$3),($4,'audio_events','cancelled','actual-yamnet-digest',$2,$3)", video, audioevents.ConfigVersion, source, other)
	exec("INSERT INTO ml_jobs(video_id,kind,status,model_digest,prompt_version,input_hash) VALUES($1,'diarize','cancelled','nemotron-3',$2,$3)", video, diarize.PromptVersion, source+":old-evidence")
	exec("INSERT INTO ml_jobs(video_id,kind,status,transcript_hash,prompt_version,retry_instructions) VALUES($1,'context_windows','cancelled',$2,$3,'preserve human guidance')", video, transcriptHash, contextwindow.PromptVersion)
	// Changing the sidecar digest and acoustic suffix cannot bypass cancellation.
	if err := q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: video, Kind: "diarize", ModelDigest: "actual-nemotron-digest", PromptVersion: diarize.PromptVersion, InputHash: source + ":new-evidence"}); err != nil {
		t.Fatal(err)
	}
	var active int
	count := func(id pgtype.UUID) int {
		t.Helper()
		if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND status IN ('queued','processing','waiting_model','waiting_assets','retry_wait')", id).Scan(&active); err != nil {
			t.Fatal(err)
		}
		return active
	}
	if got := count(video); got != 0 {
		t.Fatalf("digest alias revived %d stopped jobs", got)
	}
	// A passive open remains stopped even without the global pause flag.
	passive := runtimecfg.WithSnapshot(baseCtx, runtimecfg.Snapshot{"ml.paused": false, "audio_events.model": "yamnet", "diarize.model": "nemotron-3"})
	ingest.EnqueueOpenedVideo(passive, q, video, path)
	if got := count(video); got != 0 {
		t.Fatalf("passive open revived %d jobs", got)
	}
	exec(`INSERT INTO runtime_settings(key,value) VALUES('ml.paused','true') ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`)
	fresh := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'paused demand fixture','file',$4,30)", fresh, fresh.String(), user, path)
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage) VALUES($1,'en','vtt','conversation',to_tsvector('conversation'),'','[{"start":0,"end":30,"text":"conversation"}]','[[0,30]]')`, fresh)
	if err := q.EnqueueDemandContextJobs(ctx, &db.EnqueueDemandContextJobsParams{PromptVersion: contextwindow.PromptVersion, IncludeRecentFiles: true}); err != nil {
		t.Fatal(err)
	}
	if got := count(fresh); got != 0 {
		t.Fatalf("paused context maintenance filled fresh video: %d", got)
	}
	// Archiving an unrelated file still records its event, but cannot fill the ML queue.
	paused := runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"ml.paused": true})
	clipready.OnArchived(paused, q, fresh, path, true, true)
	if got := count(fresh); got != 0 {
		t.Fatalf("paused archive publication queued %d unrelated jobs", got)
	}
	var created int
	if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM domain_events WHERE type='video.created' AND video_id=$1", fresh).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if created != 1 {
		t.Fatalf("paused archive lost video.created event: %d", created)
	}
	// Explicit Run missing is permitted while globally paused, for this video only.
	if err := ingest.EnqueueRequestedVideo(ctx, q, video, path); err != nil {
		t.Fatal(err)
	}
	if got := count(video); got != 4 {
		t.Fatalf("selected missing stages queued=%d, want audio events, diarization, context windows, and speech tone", got)
	}
	if got := count(other); got != 0 {
		t.Fatalf("selected request revived unrelated video jobs: %d", got)
	}
	var text, guidance string
	if err := dbc.Pool.QueryRow(ctx, "SELECT text FROM video_transcripts WHERE video_id=$1", video).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if text != "keep these captions" {
		t.Fatal("Run missing replaced completed captions")
	}
	if err := dbc.Pool.QueryRow(ctx, "SELECT retry_instructions FROM ml_jobs WHERE video_id=$1 AND kind='context_windows' AND status='queued'", video).Scan(&guidance); err != nil {
		t.Fatal(err)
	}
	if guidance != "preserve human guidance" {
		t.Fatal("Run missing lost human guidance")
	}
	if err := q.RequestVideoContextAfterCaptions(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if pending, err := q.HasRequestedVideoContext(ctx, fresh); err != nil || pending {
		t.Fatalf("ready transcript should use the ordinary context enqueue, pending=%v err=%v", pending, err)
	}
	// The old video has no captions, recent viewing, or context job. Its explicit
	// request must survive until captions arrive, even with archive catchup off.
	exec("UPDATE videos SET created_at=now()-interval '30 days' WHERE id=$1", other)
	for i := 0; i < 2; i++ {
		if err := q.RequestVideoContextAfterCaptions(ctx, other); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage) VALUES($1,'en','vtt','new captions',to_tsvector('captions'),'','[{"start":0,"end":30,"text":"new captions"}]','[[0,30]]')`, other)
	if err := q.ReconcileRequestedVideoContext(ctx, contextwindow.PromptVersion); err != nil {
		t.Fatal(err)
	}
	if pending, err := q.HasRequestedVideoContext(ctx, other); err != nil || !pending {
		t.Fatalf("paused worker should leave request pending, pending=%v err=%v", pending, err)
	}
	exec(`UPDATE runtime_settings SET value='false' WHERE key='ml.paused'`)
	for i := 0; i < 2; i++ {
		if err := q.ReconcileRequestedVideoContext(ctx, contextwindow.PromptVersion); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err := q.HasRequestedVideoContext(ctx, other); err != nil || pending {
		t.Fatalf("handed-off request still pending=%v err=%v", pending, err)
	}
	if got := count(other); got != 1 {
		t.Fatalf("explicit request queued %d jobs after captions, want one context job", got)
	}
}
