package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/stitch"
)

type editorialCreatorKey struct{}

// Agent labels describe editorial provenance. Authorization always uses the
// authenticated account and token, even if two clients use the same label.
func clippingAgent(ctx context.Context) string {
	if label, ok := ctx.Value(editorialCreatorKey{}).(string); ok && label != "" {
		return label
	}
	actor := ActorFrom(ctx)
	name := strings.ToLower(strings.TrimSpace(actor.ClientName))
	if name == "mcp" && actor.TokenName != "unnamed" {
		name = strings.ToLower(strings.TrimSpace(actor.TokenName))
	}
	if strings.HasPrefix(name, "codex") {
		return "codex"
	}
	if name == "" || name == "manual" || !validClaimOwner(name) {
		return "mcp"
	}
	return name
}

type claimRangeArgs struct {
	VideoID string  `json:"video_id" jsonschema:"Source video UUID"`
	Start   jsnum.F `json:"start" jsonschema:"Inclusive source second"`
	End     jsnum.F `json:"end" jsonschema:"Exclusive source second"`
	Owner   string  `json:"owner" jsonschema:"Agent label, e.g. kino-clipper. Up to 80 characters."`
	TTL     int32   `json:"ttl" jsonschema:"Lease duration in seconds, 1 through 86400"`
}

func validClaimOwner(owner string) bool {
	return strings.TrimSpace(owner) != "" && utf8.RuneCountInString(owner) <= 80 && strings.IndexFunc(owner, unicode.IsControl) < 0
}

func claimRange(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *claimRangeArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *claimRangeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		vid, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		owner := strings.TrimSpace(a.Owner)
		start, end := float64(a.Start), float64(a.End)
		if !(start >= 0 && end > start && end < math.Inf(1)) || a.TTL < 1 || a.TTL > 86400 || !validClaimOwner(owner) {
			return nil, nil, fmt.Errorf("provide a valid source range, owner (1–80 characters) and ttl (1–86400 seconds)")
		}
		q, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		if err = requireWorkspaceVideo(ctx, q, vid); err != nil {
			return nil, nil, err
		}
		source := uuid.UUID(vid.Bytes)
		guard := discard.New(dbc.Pool)
		if err = guard.LockSource(ctx, tx, source); err != nil {
			return nil, nil, err
		}
		v, err := q.GetVideoByID(ctx, vid)
		if err != nil {
			return nil, nil, err
		}
		if d := v.DurationSeconds; d != nil && *d > 0 && end > float64(*d) {
			return nil, nil, fmt.Errorf("range exceeds source duration")
		}
		tok := tokenFrom(ctx)
		if err = guard.CheckAllowed(ctx, tx, tok.UserID.String(), source, "clip", stitch.SourceTimeUS(start), stitch.SourceTimeUS(end), ""); err != nil {
			return nil, nil, err
		}
		if err = q.PruneExpiredRangeClaims(ctx, vid); err != nil {
			return nil, nil, err
		}
		claim, err := q.GetOverlappingRangeClaim(ctx, &db.GetOverlappingRangeClaimParams{VideoID: vid, RangeStart: start, RangeEnd: end})
		claimed := errors.Is(err, pgx.ErrNoRows)
		if claimed {
			claim, err = q.InsertRangeClaim(ctx, &db.InsertRangeClaimParams{
				VideoID: vid, StartSeconds: start, EndSeconds: end, Owner: owner, UserID: tok.UserID, TokenID: stitch.ClaimToken(tok.ID), TtlSeconds: a.TTL,
			})
		}
		if err != nil {
			return nil, nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		out := map[string]any{"claimed": claimed, "video_id": vid.String(), "start": claim.StartSeconds, "end": claim.EndSeconds, "owner": claim.Owner, "expires_at": claim.ExpiresAt.Time.UTC()}
		if claimed {
			out["claim_id"] = claim.ID.String()
		}
		return jsonResult(out)
	}
}
