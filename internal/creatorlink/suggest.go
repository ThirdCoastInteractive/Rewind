package creatorlink

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// SuggestionDB is the legacy store required to dismiss an old nomination.
type SuggestionDB interface {
	GetCreatorSuggestion(ctx context.Context, id pgtype.UUID) (*db.CreatorSuggestion, error)
	SetCreatorSuggestionStatus(ctx context.Context, arg *db.SetCreatorSuggestionStatusParams) error
}

// ErrSuggestionNotPending is returned when the nomination is missing or not open.
var ErrSuggestionNotPending = errors.New("creator suggestion is not pending")

// ErrReviewInCreators marks legacy acceptance routes that must open the unified
// Creators review flow instead of applying stale nominations.
var ErrReviewInCreators = errors.New("review this channel grouping in Creators")

// Accept disables the legacy mutation path. Exact suggestions must be reviewed
// with current channel snapshots in the unified Creators editor.
func Accept(context.Context, SuggestionDB, pgtype.UUID) (pgtype.UUID, error) {
	return pgtype.UUID{}, ErrReviewInCreators
}

// Dismiss marks an old nomination dismissed without changing channel membership.
func Dismiss(ctx context.Context, q SuggestionDB, id pgtype.UUID) error {
	sug, err := q.GetCreatorSuggestion(ctx, id)
	if err != nil || sug == nil || sug.Status != "pending" {
		return ErrSuggestionNotPending
	}
	return q.SetCreatorSuggestionStatus(ctx, &db.SetCreatorSuggestionStatusParams{
		Status: "dismissed",
		ID:     sug.ID,
	})
}
