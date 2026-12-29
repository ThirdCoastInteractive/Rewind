package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

type ListOwnedStitchProjectsParams struct {
	UserID       pgtype.UUID
	FolderMode   string
	FolderID     pgtype.UUID
	TitleLike    string
	ArchivedMode string
}

type ListOwnedStitchProjectsRow struct {
	CreatedByAgent string
	ID             pgtype.UUID
	Title          string
	FolderID       pgtype.UUID
	Revision       int64
	Width          *string
	Height         *string
	Segments       []byte
	Archived       bool
	UpdatedAt      pgtype.Timestamptz
}

// ListOwnedStitchProjects lists one owner's projects for MCP filters that
// ListStitchProjects cannot express. TitleLike is an ILIKE pattern or empty.
func (q *Queries) ListOwnedStitchProjects(ctx context.Context, arg *ListOwnedStitchProjectsParams) ([]*ListOwnedStitchProjectsRow, error) {
	if q == nil || arg == nil {
		return nil, fmt.Errorf("missing stitch project list")
	}
	rows, err := q.ListOwnedStitchProjectsQuery(ctx, &ListOwnedStitchProjectsQueryParams{
		CreatedBy: arg.UserID,
		Column2:   arg.FolderMode,
		FolderID:  arg.FolderID,
		Column4:   arg.TitleLike,
		Column5:   arg.ArchivedMode,
	})
	if err != nil {
		return nil, err
	}
	items := make([]*ListOwnedStitchProjectsRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		items = append(items, &ListOwnedStitchProjectsRow{
			CreatedByAgent: row.CreatedByAgent,
			ID:             row.ID,
			Title:          row.Title,
			FolderID:       row.FolderID,
			Revision:       row.Revision,
			Width:          nullableText(row.Column5),
			Height:         nullableText(row.Column6),
			Segments:       row.Column7,
			Archived:       asBool(row.Column8),
			UpdatedAt:      row.UpdatedAt,
		})
	}
	return items, nil
}

func nullableText(v any) *string {
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		return &t
	case *string:
		return t
	default:
		return nil
	}
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}
