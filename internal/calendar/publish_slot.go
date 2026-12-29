package calendar

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ProjectPublishAt is the calendar time for one project.
// ok is false when the project has no publish time.
func ProjectPublishAt(ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID) (time.Time, bool, error) {
	if dbc == nil || dbc.Pool == nil || !project.Valid {
		return time.Time{}, false, nil
	}
	at, err := dbc.Queries(ctx).GetProjectPublishAt(ctx, project)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	if !at.Valid {
		return time.Time{}, false, nil
	}
	return at.Time, true, nil
}

// SameMinute reports whether two times fall in the same America/Chicago minute.
func SameMinute(a, b time.Time) bool { return sameMinute(a, b) }
