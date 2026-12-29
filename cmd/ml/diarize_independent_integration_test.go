//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestTranscriptCompletionQueuesDiarizeWithoutAudioEventsAndPersistsSpeakers(t *testing.T) {
	ctx := context.Background()
	const dsn = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "diarize_independent_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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

	actorID, videoID := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	mediaPath := filepath.Join(t.TempDir(), "fixture.wav")
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required by the diarize worker")
	}
	if out, e := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-ac", "1", "-ar", "16000", "-y", mediaPath).CombinedOutput(); e != nil {
		t.Fatalf("create WAV fixture: %v: %s", e, out)
	}
	if _, err = dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$2,'fixture',true)`, actorID, actorID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,video_path,title,duration_seconds) VALUES($1,$2,$3,$4,'Fixture',2)`, videoID, videoID.String(), actorID, mediaPath); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw) VALUES($1,'en','vtt','hello there','fixture')`, videoID); err != nil {
		t.Fatal(err)
	}

	q := dbc.Queries(ctx)
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	plugin.Use(plugin.Set{ML: diarizeIntegrationML{q: q}})
	workCtx := runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"diarize.model": diarize.ModelNemotron3, "diarize.device": "cpu"})
	if err = maybeEnqueueDiarize(workCtx, dbc, videoID); err != nil {
		t.Fatal(err)
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Kind != "diarize" || jobs[0].Status != "queued" {
		t.Fatalf("completion jobs=%+v; wanted one queued diarize job and no audio_events job", jobs)
	}
	claimed, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{WorkerID: "integration-test", ID: jobs[0].ID, MaxAttempts: 5})
	if err != nil {
		t.Fatalf("diarize remained dependency-blocked without audio_events: %v", err)
	}

	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"models":[{"name":"nemotron-3","ready":true,"fingerprint":"fake-model-fp"}]}`))
		case "/v1/diarize":
			var req struct {
				AudioPath string `json:"audio_path"`
			}
			if e := json.NewDecoder(r.Body).Decode(&req); e != nil || req.AudioPath == "" {
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"turns":[{"start":0.1,"end":1.2,"speaker":"speaker_0"}],"fingerprint":"fake-model-fp"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer sidecar.Close()
	t.Setenv("DIARIZE_URL", sidecar.URL)
	if err = handleDiarize(workCtx, dbc, claimed, ""); err != nil {
		t.Fatal(err)
	}
	turns, err := q.GetSpeakerTurns(ctx, videoID)
	if err != nil {
		t.Fatal(err)
	}
	var persisted []diarize.Turn
	if err = json.Unmarshal(turns.Turns, &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 1 || persisted[0].Speaker != "speaker_0" || turns.Fingerprint != "fake-model-fp" {
		t.Fatalf("persisted speaker output=%s fingerprint=%q", turns.Turns, turns.Fingerprint)
	}
	jobs, err = q.ListMLJobsForVideo(ctx, videoID)
	if err != nil || len(jobs) != 1 || jobs[0].Kind != "diarize" {
		t.Fatalf("final jobs=%+v err=%v", jobs, err)
	}
}

type diarizeIntegrationML struct{ q *db.Queries }

func (m diarizeIntegrationML) Enqueue(ctx context.Context, job plugin.Job) (string, error) {
	var videoID pgtype.UUID
	if err := videoID.Scan(job.VideoID); err != nil {
		return "", err
	}
	if err := m.q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: videoID, Kind: job.Kind, Priority: int32(job.Priority), TranscriptHash: job.TranscriptHash, ModelDigest: job.ModelDigest, PromptVersion: job.PromptVersion, InputHash: job.InputHash}); err != nil {
		return "", err
	}
	jobs, err := m.q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return "", err
	}
	for _, row := range jobs {
		if row.Kind == job.Kind && row.InputHash == job.InputHash && row.ModelDigest == job.ModelDigest && row.PromptVersion == job.PromptVersion {
			return uuid.UUID(row.ID.Bytes).String(), nil
		}
	}
	return "", nil
}
