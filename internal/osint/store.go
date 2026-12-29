package osint

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"thirdcoast.systems/rewind/internal/db"
)

type store struct {
	pool *pgxpool.Pool
}

// upsertFlag inserts a flag unless a row already shares the natural key
// (including dismissed rows, so operators are not re-prompted).
func (s store) upsertFlag(ctx context.Context, kind string, commenterID, videoID, campaignID *uuid.UUID, score float64, naturalKey string, evidence map[string]any) error {
	if evidence == nil {
		evidence = map[string]any{}
	}
	evidence["natural_key"] = naturalKey
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	err = sqlcQueries(s.pool).StoreUpsertFlagArgs(ctx, kind, commenterID, videoID, campaignID, score, raw, naturalKey)
	if err == nil || db.IsUniqueViolationErr(err) {
		return nil
	}
	if db.IsUndefinedColumnErr(err) || isOnConflictTargetErr(err) {
		// Pre-00090: no natural_key column or unique index yet.
		err = sqlcQueries(s.pool).StoreUpsertFlag2Args(ctx, kind, commenterID, videoID, campaignID, score, raw, naturalKey)
		if db.IsUniqueViolationErr(err) {
			return nil
		}
	}
	return err
}

func isOnConflictTargetErr(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P10"
}

func (s store) upsertCampaign(ctx context.Context, kind string, simhash uint64, normalized string, first, last time.Time, commentCount, commenterCount, videoCount int, evidence map[string]any) (uuid.UUID, error) {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = func() error {
		v, err := sqlcQueries(s.pool).StoreUpsertCampaignArgs(ctx, kind, int64(simhash), normalized, first, last, commentCount, commenterCount, videoCount, raw)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&id, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		// Contract tables may lack the partial unique index yet; fall back to select-or-insert.
		err2 := func() error {
			v, err := sqlcQueries(s.pool).StoreUpsertCampaign2Args(ctx, kind, int64(simhash))
			if err != nil {
				return err
			}
			if err = sqlcAssign(&id, v); err != nil {
				return err
			}
			return nil
		}()
		if err2 == nil {
			_ = sqlcQueries(s.pool).StoreUpsertCampaign3Args(ctx, id, last, first, commentCount, commenterCount, videoCount, raw, normalized)
			return id, nil
		}
		err3 := func() error {
			v, err := sqlcQueries(s.pool).StoreUpsertCampaign4Args(ctx, kind, int64(simhash), normalized, first, last, commentCount, commenterCount, videoCount, raw)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&id, v); err != nil {
				return err
			}
			return nil
		}()
		return id, err3
	}
	return id, nil
}

func (s store) insertRaidCampaign(ctx context.Context, videoID uuid.UUID, bucketStart time.Time, normalized string, first, last time.Time, commentCount, commenterCount int, evidence map[string]any) (uuid.UUID, error) {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return uuid.Nil, err
	}
	// Encode video+bucket into simhash slot as a stable surrogate for raid campaigns.
	surrogate := fnv64(RaidBucketKey(videoID, bucketStart.Unix()))
	var id uuid.UUID
	err = func() error {
		v, err := sqlcQueries(s.pool).StoreInsertRaidCampaignArgs(ctx, int64(surrogate))
		if err != nil {
			return err
		}
		if err = sqlcAssign(&id, v); err != nil {
			return err
		}
		return nil
	}()
	if err == nil {
		_ = sqlcQueries(s.pool).StoreInsertRaidCampaign2Args(ctx, id, last, first, commentCount, commenterCount, raw, normalized)
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, err
	}
	err = func() error {
		v, err := sqlcQueries(s.pool).StoreInsertRaidCampaign3Args(ctx, int64(surrogate), normalized, first, last, commentCount, commenterCount, raw)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&id, v); err != nil {
			return err
		}
		return nil
	}()
	return id, err
}

func (s store) addCampaignMember(ctx context.Context, campaignID, commentID, commenterID uuid.UUID) error {
	err := sqlcQueries(s.pool).StoreAddCampaignMemberArgs(ctx, campaignID, commentID, commenterID)
	return err
}

func (s store) upsertStyleLink(ctx context.Context, a, b uuid.UUID, score float64, evidence map[string]any) error {
	lo, hi := OrderedCommenterPair(a, b)
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
INSERT INTO commenter_links (a_id, b_id, kind, score, evidence, created_by)
VALUES ($1, $2, 'style', $3, $4::jsonb, NULL)
ON CONFLICT (a_id, b_id, kind) DO UPDATE SET
  score = EXCLUDED.score,
  evidence = EXCLUDED.evidence`, lo, hi, score, raw)
	if err == nil {
		_ = tag
		return nil
	}
	// Fallback when unique (a_id,b_id,kind) is not present yet.
	var one int
	err2 := func() error {
		v, err := sqlcQueries(s.pool).StoreUpsertStyleLink2Args(ctx, lo, hi)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&one, v); err != nil {
			return err
		}
		return nil
	}()
	if err2 == nil {
		err = sqlcQueries(s.pool).StoreUpsertStyleLink3Args(ctx, lo, hi, score, raw)
		return err
	}
	if !errors.Is(err2, pgx.ErrNoRows) {
		return err
	}
	err = sqlcQueries(s.pool).StoreUpsertStyleLink4Args(ctx, lo, hi, score, raw)
	return err
}

func (s store) userLinkSet(ctx context.Context) (map[[2]uuid.UUID]struct{}, error) {
	rows, err := sqlcQueries(s.pool).StoreUserLinkSet(ctx)
	if err != nil {
		return nil, err
	}
	out := map[[2]uuid.UUID]struct{}{}
	for _, sqlcRow := range rows {
		var a, b uuid.UUID
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&a, sqlcRow.AID); err != nil {
				return err
			}
			if err := sqlcAssign(&b, sqlcRow.BID); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		lo, hi := OrderedCommenterPair(a, b)
		out[[2]uuid.UUID{lo, hi}] = struct{}{}
	}
	return out, err
}

func (s store) upsertCommentedByEdge(ctx context.Context, channelID, commenterID uuid.UUID, weight float64, videoID *uuid.UUID, evidence map[string]any) error {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	// Unique index is commenter_edges_identity_uidx
	// (COALESCE(from_channel_id::text, ''), commenter_id, kind) — column
	// inference on (from_channel_id, commenter_id, kind) does not match it.
	err = sqlcQueries(s.pool).StoreUpsertCommentedByEdgeArgs(ctx, channelID, commenterID, weight, raw, videoID)
	return err
}

func (s store) updateCommentSimhash(ctx context.Context, commentID uuid.UUID, hash uint64) error {
	err := sqlcQueries(s.pool).StoreUpdateCommentSimhashArgs(ctx, commentID, int64(hash))
	return err
}

func (s store) updateCommenterStyle(ctx context.Context, commenterID uuid.UUID, features map[string]float64, styleN int, hash *uint64) error {
	raw, err := json.Marshal(features)
	if err != nil {
		return err
	}
	if hash != nil {
		err = sqlcQueries(s.pool).StoreUpdateCommenterStyleArgs(ctx, commenterID, raw, styleN, int64(*hash))
		return err
	}
	err = sqlcQueries(s.pool).StoreUpdateCommenterStyle2Args(ctx, commenterID, raw, styleN)
	return err
}
