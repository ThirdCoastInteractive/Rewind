package diarize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestEnqueueKeyIgnoresSidecarDigest(t *testing.T) {
	const live = "live-sidecar-fingerprint"
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/v1/models" {
			t.Fatalf("path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(ModelsResponse{Models: []Model{{
			Name: ModelNemotron3, Ready: true, Fingerprint: live,
		}}})
	}))
	defer srv.Close()
	t.Setenv("DIARIZE_URL", srv.URL)
	ctx := diarizeOnContext()
	if got := Digest(ctx); got != live {
		t.Fatalf("sidecar digest %q", got)
	}
	before := hits

	path, mediaFP := writeMediaFile(t)
	store := &fakeEnqueueDB{}
	ml := useRecordML(t)
	withEnqueueReader(t, store)
	q := db.New(nil)
	id := testVideoID()

	if err := EnqueueIfMissing(ctx, q, id, path); err != nil {
		t.Fatal(err)
	}
	if hits != before {
		t.Fatalf("enqueue called the sidecar (%d hits)", hits-before)
	}
	if len(ml.enqueued) != 1 || len(ml.requeued) != 0 {
		t.Fatalf("enqueue %+v requeue %+v", ml.enqueued, ml.requeued)
	}
	up := ml.enqueued[0]
	if up.Kind != plugin.KindDiarize || up.InputHash != mediaFP || up.PromptVersion != PromptVersion || up.ModelDigest != ModelNemotron3 {
		t.Fatalf("sidecar up changed the key: %+v", up)
	}
	if up.ModelDigest == live {
		t.Fatal("model digest followed the live sidecar")
	}

	t.Setenv("DIARIZE_URL", "")
	if got := Digest(ctx); got != ModelNemotron3 {
		t.Fatalf("down digest %q", got)
	}
	ml.enqueued = nil
	if err := EnqueueIfMissing(ctx, q, id, path); err != nil {
		t.Fatal(err)
	}
	if len(ml.enqueued) != 1 {
		t.Fatalf("down enqueue %+v", ml.enqueued)
	}
	down := ml.enqueued[0]
	if down.ModelDigest != up.ModelDigest || down.InputHash != up.InputHash || down.PromptVersion != up.PromptVersion || down.Kind != up.Kind {
		t.Fatalf("sidecar fallback changed the key\nup %+v\ndown %+v", up, down)
	}
}

func TestMissingFileReusesSourceFingerprint(t *testing.T) {
	const kept = "kept-source-fingerprint"
	hash := "file-sha"
	missing := filepath.Join(t.TempDir(), "absent.mp4")
	store := &fakeEnqueueDB{
		video: &db.Video{VideoPath: &missing, FileHash: &hash, Src: "https://example.test/video"},
		turns: &db.GetSpeakerTurnsRow{SourceFingerprint: "  " + kept + "  "},
	}
	got, err := mediaFingerprint(context.Background(), store, testVideoID(), missing)
	if err != nil {
		t.Fatal(err)
	}
	if got != kept {
		t.Fatalf("fingerprint %q", got)
	}
	if strings.HasPrefix(got, "db-sha256:") || strings.HasPrefix(got, "source:") {
		t.Fatalf("minted a fallback hash %q", got)
	}

	const live = "live-sidecar-fingerprint"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ModelsResponse{Models: []Model{{
			Name: ModelNemotron3, Ready: true, Fingerprint: live,
		}}})
	}))
	defer srv.Close()
	t.Setenv("DIARIZE_URL", srv.URL)
	ctx := diarizeOnContext()
	if Digest(ctx) != live {
		t.Fatalf("sidecar digest %q", Digest(ctx))
	}
	ml := useRecordML(t)
	withEnqueueReader(t, store)
	if err := EnqueueAgain(ctx, db.New(nil), testVideoID(), missing); err != nil {
		t.Fatal(err)
	}
	if len(ml.requeued) != 1 || ml.requeued[0].InputHash != kept || ml.requeued[0].ModelDigest != ModelNemotron3 || ml.requeued[0].ModelDigest == live {
		t.Fatalf("missing file key %+v", ml.requeued)
	}
}

func TestReadableFileKeepsFileHash(t *testing.T) {
	path, want := writeMediaFile(t)
	hash := "file-sha"
	other := filepath.Join(t.TempDir(), "nope.mp4")
	store := &fakeEnqueueDB{
		video:    &db.Video{VideoPath: &path, FileHash: &hash, Src: "https://example.test/video"},
		turns:    &db.GetSpeakerTurnsRow{SourceFingerprint: "kept-source-fingerprint"},
		turnsErr: errors.New("turns should not be required when the file reads"),
	}
	got, err := mediaFingerprint(context.Background(), store, testVideoID(), other)
	if err != nil || got != want {
		t.Fatalf("got %q err %v want %q", got, err, want)
	}
	direct, err := mediaFingerprint(context.Background(), &fakeEnqueueDB{videoErr: errors.New("video lookup")}, testVideoID(), path)
	if err != nil || direct != want {
		t.Fatalf("direct %q err %v", direct, err)
	}
}

func TestUnknownVideoDoesNotMintFingerprint(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.mp4")
	store := &fakeEnqueueDB{videoErr: pgx.ErrNoRows, turnsErr: errors.New("turns lookup")}
	got, err := mediaFingerprint(context.Background(), store, testVideoID(), missing)
	if err != nil || got != "" {
		t.Fatalf("unknown video got %q err %v", got, err)
	}
	sentinel := errors.New("db down")
	_, err = mediaFingerprint(context.Background(), &fakeEnqueueDB{videoErr: sentinel}, testVideoID(), missing)
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	blank := "  "
	hash := "file-sha"
	got, err = mediaFingerprint(context.Background(), &fakeEnqueueDB{
		video: &db.Video{FileHash: &hash, Src: "https://example.test/video"},
		turns: &db.GetSpeakerTurnsRow{SourceFingerprint: blank},
	}, testVideoID(), missing)
	if err != nil || got != "" || strings.Contains(got, "db-sha256:") || strings.Contains(got, "source:") {
		t.Fatalf("blank source minted %q err %v", got, err)
	}

	ctx := diarizeOnContext()
	withEnqueueReader(t, &fakeEnqueueDB{videoErr: pgx.ErrNoRows})
	if err := EnqueueAgain(ctx, db.New(nil), testVideoID(), missing); err == nil || !strings.Contains(err.Error(), "no video file") {
		t.Fatal(err)
	}
}

func TestBlankAnalysisFingerprintDoesNotEnqueue(t *testing.T) {
	ctx := diarizeOnContext()
	path, mediaFP := writeMediaFile(t)
	store := &fakeEnqueueDB{
		policy: diarizeRegionPolicy,
		turns: &db.GetSpeakerTurnsRow{
			Fingerprint: "old-model-fingerprint", SourceFingerprint: mediaFP,
			Turns: []byte(`[{"start":0,"end":1.5,"speaker":"speaker_0"}]`),
		},
	}
	ml := useRecordML(t)
	withEnqueueReader(t, store)
	var stamped string
	prev := stampSpeakerAnalysis
	stampSpeakerAnalysis = func(context.Context, *db.Queries, pgtype.UUID, string) error {
		stamped = diarizeRegionPolicy
		return nil
	}
	t.Cleanup(func() { stampSpeakerAnalysis = prev })
	if err := EnqueueIfMissing(ctx, db.New(nil), testVideoID(), path); err != nil {
		t.Fatal(err)
	}
	if stamped != diarizeRegionPolicy || len(ml.enqueued) != 0 || len(ml.requeued) != 0 {
		t.Fatalf("stamped %q enqueue %+v requeue %+v", stamped, ml.enqueued, ml.requeued)
	}
}

func TestDifferentAnalysisPolicyStillEnqueues(t *testing.T) {
	ctx := diarizeOnContext()
	path, mediaFP := writeMediaFile(t)
	store := &fakeEnqueueDB{
		policy: diarizeRegionPolicy,
		turns: &db.GetSpeakerTurnsRow{
			Fingerprint: "old-model-fingerprint", SourceFingerprint: mediaFP, AnalysisFingerprint: "other-policy",
			Turns: []byte(`[{"start":0,"end":1.5,"speaker":"speaker_0"}]`),
		},
	}
	ml := useRecordML(t)
	withEnqueueReader(t, store)
	if err := EnqueueIfMissing(ctx, db.New(nil), testVideoID(), path); err != nil {
		t.Fatal(err)
	}
	if len(ml.enqueued) != 1 || len(ml.requeued) != 0 {
		t.Fatalf("enqueue %+v requeue %+v", ml.enqueued, ml.requeued)
	}
	if ml.enqueued[0].InputHash != mediaFP+":"+diarizeRegionPolicy {
		t.Fatalf("input hash %q", ml.enqueued[0].InputHash)
	}
}

func TestSpeakersCurrentSkipsEnqueueWithoutSidecar(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_ = json.NewEncoder(w).Encode(ModelsResponse{Models: []Model{{
			Name: ModelNemotron3, Ready: true, Fingerprint: "live-sidecar-fingerprint",
		}}})
	}))
	defer srv.Close()
	t.Setenv("DIARIZE_URL", srv.URL)
	ctx := diarizeOnContext()
	path, mediaFP := writeMediaFile(t)
	store := &fakeEnqueueDB{turns: &db.GetSpeakerTurnsRow{
		Fingerprint: "old-model-fingerprint", SourceFingerprint: mediaFP,
		Turns: []byte(`[{"start":0,"end":1.5,"speaker":"speaker_0"}]`),
	}}
	ml := useRecordML(t)
	withEnqueueReader(t, store)
	if err := EnqueueIfMissing(ctx, db.New(nil), testVideoID(), path); err != nil {
		t.Fatal(err)
	}
	if hits != 0 || len(ml.enqueued) != 0 || len(ml.requeued) != 0 {
		t.Fatalf("hits %d enqueue %+v", hits, ml.enqueued)
	}
}

type fakeEnqueueDB struct {
	video    *db.Video
	videoErr error
	turns    *db.GetSpeakerTurnsRow
	turnsErr error
	policy   string
}

func (f *fakeEnqueueDB) GetVideoByID(context.Context, pgtype.UUID) (*db.Video, error) {
	if f.videoErr != nil {
		return nil, f.videoErr
	}
	return f.video, nil
}

func (f *fakeEnqueueDB) AnalysisFingerprint() string { return f.policy }

func (f *fakeEnqueueDB) GetSpeakerTurns(context.Context, pgtype.UUID) (*db.GetSpeakerTurnsRow, error) {
	if f.turnsErr != nil {
		return nil, f.turnsErr
	}
	if f.turns == nil {
		return nil, pgx.ErrNoRows
	}
	return f.turns, nil
}

type recordML struct {
	enqueued   []plugin.Job
	requeued   []plugin.Job
	skipInsert bool
}

func (m *recordML) Enqueue(_ context.Context, job plugin.Job) (string, error) {
	if m.skipInsert {
		return "", nil
	}
	m.enqueued = append(m.enqueued, job)
	return "job-" + job.Kind, nil
}

func (m *recordML) Requeue(_ context.Context, job plugin.Job) (string, error) {
	m.requeued = append(m.requeued, job)
	return "", nil
}

func useRecordML(t *testing.T) *recordML {
	t.Helper()
	plugin.Reset()
	ml := &recordML{}
	plugin.Use(plugin.Set{ML: ml})
	t.Cleanup(plugin.Reset)
	return ml
}

func withEnqueueReader(t *testing.T, store enqueueDB) {
	t.Helper()
	prev := enqueueReader
	enqueueReader = func(*db.Queries) enqueueDB { return store }
	t.Cleanup(func() { enqueueReader = prev })
}

func diarizeOnContext() context.Context {
	return runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"diarize.model": ModelNemotron3, "audio_events.model": "off"})
}

func TestEnqueueOutcomeWhenStubInsertsNothing(t *testing.T) {
	ctx := diarizeOnContext()
	path, _ := writeMediaFile(t)
	ml := useRecordML(t)
	ml.skipInsert = true
	withEnqueueReader(t, &fakeEnqueueDB{})
	out, err := EnqueueIfMissingOutcome(ctx, db.New(nil), testVideoID(), path)
	if err != nil {
		t.Fatal(err)
	}
	if out.JobID != "" || out.Status == "queued" || out.Status == "already_queued" {
		t.Fatalf("queued without a job: %+v", out)
	}
	if out.Status != "skipped" || out.Reason == "" {
		t.Fatalf("outcome %+v", out)
	}
	if len(ml.enqueued) != 0 || len(ml.requeued) != 0 {
		t.Fatalf("stub inserted %+v", ml.enqueued)
	}
	queued := out.JobID != "" && (out.Status == "queued" || out.Status == "already_queued")
	if queued {
		t.Fatal("mcp queued would be true")
	}
}

func TestDiarizeEnqueueDoesNotCreateAudioEventsPrerequisite(t *testing.T) {
	if Priority != 450 || Priority < 200 {
		t.Fatalf("diarize backfill priority %d", Priority)
	}
	if audioevents.Priority != 420 || audioevents.Priority < 200 {
		t.Fatalf("audio backfill priority %d", audioevents.Priority)
	}
	if RunnablePriority >= 200 || audioevents.RunnablePriority >= 200 {
		t.Fatal("runnable priority is parked")
	}
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{
		"diarize.model":      ModelNemotron3,
		"audio_events.model": audioevents.ModelYAMNet,
	})
	path, _ := writeMediaFile(t)
	ml := useRecordML(t)
	withEnqueueReader(t, &fakeEnqueueDB{})
	out, err := EnqueueIfMissingOutcome(ctx, db.New(noopAudioDB{}), testVideoID(), path)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "queued" || out.JobID == "" || out.Priority != RunnablePriority || out.Priority >= 200 {
		t.Fatalf("diarize outcome %+v", out)
	}
	if len(out.Prereq) != 0 {
		t.Fatalf("prereq %+v", out.Prereq)
	}
	var dia *plugin.Job
	for i := range ml.enqueued {
		if ml.enqueued[i].Kind == plugin.KindDiarize {
			job := ml.enqueued[i]
			dia = &job
		}
	}
	if len(ml.enqueued) != 1 {
		t.Fatalf("unexpected prerequisite jobs %+v", ml.enqueued)
	}
	if dia == nil || dia.Priority != RunnablePriority || dia.Priority >= 200 {
		t.Fatalf("diarize job %+v", ml.enqueued)
	}

	backfill := useRecordML(t)
	if err = audioevents.EnqueueForFile(ctx, db.New(noopAudioDB{}), testVideoID(), path, audioevents.ModelYAMNet); err != nil {
		t.Fatal(err)
	}
	if len(backfill.enqueued) != 1 || backfill.enqueued[0].Priority != audioevents.Priority || backfill.enqueued[0].Kind != plugin.KindAudioEvents {
		t.Fatalf("backfill job %+v", backfill.enqueued)
	}
}

func TestEnqueueOnDemandUsesRunnablePriority(t *testing.T) {
	ctx := diarizeOnContext()
	path, _ := writeMediaFile(t)
	ml := useRecordML(t)
	withEnqueueReader(t, &fakeEnqueueDB{})
	out, err := EnqueueOnDemand(ctx, db.New(noopAudioDB{}), testVideoID(), path)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "queued" || out.Priority != RunnablePriority || out.Priority >= 200 {
		t.Fatalf("demand %+v", out)
	}
	if len(ml.requeued) != 1 || ml.requeued[0].Kind != plugin.KindDiarize || ml.requeued[0].Priority != RunnablePriority {
		t.Fatalf("requeue %+v", ml.requeued)
	}
	if len(out.Prereq) != 0 {
		t.Fatalf("prereq %+v", out.Prereq)
	}
}

func TestEnqueueAgainKeepsParkedPriority(t *testing.T) {
	ctx := diarizeOnContext()
	path, _ := writeMediaFile(t)
	ml := useRecordML(t)
	withEnqueueReader(t, &fakeEnqueueDB{})
	if err := EnqueueAgain(ctx, db.New(nil), testVideoID(), path); err != nil {
		t.Fatal(err)
	}
	if len(ml.requeued) != 1 || ml.requeued[0].Priority != Priority || ml.requeued[0].Priority < 200 {
		t.Fatalf("again %+v", ml.requeued)
	}
	if len(ml.enqueued) != 0 {
		t.Fatalf("again inserted %+v", ml.enqueued)
	}
}

// noopAudioDB answers the audio-event reads EnqueueIfMissingOutcome makes.
// No event set exists, so a job is inserted.
type noopAudioDB struct{}

func (noopAudioDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (noopAudioDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (noopAudioDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if strings.Contains(sql, "EXISTS") {
		return boolRow{v: false}
	}
	return errRow{err: pgx.ErrNoRows}
}

func (noopAudioDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }

type boolRow struct{ v bool }

func (r boolRow) Scan(dest ...any) error {
	if len(dest) != 1 {
		return errors.New("scan")
	}
	ptr, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("bool scan %T", dest[0])
	}
	*ptr = r.v
	return nil
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

func testVideoID() pgtype.UUID {
	id := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	return pgtype.UUID{Bytes: [16]byte(id), Valid: true}
}

func writeMediaFile(t *testing.T) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, []byte("not-a-real-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp, err := audioevents.FingerprintFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, fp
}
