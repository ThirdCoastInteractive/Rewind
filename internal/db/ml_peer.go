package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// HigherPriorityMLPeer returns the most urgent runnable peer among kinds.
// ok is false when none is waiting. A peer is queued, due now, dependency-ready,
// a lower priority number, and a kind that is not cooled. A retry_wait row is
// not a peer, and neither is a queued job whose dependencies are not stored.
func HigherPriorityMLPeer(ctx context.Context, q *Queries, kinds []string, priority int32) (id, kind string, ok bool, err error) {
	if q == nil || q.db == nil || len(kinds) == 0 {
		return "", "", false, nil
	}
	row, err := q.HigherPriorityMLPeer(ctx, &HigherPriorityMLPeerParams{Column1: kinds, Priority: priority})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if row == nil || row.JID == "" || row.Kind == "" {
		return "", "", false, nil
	}
	return row.JID, row.Kind, true, nil
}
