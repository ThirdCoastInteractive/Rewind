package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

// ListStitchEditorProjectsForLibrary lists editor grants for the library.
// Archived projects are omitted unless includeArchived is true.
func (q *Queries) ListStitchEditorProjectsForLibrary(ctx context.Context, arg *ListStitchEditorProjectsParams, includeArchived bool) ([]*ListStitchEditorProjectsRow, error) {
	if q == nil || q.db == nil || arg == nil {
		return nil, fmt.Errorf("stitch editor list unavailable")
	}
	query := ""
	if arg.Query != nil {
		query = *arg.Query
	}
	rows, err := q.ListStitchEditorProjectsForLibraryQuery(ctx, &ListStitchEditorProjectsForLibraryQueryParams{
		UserID:   arg.UserID,
		Column2:  arg.FolderMode,
		FolderID: arg.FolderID,
		Column4:  query,
		Offset:   arg.PageOffset,
		Limit:    arg.PageLimit,
		Column7:  includeArchived,
	})
	if err != nil {
		return nil, err
	}
	items := make([]*ListStitchEditorProjectsRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		item := new(ListStitchEditorProjectsRow)
		*item = ListStitchEditorProjectsRow(*row)
		items = append(items, item)
	}
	return items, nil
}

// StitchArchivedProjectIDs returns the subset of ids that are archived.
// Keys are pgtype.UUID.String() values.
func (q *Queries) StitchArchivedProjectIDs(ctx context.Context, ids []pgtype.UUID) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 || q == nil || q.db == nil {
		return out, nil
	}
	found, err := q.StitchArchivedProjectIDsQuery(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range found {
		if id.Valid {
			out[id.String()] = true
		}
	}
	return out, nil
}
