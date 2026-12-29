package stitch

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ClaimToken uses the nil UUID for in-process clients without bearer tokens.
// Claims also require the same owning account and the unique claim ID.
func ClaimToken(token pgtype.UUID) pgtype.UUID {
	if !token.Valid {
		return pgtype.UUID{Valid: true}
	}
	return token
}

// CheckClipClaim requires the caller to hold the source lock through clip insertion. A claim UUID also
// distinguishes workers sharing the same Rewind token.
func CheckClipClaim(ctx context.Context, q *db.Queries, user, token, vid pgtype.UUID, start, end float64, claimID string) error {
	args := &db.GetOverlappingRangeClaimParams{VideoID: vid, RangeStart: start, RangeEnd: end}
	if claimID != "" {
		id, err := parseUUID(claimID)
		if err != nil {
			return err
		}

		claim, err := q.GetActiveRangeClaim(ctx, &db.GetActiveRangeClaimParams{ID: id, VideoID: vid, UserID: user, TokenID: ClaimToken(token)})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("claim expired or inaccessible")
		}
		if err != nil {
			return err
		}
		if start < claim.StartSeconds || end > claim.EndSeconds {
			return fmt.Errorf("clip must fit inside the claimed range")
		}
		args.ExceptID = id
	}
	conflict, err := q.GetOverlappingRangeClaim(ctx, args)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("range claimed by %q until %s. Pass your claim_id or choose another range", conflict.Owner, conflict.ExpiresAt.Time.UTC())
}
