package content

import (
	"bytes"
	"context"

	"thirdcoast.systems/rewind/internal/db"
)

func listStitchLibraryProjects(ctx context.Context, q *db.Queries, base *db.ListStitchProjectsParams, page int, includeGrants bool) ([]*db.ListStitchProjectsRow, bool, error) {
	if !includeGrants {
		projects, err := q.ListStitchProjects(ctx, base)
		if err != nil {
			return nil, false, err
		}
		hasNext := len(projects) > stitchLibraryPageSize
		if hasNext {
			projects = projects[:stitchLibraryPageSize]
		}
		return projects, hasNext, nil
	}
	offset := (page - 1) * stitchLibraryPageSize
	need := int32(offset + stitchLibraryPageSize + 1)
	ownedArgs := *base
	ownedArgs.PageOffset = 0
	ownedArgs.PageLimit = need
	owned, err := q.ListStitchProjects(ctx, &ownedArgs)
	if err != nil {
		return nil, false, err
	}
	sharedRows, err := q.ListStitchEditorProjectsForLibrary(ctx, &db.ListStitchEditorProjectsParams{
		UserID:     base.UserID,
		FolderMode: base.FolderMode,
		FolderID:   base.FolderID,
		Query:      base.Query,
		PageOffset: 0,
		PageLimit:  need,
	}, base.IncludeArchived)
	if err != nil {
		return nil, false, err
	}
	shared := make([]*db.ListStitchProjectsRow, 0, len(sharedRows))
	for _, row := range sharedRows {
		shared = append(shared, stitchEditorProjectRow(row))
	}
	pageRows, hasNext := mergeStitchLibraryPage(owned, shared, offset, stitchLibraryPageSize)
	return pageRows, hasNext, nil
}

func stitchEditorProjectRow(row *db.ListStitchEditorProjectsRow) *db.ListStitchProjectsRow {
	if row == nil {
		return nil
	}
	return &db.ListStitchProjectsRow{
		ID:            row.ID,
		Title:         row.Title,
		Format:        row.Format,
		Quality:       row.Quality,
		Segments:      row.Segments,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
		CreatedBy:     row.CreatedBy,
		FolderID:      row.FolderID,
		CreatedByName: row.CreatedByName,
		FolderName:    row.FolderName,
		Description:   row.Description,
		Tags:          row.Tags,
	}
}

// mergeStitchLibraryPage merges two updated_at-desc lists and drops a shared
// row whose id is already owned. offset/limit select one library page.
func mergeStitchLibraryPage(owned, shared []*db.ListStitchProjectsRow, offset, limit int) ([]*db.ListStitchProjectsRow, bool) {
	seen := make(map[[16]byte]struct{}, len(owned))
	for _, row := range owned {
		if row != nil && row.ID.Valid {
			seen[row.ID.Bytes] = struct{}{}
		}
	}
	merged := make([]*db.ListStitchProjectsRow, 0, len(owned)+len(shared))
	i, j := 0, 0
	for i < len(owned) || j < len(shared) {
		if i < len(owned) && (j >= len(shared) || stitchRowBefore(owned[i], shared[j])) {
			if owned[i] != nil {
				merged = append(merged, owned[i])
			}
			i++
			continue
		}
		row := shared[j]
		j++
		if row == nil || !row.ID.Valid {
			continue
		}
		if _, ok := seen[row.ID.Bytes]; ok {
			continue
		}
		seen[row.ID.Bytes] = struct{}{}
		merged = append(merged, row)
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(merged) {
		return nil, false
	}
	hasNext := offset+limit < len(merged)
	end := offset + limit
	if end > len(merged) {
		end = len(merged)
	}
	return merged[offset:end], hasNext
}

func stitchRowBefore(a, b *db.ListStitchProjectsRow) bool {
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	if !a.UpdatedAt.Time.Equal(b.UpdatedAt.Time) {
		return a.UpdatedAt.Time.After(b.UpdatedAt.Time)
	}
	return bytes.Compare(a.ID.Bytes[:], b.ID.Bytes[:]) < 0
}
