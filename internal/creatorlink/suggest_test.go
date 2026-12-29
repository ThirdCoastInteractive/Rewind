package creatorlink

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type legacySuggestionStore struct {
	suggestion *db.CreatorSuggestion
	status     string
}

func (f *legacySuggestionStore) GetCreatorSuggestion(context.Context, pgtype.UUID) (*db.CreatorSuggestion, error) {
	return f.suggestion, nil
}

func (f *legacySuggestionStore) SetCreatorSuggestionStatus(_ context.Context, in *db.SetCreatorSuggestionStatusParams) error {
	f.status = in.Status
	return nil
}

func TestLegacyAcceptRequiresCreatorsReviewAndNeverMutates(t *testing.T) {
	f := &legacySuggestionStore{suggestion: &db.CreatorSuggestion{Status: "pending"}}
	if _, err := Accept(context.Background(), f, pgtype.UUID{}); !errors.Is(err, ErrReviewInCreators) {
		t.Fatalf("Accept error = %v, want review-in-Creators error", err)
	}
	if f.status != "" {
		t.Fatalf("legacy Accept changed suggestion status to %q", f.status)
	}
}

func TestDismissLegacySuggestionDoesNotApplyGrouping(t *testing.T) {
	f := &legacySuggestionStore{suggestion: &db.CreatorSuggestion{Status: "pending"}}
	if err := Dismiss(context.Background(), f, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	if f.status != "dismissed" {
		t.Fatalf("status = %q, want dismissed", f.status)
	}
}
