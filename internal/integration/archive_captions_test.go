//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestAnalysisArchiveCaptionsAdvanceWithoutAnAssetJob(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.New()
	exec("INSERT INTO users (id,user_name,email,password) VALUES ($1,$2,$2,'fixture')", user, user.String())
	video := func(title, media string, open bool, hold string) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		exec(`INSERT INTO videos (id,src,archived_by,title,media,video_path,duration_seconds,assets_status,ingest_open,automation_hold)
		VALUES ($1,$2,$3,$4,$5,'/downloads/archive.mp4',600,
		'{"thumbnail":true,"preview":true,"waveform":true,"file_hash":true,"seek":true,"faststart":true,"captions_clean":true}', $6,$7::jsonb)`,
			id, id.String(), user, title, media, open, hold)
		return id
	}
	first := video("No caption job and all assets are ready", "file", false, "{}")
	partial := video("Partial captions with an old failed job", "file", false, "{}")
	ready := video("Complete captions", "file", false, "{}")
	mute := video("No audio stream", "file", false, "{}")
	silent := video("Checked end to end without speech", "file", false, "{}")
	legacySilent := video("Old silence result accepted by a full-file job", "file", false, "{}")
	held := video("Automation hold", "file", false, `{"kinds":["transcribe"]}`)
	stopped := video("Cancelled on purpose", "file", false, "{}")
	exhausted := video("Recoverable attempts already exhausted", "file", false, "{}")
	open := video("Still recording", "file", true, "{}")
	metadata := video("Metadata entry", "metadata", false, "{}")
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage) VALUES
	  ($1,'en','vtt','part of the talk',to_tsvector('part'),'','[{"start":0,"end":20,"text":"part of the talk"}]','[[0,20],[20,60,"empty"]]'),
	  ($2,'en','vtt','whole talk',to_tsvector('whole'),'','[{"start":0,"end":20,"text":"whole talk"}]','[[0,20],[20,600,"empty"]]'),
	  ($3,'en','vtt','',to_tsvector(''),'','[]','[[0,600,"empty"]]'),
	  ($4,'en','vtt','[blank_audio]',to_tsvector(''),'','[{"start":0,"end":10,"text":"[blank_audio]"}]',NULL)`, partial, ready, silent, legacySilent)
	exec(`INSERT INTO ml_jobs (video_id,kind,status,prompt_version,last_error) VALUES
	  ($1,'transcribe','failed','asr-cpu','coverage_low'),
	  ($2,'transcribe','succeeded','asr-cpu','no audio stream: no matching stream'),
	  ($3,'transcribe','cancelled','asr-cpu','cancelled'),
	  ($4,'transcribe','failed',$5,'coverage_low'),
	  ($6,'transcribe','succeeded','asr-cpu','')`, partial, mute, stopped, exhausted, transcription.RetryPromptVersion, legacySilent)
	states := map[pgtype.UUID]string{first: "missing", partial: "needs_recovery", ready: "ready", mute: "no_speech", silent: "no_speech", legacySilent: "no_speech", held: "held", stopped: "stopped", exhausted: "needs_attention"}
	for id, want := range states {
		if got, err := q.GetArchiveCaptionState(ctx, id); err != nil || got != want {
			t.Fatalf("caption state for %s = %q, %v; want %q", id, got, err, want)
		}
	}
	params := &db.ReconcileArchiveCaptionsParams{QueueLimit: 1, FirstPrompt: transcription.CPUPromptVersion, RecoveryPrompt: transcription.RetryPromptVersion, FreshPriority: plugin.PriorityFresh, BacklogPriority: plugin.PriorityReleased}
	reconcile := func(want int64) {
		t.Helper()
		if n, err := q.ReconcileArchiveCaptions(ctx, params); err != nil || n != want {
			t.Fatalf("queued %d archive caption jobs, error %v, want %d", n, err, want)
		}
	}
	exec(`INSERT INTO runtime_settings(key,value) VALUES('ml.paused','true') ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`)
	reconcile(0)
	exec(`UPDATE runtime_settings SET value='false' WHERE key='ml.paused'`)
	reconcile(1)
	reconcile(0)
	params.QueueLimit = 2
	reconcile(1)
	reconcile(0)
	for _, id := range []pgtype.UUID{first, partial} {
		if got, err := q.GetArchiveCaptionState(ctx, id); err != nil || got != "pending" {
			t.Fatalf("captions did not queue automatically for %s: %q, %v", id, got, err)
		}
	}
	for _, id := range []pgtype.UUID{open, metadata} {
		if jobs, err := q.ListMLJobsForVideo(ctx, id); err != nil || len(jobs) != 0 {
			t.Fatalf("non-archived source got a caption job: %s, %v", id, err)
		}
	}
}
