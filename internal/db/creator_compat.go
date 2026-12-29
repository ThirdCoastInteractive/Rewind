package db

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

// GetCreator preserves the legacy Creator model API while reading the tsvector
// column through text, which pgx can decode into Creator.Search.
func (q *Queries) GetCreator(ctx context.Context, id pgtype.UUID) (*Creator, error) {
	row, err := q.GetCreatorHistorical(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Creator{
		ID:              row.ID,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
		Name:            row.Name,
		Notes:           row.Notes,
		Search:          row.Search,
		ArchivedAt:      row.ArchivedAt,
		AutoAnalyze:     row.AutoAnalyze,
		AnalyzePriority: row.AnalyzePriority,
		Analyses:        row.Analyses,
	}, nil
}
