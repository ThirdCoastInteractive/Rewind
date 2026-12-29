package ingest

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type memIngestRow struct {
	norm string
	kind string
	row  *db.EnqueueIngestJobRow
}

type memIngestDB struct {
	rows []memIngestRow
}

func (m *memIngestDB) Find(_ context.Context, normalizedURL, kind string, downloadID pgtype.UUID) (*db.EnqueueIngestJobRow, error) {
	for _, saved := range m.rows {
		if saved.norm == normalizedURL && saved.kind == kind && (saved.row.DownloadJobID == downloadID || saved.row.Status == db.JobStatusQueued || saved.row.Status == db.JobStatusProcessing) {
			return saved.row, nil
		}
	}
	return nil, pgx.ErrNoRows
}

func (m *memIngestDB) Create(_ context.Context, job *db.DownloadJob, normalizedURL, kind string) (*db.EnqueueIngestJobRow, error) {
	row := &db.EnqueueIngestJobRow{ID: job.ID, DownloadJobID: job.ID, Status: db.JobStatusQueued}
	m.rows = append(m.rows, memIngestRow{norm: normalizedURL, kind: kind, row: row})
	return row, nil
}

func mustJobID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEnqueueSameXURLOnce(t *testing.T) {
	store := &memIngestDB{}
	ctx := context.Background()
	firstID := mustJobID(t, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	secondID := mustJobID(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	twitter := "https://twitter.com/Breaking911/status/2009472976463495257?s=20&t=abc"
	canonical := "https://x.com/Breaking911/status/2009472976463495257"

	first, err := enqueueForDownload(ctx, store, &db.DownloadJob{ID: firstID, URL: twitter, Kind: "video"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := enqueueForDownload(ctx, store, &db.DownloadJob{ID: secondID, URL: canonical, Kind: "video"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.ID.Valid || first.ID != second.ID {
		t.Fatalf("same x.com URL created two ingest jobs: %v and %v", first.ID, second.ID)
	}
	if len(store.rows) != 1 {
		t.Fatalf("inserts = %d, want 1", len(store.rows))
	}
	again, err := enqueueForDownload(ctx, store, &db.DownloadJob{ID: secondID, URL: twitter, Kind: "video"})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || len(store.rows) != 1 {
		t.Fatalf("third enqueue created a row: id %v rows %d", again.ID, len(store.rows))
	}

	metaID := mustJobID(t, "cccccccc-cccc-cccc-cccc-cccccccccccc")
	meta, err := enqueueForDownload(ctx, store, &db.DownloadJob{ID: metaID, URL: canonical, Kind: "metadata"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.ID == first.ID || len(store.rows) != 2 {
		t.Fatalf("different job type should be its own ingest job: id %v rows %d", meta.ID, len(store.rows))
	}
}

func TestEnqueueSameXURLFindError(t *testing.T) {
	store := errIngestDB{err: errors.New("db down")}
	_, err := enqueueForDownload(context.Background(), store, &db.DownloadJob{URL: "https://x.com/foo/status/1", Kind: "video"})
	if err == nil || !errors.Is(err, store.err) {
		t.Fatalf("find error = %v", err)
	}
}

func TestCompletedDownloadDoesNotSuppressNewMedia(t *testing.T) {
	store := &memIngestDB{}
	ctx := context.Background()
	firstJob := &db.DownloadJob{ID: mustJobID(t, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"), URL: "https://x.com/foo/status/1", Kind: "video"}
	first, err := enqueueForDownload(ctx, store, firstJob)
	if err != nil {
		t.Fatal(err)
	}
	first.Status = db.JobStatusSucceeded
	again, err := enqueueForDownload(ctx, store, firstJob)
	if err != nil || again.ID != first.ID {
		t.Fatalf("same download lost idempotency: %v %v", again, err)
	}
	next, err := enqueueForDownload(ctx, store, &db.DownloadJob{ID: mustJobID(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"), URL: firstJob.URL, Kind: "video"})
	if err != nil || next.ID == first.ID || len(store.rows) != 2 {
		t.Fatalf("new download was skipped: %v %v", next, err)
	}
}

type errIngestDB struct{ err error }

func (e errIngestDB) Find(context.Context, string, string, pgtype.UUID) (*db.EnqueueIngestJobRow, error) {
	return nil, e.err
}

func (e errIngestDB) Create(context.Context, *db.DownloadJob, string, string) (*db.EnqueueIngestJobRow, error) {
	return nil, errors.New("create should not run")
}
