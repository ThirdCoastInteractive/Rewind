package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestTranscribeCaptionSlicesProductionPublication(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool := workerTestPool(t, ctx, 4)
	dbc := &db.DatabaseConnection{Pool: pool}
	jobCtx := runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{
		"whisper.device": "cpu", "whisper.ingest_device": "", "transcription.slice_seconds": 60,
	})

	videoID, job := insertPipelineJob(t, ctx, pool, "transcribe", "processing", 100, true)
	var calls int
	fakeRunner := func(_ context.Context, plan transcription.CaptionPlan, _ string, cfg whisperConfig, audioStart float64) (*captions.Document, string, error) {
		calls++
		cfg.Stats.Device = "cpu"
		cfg.Stats.RTF = 0.25
		return &captions.Document{Cues: []captions.Cue{{
			Start: plan.Start + 1 - audioStart, End: plan.Start + 2 - audioStart, Text: fmt.Sprintf("slice %.0f", plan.Start),
		}}}, "en", nil
	}
	if err := transcribeCaptionSlicesWithRunner(jobCtx, dbc, job, videoID, uuidString(videoID), "unused", 240, "cpu", fakeRunner); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatalf("runner calls = %d, want four slices in one claim", calls)
	}
	var attempts int
	if err := pool.QueryRow(ctx, "SELECT attempts FROM ml_jobs WHERE id=$1", job.ID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want one claim", attempts)
	}
	var coverageRaw, checkpointRaw []byte
	if err := pool.QueryRow(ctx, "SELECT coverage FROM video_transcripts WHERE video_id=$1", videoID).Scan(&coverageRaw); err != nil {
		t.Fatal(err)
	}
	var coverage [][2]float64
	if err := json.Unmarshal(coverageRaw, &coverage); err != nil {
		t.Fatal(err)
	}
	if len(coverage) != 1 || coverage[0] != [2]float64{0, 240} {
		t.Fatalf("coverage = %v, want full [0,240]", coverage)
	}
	if err := pool.QueryRow(ctx, "SELECT checkpoint FROM ml_jobs WHERE id=$1", job.ID).Scan(&checkpointRaw); err != nil {
		t.Fatal(err)
	}
	var checkpoint map[string]any
	if err := json.Unmarshal(checkpointRaw, &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint["slices_done"] != float64(4) || checkpoint["slices_total"] != float64(4) || checkpoint["percent"] != float64(100) {
		t.Fatalf("completion checkpoint = %#v", checkpoint)
	}
	fullVideo, _ := insertPipelineJob(t, ctx, pool, "transcribe", "processing", 100, true)
	fullDir := t.TempDir()
	fullJSON := filepath.Join(fullDir, uuidString(fullVideo)+".captions.en.json")
	fullInput := `{"text":" hello world","segments":[{"start":1.2,"end":2.1,"text":" hello world","words":[{"word":" hello","start":1.2,"end":1.6,"probability":0.91},{"word":" world","start":1.6,"end":2.1,"probability":0.88}]}]}`
	if err := os.WriteFile(fullJSON, []byte(fullInput), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ingestTranscriptFile(ctx, dbc.Queries(ctx), fullVideo, "", fullJSON, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(fullDir, uuidString(fullVideo)+".captions.en.vtt")); err != nil {
		t.Fatalf("canonical VTT sidecar missing: %v", err)
	}
	var fullLang, fullRaw string
	var fullCuesRaw []byte
	if err := pool.QueryRow(ctx, "SELECT lang,raw,cues FROM video_transcripts WHERE video_id=$1", fullVideo).Scan(&fullLang, &fullRaw, &fullCuesRaw); err != nil {
		t.Fatal(err)
	}
	var fullCues []captions.Cue
	if err := json.Unmarshal(fullCuesRaw, &fullCues); err != nil {
		t.Fatal(err)
	}
	if fullLang != "en" || len(fullCues) != 1 || len(fullCues[0].Words) != 2 || len(fullRaw) == 0 || fullRaw[:6] != "WEBVTT" {
		t.Fatalf("full JSON ingest lang=%q raw=%q cues=%#v", fullLang, fullRaw, fullCues)
	}

	peerVideo, peerJob := insertPipelineJob(t, ctx, pool, "transcribe", "processing", 100, true)
	peerID := uuidValue(t)
	peerCalls := 0
	peerErr := transcribeCaptionSlicesWithRunner(jobCtx, dbc, peerJob, peerVideo, uuidString(peerVideo), "unused", 240, "cpu", func(_ context.Context, plan transcription.CaptionPlan, _ string, cfg whisperConfig, audioStart float64) (*captions.Document, string, error) {
		peerCalls++
		if peerCalls == 1 {
			if _, err := pool.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,priority,status,attempts,lease_token,checkpoint)
				VALUES($1,$2,'image_gen',10,'queued',0,$3,'{}')`, peerID, peerVideo, uuidValue(t)); err != nil {
				return nil, "", err
			}
		}
		cfg.Stats.Device = "cpu"
		cfg.Stats.RTF = 0.25
		return &captions.Document{Cues: []captions.Cue{{Text: "stored", Start: plan.Start + 1 - audioStart, End: plan.Start + 2 - audioStart}}}, "en", nil
	})
	if peerCalls != 1 || peerErr == nil || peerErr.Error() != "yielded to image_gen "+uuidString(peerID) {
		t.Fatalf("peer yield calls=%d error=%v", peerCalls, peerErr)
	}
	var peerCoverageRaw []byte
	if err := pool.QueryRow(ctx, "SELECT coverage FROM video_transcripts WHERE video_id=$1", peerVideo).Scan(&peerCoverageRaw); err != nil {
		t.Fatal(err)
	}
	var peerCoverage [][2]float64
	if err := json.Unmarshal(peerCoverageRaw, &peerCoverage); err != nil {
		t.Fatal(err)
	}
	if len(peerCoverage) != 1 || peerCoverage[0] != [2]float64{0, 60} {
		t.Fatalf("peer yield did not preserve the completed slice: %v", peerCoverage)
	}
	if _, err := pool.Exec(ctx, "UPDATE ml_jobs SET status='succeeded' WHERE id=$1", peerID); err != nil {
		t.Fatal(err)
	}

	lostVideo, lostJob := insertPipelineJob(t, ctx, pool, "transcribe", "processing", 100, true)
	lostCalls := 0
	lostRunner := func(_ context.Context, plan transcription.CaptionPlan, _ string, cfg whisperConfig, audioStart float64) (*captions.Document, string, error) {
		lostCalls++
		if lostCalls == 1 {
			if _, err := pool.Exec(ctx, "UPDATE ml_jobs SET lease_token=$2,status='queued' WHERE id=$1", lostJob.ID, uuidValue(t)); err != nil {
				return nil, "", err
			}
		}
		cfg.Stats.Device = "cpu"
		cfg.Stats.RTF = 0.2
		return &captions.Document{Cues: []captions.Cue{{Start: plan.Start + 1 - audioStart, End: plan.Start + 2 - audioStart, Text: "stale"}}}, "en", nil
	}
	if err := transcribeCaptionSlicesWithRunner(jobCtx, dbc, lostJob, lostVideo, uuidString(lostVideo), "unused", 240, "cpu", lostRunner); !errors.Is(err, mlcore.ErrSuperseded) {
		t.Fatalf("lost lease error = %v", err)
	}
	if lostCalls != 1 {
		t.Fatalf("runner calls after lease loss = %d, want 1", lostCalls)
	}
	if exists, err := transcriptExists(ctx, pool, lostVideo); err != nil || exists {
		t.Fatalf("lost lease published transcript: exists=%v err=%v", exists, err)
	}
	var checkpointAfter []byte
	if err := pool.QueryRow(ctx, "SELECT checkpoint FROM ml_jobs WHERE id=$1", lostJob.ID).Scan(&checkpointAfter); err != nil {
		t.Fatal(err)
	}
	if string(checkpointAfter) != `{}` {
		t.Fatalf("lost lease changed checkpoint: %s", checkpointAfter)
	}
}

// Run the worker against the same tables, lease functions and queue rules as Rewind.
func workerTestPool(t *testing.T, ctx context.Context, maxConns int32) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TRANSCRIPTION_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRANSCRIPTION_TEST_DSN to run the isolated worker tests")
	}
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	var nonce [8]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	schema := "ml_worker_test_" + hex.EncodeToString(nonce[:])
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+ident+" CASCADE") })

	cfg := admin.Config()
	cfg.MaxConns = maxConns
	var extensionSchemas string
	if err := admin.QueryRow(ctx, "SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname), ','), '') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace").Scan(&extensionSchemas); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = ident + ",public"
	if extensionSchemas != "" {
		cfg.ConnConfig.RuntimeParams["search_path"] += "," + extensionSchemas
	}
	cfg.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	goose.SetTableName(schema + ".goose_db_version")
	defer goose.SetTableName("goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,'ml-worker-fixture','worker@fixture.test','fixture',true)", uuidValue(t)); err != nil {
		t.Fatal(err)
	}
	return pool
}

func insertWorkerTestVideo(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id pgtype.UUID) {
	t.Helper()
	if _, err := pool.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) SELECT $1,$2,id,'Worker fixture' FROM users WHERE user_name='ml-worker-fixture'", id, "worker-fixture-"+id.String()); err != nil {
		t.Fatal(err)
	}
}

func insertPipelineJob(t *testing.T, ctx context.Context, pool *pgxpool.Pool, kind, status string, priority int32, processing bool) (pgtype.UUID, *db.MlJob) {
	t.Helper()
	videoID := uuidValue(t)
	jobID := uuidValue(t)
	lease := uuidValue(t)
	locked := any(nil)
	if processing {
		locked = time.Now()
	}
	insertWorkerTestVideo(t, ctx, pool, videoID)
	if _, err := pool.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,priority,status,attempts,lease_token,checkpoint,locked_at)
		VALUES($1,$2,$3,$4,$5,1,$6,'{}',$7)`, jobID, videoID, kind, priority, status, lease, locked); err != nil {
		t.Fatal(err)
	}
	return videoID, &db.MlJob{ID: jobID, VideoID: videoID, LeaseToken: lease, Kind: kind, Priority: priority, Attempts: 1, Checkpoint: []byte(`{}`)}
}

func uuidValue(t *testing.T) pgtype.UUID {
	t.Helper()
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		t.Fatal(err)
	}
	return pgtype.UUID{Bytes: bytes, Valid: true}
}

func transcriptExists(ctx context.Context, pool *pgxpool.Pool, videoID pgtype.UUID) (bool, error) {
	var exists bool
	err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM video_transcripts WHERE video_id=$1)", videoID).Scan(&exists)
	return exists, err
}
