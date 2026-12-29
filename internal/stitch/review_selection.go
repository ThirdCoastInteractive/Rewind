package stitch

import (
	"bytes"
	"context"
	"slices"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type ReviewSelectionItem struct {
	ID      pgtype.UUID
	Version string
}

// ApplyReviewSelection commits every decision and its feedback together.
// The single-project path retains the same revision checks, marks and events.
func ApplyReviewSelection(ctx context.Context, q *db.Queries, actor pgtype.UUID, items []ReviewSelectionItem, action ReviewAction, issues []string, extra string) error {
	if len(items) == 0 || len(items) > 1000 || !actor.Valid {
		return ErrReviewConflict
	}
	var note string
	var categories []string
	switch action {
	case ActionClearReview:
		var err error
		note, err = ComposeReviewNote(issues, extra)
		if err != nil {
			return err
		}
		for _, category := range []string{"bad_thumbnail", "weak_title"} {
			if slices.Contains(issues, category) {
				categories = append(categories, category)
			}
		}
		if slices.Contains(issues, "crop") {
			categories = append(categories, "framing")
		}
	case ActionDrop:
		if len(issues) != 0 || extra != "" {
			return ErrReviewConflict
		}
	default:
		return ErrReviewConflict
	}

	// Concurrent selections can overlap. Acquire project locks in the same order.
	slices.SortFunc(items, func(a, b ReviewSelectionItem) int {
		return bytes.Compare(a.ID.Bytes[:], b.ID.Bytes[:])
	})
	for i, item := range items {
		if !item.ID.Valid || item.Version == "" || (i > 0 && items[i-1].ID == item.ID) {
			return ErrReviewConflict
		}
	}
	locked, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, item := range items {
		result, err := ReviewGalleryAction(ctx, locked, item.ID, actor, item.Version, action, note)
		if err != nil {
			return err
		}
		if !result.Changed {
			return ErrReviewConflict
		}
		if len(categories) > 0 && plugin.LiveIngest() == nil {
			if err := locked.CategorizeGalleryFeedback(ctx, &db.CategorizeGalleryFeedbackParams{ProjectID: item.ID, Categories: categories}); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}
