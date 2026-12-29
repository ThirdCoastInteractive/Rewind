package db

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"
)

// FindIngestJobByNormalizedURL reuses active media ingest or completed work for
// this download only. Asset placeholders and older completed downloads cannot
// suppress final ingestion of new media. Missing is pgx.ErrNoRows.
// x.com and twitter.com compare equal after host canonicalization.
func (q *Queries) FindIngestJobByNormalizedURL(ctx context.Context, normalizedURL string, kind string, downloadID pgtype.UUID) (*EnqueueIngestJobRow, error) {
	row, err := q.FindIngestJobByNormalizedURLQuery(ctx, &FindIngestJobByNormalizedURLQueryParams{
		URL:           normalizedURL,
		Kind:          kind,
		DownloadJobID: downloadID,
	})
	if err != nil {
		return nil, err
	}
	return &EnqueueIngestJobRow{
		ID:            row.ID,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
		DownloadJobID: row.DownloadJobID,
		Status:        row.Status,
		Attempts:      row.Attempts,
		LastError:     row.LastError,
		StartedAt:     row.StartedAt,
		FinishedAt:    row.FinishedAt,
		AssetScope:    row.AssetScope,
	}, nil
}
