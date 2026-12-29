package ingest

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoid"
)

// ingestSourceDB is the enqueue idempotency store. A normalized x.com URL
// and job type map to one ingest row.
type ingestSourceDB interface {
	Find(ctx context.Context, normalizedURL, kind string, downloadID pgtype.UUID) (*db.EnqueueIngestJobRow, error)
	Create(ctx context.Context, job *db.DownloadJob, normalizedURL, kind string) (*db.EnqueueIngestJobRow, error)
}

type queryIngestDB struct {
	q *db.Queries
}

func (a queryIngestDB) Find(ctx context.Context, normalizedURL, kind string, downloadID pgtype.UUID) (*db.EnqueueIngestJobRow, error) {
	return a.q.FindIngestJobByNormalizedURL(ctx, normalizedURL, kind, downloadID)
}

func (a queryIngestDB) Create(ctx context.Context, job *db.DownloadJob, normalizedURL, kind string) (*db.EnqueueIngestJobRow, error) {
	return a.q.EnqueueIngestJob(ctx, job.ID)
}

// EnqueueForDownload inserts one ingest job for a finished download.
// The same normalized x.com / twitter URL and job type returns the existing
// ingest row instead of inserting a second one.
func EnqueueForDownload(ctx context.Context, q *db.Queries, job *db.DownloadJob) (*db.EnqueueIngestJobRow, error) {
	if q == nil {
		return nil, errors.New("missing queries")
	}
	return enqueueForDownload(ctx, queryIngestDB{q: q}, job)
}

func enqueueForDownload(ctx context.Context, store ingestSourceDB, job *db.DownloadJob) (*db.EnqueueIngestJobRow, error) {
	if store == nil || job == nil {
		return nil, errors.New("missing ingest enqueue")
	}
	kind := strings.TrimSpace(job.Kind)
	if kind == "" {
		kind = "video"
	}
	norm, canon, err := videoid.NormalizeSourceURL(job.URL)
	if err != nil || strings.TrimSpace(norm) == "" {
		norm = strings.TrimSpace(job.URL)
		canon = ""
	}
	if canon == "x.com" && norm != "" {
		existing, findErr := store.Find(ctx, norm, kind, job.ID)
		if findErr == nil && existing != nil && existing.ID.Valid {
			slog.Info("ingest already exists for source", "url", norm, "kind", kind, "ingest_job_id", existing.ID.String())
			return existing, nil
		}
		if findErr != nil && !errors.Is(findErr, pgx.ErrNoRows) {
			return nil, findErr
		}
	}
	return store.Create(ctx, job, norm, kind)
}
