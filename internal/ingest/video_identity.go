package ingest

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type ingestVideoLookup interface {
	GetVideoByIDAndTenant(context.Context, *db.GetVideoByIDAndTenantParams) (*db.Video, error)
	SelectVideoBySrc(context.Context, *db.SelectVideoBySrcParams) (*db.Video, error)
}

func selectIngestVideo(ctx context.Context, q ingestVideoLookup, linked pgtype.UUID, candidates []string) (*db.Video, error) {
	// The growing-capture watcher may already have published this job under a
	// legacy live URL. Final ingest must keep that row, its clips and transcripts
	// even when the extractor now supplies the canonical VOD URL.
	if linked.Valid {
		row, err := q.GetVideoByIDAndTenant(ctx, &db.GetVideoByIDAndTenantParams{ID: linked, TenantID: db.OSSTenant()})
		if err == nil {
			return row, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	for _, src := range candidates {
		row, err := q.SelectVideoBySrc(ctx, &db.SelectVideoBySrcParams{Src: src, TenantID: db.OSSTenant()})
		if err == nil {
			return row, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil
}
