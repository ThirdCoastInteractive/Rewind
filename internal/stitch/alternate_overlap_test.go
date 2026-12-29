package stitch

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Exercise the same-work decision through the generated queries without
// modifying any saved projects.
type overlapTestTx struct {
	pgx.Tx
	state    string
	other    pgtype.UUID
	recorded string
}

func (tx *overlapTestTx) QueryRow(context.Context, string, ...any) pgx.Row { return tx }
func (tx *overlapTestTx) Scan(dest ...any) error {
	if tx.state == "" {
		return pgx.ErrNoRows
	}
	*dest[0].(*pgtype.UUID) = tx.other
	*dest[2].(*string) = tx.state
	*dest[3].(*int64) = 123
	return nil
}
func (tx *overlapTestTx) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	tx.recorded = args[0].(string)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func TestAlternateSameWorkGuard(t *testing.T) {
	project := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	after := Document{Segments: []Segment{{Type: "video", VideoID: "v", DurationUS: 500}}}
	agent := Actor{ID: "agent:test", Kind: "agent"}
	user := Actor{ID: "editor", Kind: "user"}
	plan := &AlternateCut{Project: project, Other: other, OverlapUS: 123}
	for _, tc := range []struct {
		name, state string
		actor       Actor
		plan        *AlternateCut
		allow       bool
	}{
		{"ordinary agent blocked", "overlap_needs_override", agent, nil, false},
		{"editor manual edit", "overlap_needs_override", user, nil, true},
		{"editor confirmation", "overlap_needs_override", user, plan, true},
		{"forwarded approval", "overlap_needs_override", agent, plan, true},
		{"different duration", "overlap_needs_override", agent, &AlternateCut{Other: other, OverlapUS: 124}, false},
		{"different project", "overlap_needs_override", agent, &AlternateCut{Other: project, OverlapUS: 123}, false},
		{"duplicate agent", "existing_work", agent, plan, false},
		{"duplicate human", "existing_work", user, plan, false},
		{"no longer overlaps", "", agent, plan, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &overlapTestTx{state: tc.state, other: other}
			err := checkSameWork(t.Context(), tx, project, Document{}, after, tc.actor, tc.plan)
			if tc.allow {
				if err != nil || tx.recorded != tc.actor.ID {
					t.Fatalf("actor=%q err=%v", tx.recorded, err)
				}
			} else if err == nil || tx.recorded != "" {
				t.Fatalf("unexpected approval for %q", tx.recorded)
			}
			if tc.state == "existing_work" {
				var same *SameWorkError
				if !errors.As(err, &same) || same.State != "existing_work" {
					t.Fatal(err)
				}
			}
		})
	}
}
