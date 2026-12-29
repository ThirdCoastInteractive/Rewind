//go:build integration

package ingest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

// Reproduce the moved sidecar and concurrent seek job with an actual MPEG-TS
// recording. Only use a new disposable database, since the worker commits.
func TestKickSpoolRecoveryDisposableDB(t *testing.T) {
	dsn := os.Getenv("KICK_RECOVERY_DISPOSABLE_DSN")
	if dsn == "" {
		t.Skip("set KICK_RECOVERY_DISPOSABLE_DSN to a fresh database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var empty bool
	if err := pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')`).Scan(&empty); err != nil || !empty {
		t.Fatalf("expected empty test database, err=%v", err)
	}
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	t.Setenv("SPOOL_DIR", t.TempDir())
	t.Setenv("DOWNLOADS_DIR", t.TempDir())
	uid := func() pgtype.UUID { return pgtype.UUID{Valid: true, Bytes: uuid.New()} }
	owner, video, job := uid(), uid(), uid()
	spool := filepath.Join(spoolDir(), "downloads", job.String())
	archive := filepath.Join(downloadsDir(), video.String())
	for _, dir := range []string{spool, archive} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	master := filepath.Join(archive, video.String()+".video.mp4")
	source := filepath.Join(spool, "capture.mp4")
	info := filepath.Join(spool, "capture.info.json")
	fixture := func(file, duration, format string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=160x90:r=20", "-f", "lavfi", "-i", "sine=frequency=440", "-t", duration, "-c:v", "libx264", "-c:a", "aac", "-f", format, file)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s: %v %s", format, err, out)
		}
	}
	fixture(master, "1", "mp4")
	fixture(source, "5", "mpegts")
	if err := os.WriteFile(filepath.Join(archive, video.String()+".info.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, "rewind-segment-capture.receipt"), []byte(`{"version":1,"state":"closed","output_name":"capture.mp4.part","published_count":5}`), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(stmt string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(`INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')`, owner, owner.String())
	run(`INSERT INTO videos(id,src,archived_by,title,media,video_path,playable_through,duration_seconds)
        VALUES($1,$2,$3,'Original title','file',$4,1,1)`, video, "https://kick.com/channel/videos/"+uuid.NewString(), owner, master)
	run(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','human correction','untouched','[{"text":"human correction","edited":true}]')`, video)
	run(`INSERT INTO download_jobs(id,video_id,url,archived_by,status,attempts,spool_dir,info_json_path)
        VALUES($1,$2,'https://kick.com/channel',$3,'succeeded',1,$4,$5)`, job, video, owner, spool, info)
	scope := "seek"
	if _, err := q.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{VideoID: video, AssetScope: &scope}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.EnqueueIngestJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	claim, err := q.DequeueIngestJob(ctx, &db.DequeueIngestJobParams{AssetJobs: false})
	if err != nil || claim.DownloadJobID != job {
		t.Fatalf("wrong claim: %v", err)
	}
	if err := processIngestJob(ctx, dbc, q, claim); err != nil {
		t.Fatal(err)
	}
	v, err := q.GetVideoByID(ctx, video)
	if err != nil || v.Title != "Original title" || v.PlayableThrough == nil || *v.PlayableThrough < 4.9 || v.DurationSeconds == nil || *v.DurationSeconds != 5 || v.FileHash == nil || v.ProbeData == nil {
		t.Fatalf("missing restored media or changed title: %v", err)
	}
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT text='human correction' AND raw='untouched' AND cues->0->>'edited'='true' FROM video_transcripts WHERE video_id=$1`, video).Scan(&ok); err != nil || !ok {
		t.Fatalf("lost transcript: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ingest_jobs WHERE video_id=$1 AND scope_key='all' AND status='queued')`, video).Scan(&ok); err != nil || !ok {
		t.Fatalf("asset rebuild suppressed by seek: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal(err)
	}
}
