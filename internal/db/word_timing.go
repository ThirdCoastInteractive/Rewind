package db

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// WalkWordTimingCandidates streams the sqlc query. Collecting all of its rows
// would keep the entire archive's cue JSON in memory until the scan finished.
// Visit must not issue another query on this connection.
func (q *Queries) WalkWordTimingCandidates(ctx context.Context, videoID pgtype.UUID, visit func(ListWordTimingCandidatesRow)) error {
	rows, err := q.db.Query(ctx, listWordTimingCandidates, videoID)
	if err != nil {
		return err
	}
	var r ListWordTimingCandidatesRow
	_, err = pgx.ForEachRow(rows, []any{&r.ID, &r.Title, &r.Held, &r.PlayableThrough, &r.DurationSeconds, &r.VideoPath, &r.IngestOpen, &r.HasTranscript, &r.Cues}, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		visit(r)
		return nil
	})
	return err
}
