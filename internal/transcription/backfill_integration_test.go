package transcription

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func TestQueueWordTimingBackfillDisposableDB(t *testing.T) {
	dsn := os.Getenv("TRANSCRIPTION_BACKFILL_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRANSCRIPTION_BACKFILL_TEST_DSN to run disposable PostgreSQL backfill coverage")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbc, pool := openBackfillFixture(t, ctx, dsn)

	validID, missingID, absentID, legacyID, openID, metadataID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, video := range []struct {
		id       uuid.UUID
		media    string
		path     *string
		duration *int32
		through  *float64
		open     bool
	}{
		{validID, "video", ptr("valid.mp4"), ptr(int32(30)), ptr(float64(30)), false},
		{missingID, "video", ptr("missing.mp4"), ptr(int32(30)), ptr(float64(30)), false},
		{absentID, "video", ptr("absent.mp4"), ptr(int32(30)), ptr(float64(30)), false},
		{legacyID, "video", ptr("legacy.mp4"), ptr(int32(30)), nil, false},
		{openID, "video", ptr("open.mp4"), ptr(int32(30)), nil, true},
		{metadataID, "metadata", ptr("metadata.mp4"), ptr(int32(30)), ptr(float64(30)), false},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO videos(id,title,media,video_path,duration_seconds,playable_through,ingest_open) VALUES($1,$2,$3,$4,$5,$6,$7)`, video.id, video.id.String(), video.media, video.path, video.duration, video.through, video.open); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,cues) VALUES
		($1,'en',$2),($3,'en',$4),($5,'en',$6)`,
		validID, `[{"start":0,"end":2,"text":"hello","words":[{"w":"hello","start":0,"end":2}]}]`,
		missingID, `[{"start":0,"end":2,"text":"hello world"}]`,
		legacyID, `[{"start":0,"end":2,"text":"old archive"}]`); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,cues) VALUES
        ($1,'en-x-ytauto','[{"text":"automatic only","start":0,"end":1}]'),
        ($2,'fr','[{"text":"secondary only","start":0,"end":1}]')`, absentID, validID); err != nil {
		t.Fatal(err)
	}
	result, err := PreviewWordTimingBackfill(ctx, dbc, BackfillTarget{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Checked != 5 {
		t.Fatalf("checked %d videos, want all five local videos", result.Checked)
	}
	got := map[string]string{}
	for _, item := range result.Videos {
		got[item.VideoID] = item.Status
	}
	for id, status := range map[uuid.UUID]string{
		validID: "", missingID: "needs_word_timings", absentID: "no_transcript", legacyID: "needs_word_timings", openID: "ingest_in_progress", metadataID: "",
	} {
		if got[id.String()] != status {
			t.Errorf("video %s status=%q want %q; result=%#v", id, got[id.String()], status, result.Videos)
		}
	}
	if _, err := PreviewWordTimingBackfill(ctx, dbc, BackfillTarget{VideoID: pgtypeUUID(metadataID)}); err == nil || !strings.Contains(err.Error(), "video not found") {
		t.Fatalf("metadata-only target error=%v", err)
	}

	var queued atomic.Int32
	enqueue := func(context.Context, pgtype.UUID) (string, error) {
		queued.Add(1)
		return uuid.NewString(), nil
	}
	for _, tc := range []struct {
		id     uuid.UUID
		hold   string
		status string
	}{
		{absentID, "", "no_transcript"},
		{missingID, "align_words", "automation_hold"},
		{missingID, "transcribe", "automation_hold"},
		{missingID, "all", "automation_hold"},
		{validID, "diarize", "current"},
	} {
		if _, err := pool.Exec(ctx, `UPDATE videos SET automation_hold=jsonb_build_object('kinds',jsonb_build_array($2::text)) WHERE id=$1`, tc.id, tc.hold); err != nil {
			t.Fatal(err)
		}
		r, err := scanWordTimings(ctx, dbc, BackfillTarget{VideoID: pgtypeUUID(tc.id)}, enqueue)
		if err != nil || len(r.Videos) != 1 || r.Videos[0].Status != tc.status || r.Videos[0].JobID != "" || queued.Load() != 0 {
			t.Fatalf("hold %q want %s, got %#v queued=%d err=%v", tc.hold, tc.status, r, queued.Load(), err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE videos SET automation_hold='{}' WHERE id=$1`, missingID); err != nil {
		t.Fatal(err)
	}
	repairID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,prompt_version,status) VALUES($1,$2,'align_words','v1','succeeded')`, repairID, validID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO transcript_repair_backups(job_id,transcript) VALUES($1,'{"lang":"fr"}')`, repairID); err != nil {
		t.Fatal(err)
	}
	preferred, err := PreviewWordTimingBackfill(ctx, dbc, BackfillTarget{VideoID: pgtypeUUID(validID)})
	if err != nil || len(preferred.Videos) != 1 || preferred.Videos[0].Status != "needs_word_timings" {
		t.Fatalf("repaired track precedence %#v err=%v", preferred, err)
	}
	cancelCtx, stop := context.WithCancel(ctx)
	defer stop()
	calls := 0
	_, err = scanWordTimings(cancelCtx, dbc, BackfillTarget{All: true}, func(context.Context, pgtype.UUID) (string, error) {
		calls++
		stop()
		return uuid.NewString(), nil
	})
	if err != context.Canceled || calls != 1 {
		t.Fatalf("cancelled bulk queue: calls=%d err=%v", calls, err)
	}
	concurrentID := pgtypeUUID(missingID)
	const callers = 2
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, callers)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, e := scanWordTimings(ctx, dbc, BackfillTarget{VideoID: concurrentID}, enqueue)
			if e != nil {
				errCh <- e
				return
			}
			if len(r.Videos) != 1 || r.Videos[0].JobID == "" || r.Videos[0].Status != "queued" {
				errCh <- fmt.Errorf("rows=%d job=%q status=%q", len(r.Videos), r.Videos[0].JobID, r.Videos[0].Status)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
	if queued.Load() != callers {
		t.Fatalf("concurrent enqueue calls=%d, want %d", queued.Load(), callers)
	}
	again, err := scanWordTimings(ctx, dbc, BackfillTarget{VideoID: concurrentID}, enqueue)
	if err != nil || len(again.Videos) != 1 || again.Videos[0].JobID == "" || again.Videos[0].Status != "queued" {
		t.Fatalf("repeat %#v err=%v", again.Videos, err)
	}
	if queued.Load() != callers+1 {
		t.Fatalf("repeat enqueue calls=%d, want %d", queued.Load(), callers+1)
	}
}

func openBackfillFixture(t *testing.T, ctx context.Context, dsn string) (*db.DatabaseConnection, *pgxpool.Pool) {
	t.Helper()
	adminCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	schema := "transcribe_backfill_" + hex.EncodeToString(nonce[:])
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		admin.Close()
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE videos(id uuid PRIMARY KEY,title text NOT NULL,media text NOT NULL,video_path text,duration_seconds integer,playable_through double precision,ingest_open boolean NOT NULL DEFAULT false,deleted_at timestamptz,automation_hold jsonb NOT NULL DEFAULT '{}')`,
		`CREATE TABLE transcript_repair_backups(job_id uuid PRIMARY KEY, transcript jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE TABLE video_transcripts(id uuid PRIMARY KEY DEFAULT gen_random_uuid(),video_id uuid NOT NULL,lang text NOT NULL,cues jsonb NOT NULL DEFAULT '[]',
        text text NOT NULL DEFAULT '',raw text NOT NULL DEFAULT '',updated_at timestamptz DEFAULT now(),search tsvector, UNIQUE(video_id,lang))`,
		`CREATE TABLE ml_jobs(id uuid PRIMARY KEY,video_id uuid NOT NULL,kind text NOT NULL,prompt_version text NOT NULL,status text NOT NULL,created_at timestamptz NOT NULL DEFAULT now())`,
	} {
		if _, err = pool.Exec(ctx, statement); err != nil {
			pool.Close()
			_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
			admin.Close()
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		admin.Close()
	})
	return &db.DatabaseConnection{Pool: pool}, pool
}

func pgtypeUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte(id), Valid: true} }

func ptr[T any](value T) *T { return &value }

func TestTranscriptRestoreDisposableDB(t *testing.T) {
	dsn := os.Getenv("TRANSCRIPTION_BACKFILL_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRANSCRIPTION_BACKFILL_TEST_DSN for disposable PostgreSQL tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbc, pool := openBackfillFixture(t, ctx, dsn)
	video, first, second := pgtypeUUID(uuid.New()), pgtypeUUID(uuid.New()), pgtypeUUID(uuid.New())
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO video_transcripts(video_id,lang,text) VALUES ($1,'en','untouched'),($1,'fr','current')`, video)
	exec(`INSERT INTO ml_jobs(id,video_id,kind,prompt_version,status) VALUES ($1,$3,'transcribe','repair','done'),($2,$3,'transcribe','repair','done')`, first, second, video)
	preview := func(job pgtype.UUID) TranscriptRestore {
		t.Helper()
		plan, err := PreviewTranscriptRestore(ctx, dbc, video, job, "")
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	if _, err := PreviewTranscriptRestore(ctx, dbc, video, first, ""); !errors.Is(err, ErrSnapshotMissing) {
		t.Fatalf("missing snapshot %v", err)
	}
	exec(`INSERT INTO transcript_repair_backups(job_id,transcript,created_at) VALUES ($1,'{"lang":"fr","text":"saved","raw":"original","cues":[{"start":0,"end":2,"text":"saved","edited":true}]}', now()-interval '1 minute')`, first)
	stale := preview(pgtype.UUID{})
	exec(`UPDATE video_transcripts SET text='human correction' WHERE video_id=$1 AND lang='fr'`, video)
	if _, err := stale.Confirm(ctx, dbc, video); !errors.Is(err, ErrTranscriptChanged) {
		t.Fatalf("edited snapshot %v", err)
	}
	assertTracks := func(want, raw string) {
		t.Helper()
		var en, fr, source string
		if err := pool.QueryRow(ctx, `SELECT a.text,b.text,b.raw FROM video_transcripts a JOIN video_transcripts b USING(video_id) WHERE a.video_id=$1 AND a.lang='en' AND b.lang='fr'`, video).Scan(&en, &fr, &source); err != nil {
			t.Fatal(err)
		}
		if en != "untouched" || fr != want || source != raw {
			t.Fatalf("en=%q fr=%q raw=%q", en, fr, source)
		}
	}
	assertTracks("human correction", "")
	pinned := preview(pgtype.UUID{})
	exec(`INSERT INTO transcript_repair_backups(job_id,transcript) VALUES ($1,'{"lang":"fr","text":"newer","cues":[]}')`, second)
	if preview(pgtype.UUID{}).JobID != second || pinned.JobID != first {
		t.Fatal("wrong snapshot selection")
	}
	if _, err := RestoreTranscriptBackup(ctx, dbc, video, second, pinned.ExpectedHash); !errors.Is(err, ErrTranscriptChanged) {
		t.Fatalf("swapped backup %v", err)
	}
	if got, err := pinned.Confirm(ctx, dbc, video); err != nil || got != first.String() {
		t.Fatalf("restored %q err %v", got, err)
	}
	assertTracks("saved", "original")
	var edited bool
	if err := pool.QueryRow(ctx, `SELECT (cues->0->>'edited')::boolean FROM video_transcripts WHERE video_id=$1 AND lang='fr'`, video).Scan(&edited); err != nil || !edited {
		t.Fatalf("lost cue metadata %v", err)
	}
	if _, err := pinned.Confirm(ctx, dbc, video); !errors.Is(err, ErrTranscriptChanged) {
		t.Fatalf("stale replay %v", err)
	}
}
