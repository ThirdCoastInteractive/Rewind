package main

import (
	"context"
	"errors"
	"log"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/vision"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// recentVisualCandidateSQL is the maintenance candidate set used when
// vision.backfill is off. It is files from the last 7 days, or any file that
// has never had a visual index. The hourly scan of every older file stays on
// ListVisualCandidates.
const recentVisualCandidateSQL = `
SELECT v.id
FROM videos v
LEFT JOIN vision_asset_checks a ON a.video_id = v.id AND a.kind = 'visual_index'
WHERE v.media = 'file'
  AND v.duration_seconds > 0
  AND (a.checked_at IS NULL OR a.checked_at < now() - interval '1 hour')
  AND (
    v.created_at > now() - interval '7 days'
    OR NOT EXISTS (SELECT 1 FROM visual_index_sets s WHERE s.video_id = v.id)
  )
ORDER BY a.checked_at NULLS FIRST, v.created_at DESC
LIMIT 50`

func enqueueVision(ctx context.Context, dbc *db.DatabaseConnection) error {
	c := vision.FromEnv()
	if c.URL == "" {
		return nil
	}
	q := dbc.Queries(ctx)
	if err := enqueueSelectedFaceIndexes(ctx, dbc, q, c); err != nil {
		return err
	}
	m, e := vision.ModelReady(ctx, q, c, vision.CLIPModel)
	if e != nil || m.Fingerprint == "" {
		return nil
	}
	backfill := runtimecfg.Env(ctx, "VISUAL_BACKFILL_ENABLED") == "true"
	ids, e := listVisualEnqueueIDs(ctx, dbc, backfill)
	if e != nil {
		return e
	}
	for _, id := range ids {
		if e = vision.EnqueueFingerprint(ctx, q, id, m.Fingerprint); e != nil {
			return e
		}
	}
	return nil
}

func enqueueSelectedFaceIndexes(ctx context.Context, dbc *db.DatabaseConnection, q *db.Queries, c *vision.Client) error {
	if err := q.ResumeSelectedFaceJobs(ctx); err != nil {
		return err
	}
	model, err := vision.ModelReady(ctx, q, c, vision.FaceModel)
	if err != nil || model.Fingerprint == "" {
		return nil
	}
	ids, err := q.ListFaceCandidates(ctx)
	if err != nil {
		return err
	}
	for _, videoID := range ids {
		// Repair existing automatic groups before a replacement model retires their index.
		if runtimecfg.Env(ctx, "FACE_AUTO_GROUP_ENABLED") == "true" {
			var oldModel string
			var tenant pgtype.UUID
			if lookupErr := func() error {
				v, err := sqlcQueries(dbc.Pool).VisionEnqueueSelectedFaceIndexesArgs(ctx, videoID)
				if err != nil {
					return err
				}
				if v == nil {
					return err
				}
				if err = sqlcAssign(&oldModel, v.ModelID); err != nil {
					return err
				}
				if err = sqlcAssign(&tenant, v.TenantID); err != nil {
					return err
				}
				return nil
			}(); lookupErr == nil {
				if n, repairErr := vision.ReconcileUnnamedFaces(ctx, dbc, oldModel, tenant, videoID, true); repairErr != nil {
					log.Printf("unnamed face reconciliation: %v", repairErr)
				} else if n > 0 {
					log.Printf("consolidated %d unnamed face groups for %s", n, videoID.String())
				}
			}
		}
		if err = q.RecordVisionAssetCheck(ctx, &db.RecordVisionAssetCheckParams{VideoID: videoID, Kind: "face_index"}); err != nil {
			if faceSourcePurging(err) {
				continue
			}
			return err
		}
		asset, assetErr := vision.Asset(ctx, q, videoID)
		if assetErr != nil {
			continue
		}
		if err = q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: videoID, Kind: "face_index", Priority: 500, TranscriptHash: frames.MediaFingerprint(asset), ModelDigest: model.Fingerprint, PromptVersion: "samples-5s-v1"}); err != nil {
			if faceSourcePurging(err) {
				continue
			}
			return err
		}
	}
	return nil
}

// A purge may claim a source after selection. Leave that source alone
// and continue the batch. Other constraint errors must remain visible.
func faceSourcePurging(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == "storage_video_purge_claimed"
}

func listVisualEnqueueIDs(ctx context.Context, dbc *db.DatabaseConnection, backfill bool) ([]pgtype.UUID, error) {
	if backfill {
		return listArchiveVisualCandidateIDs(ctx, dbc)
	}
	return listRecentVisualCandidateIDs(ctx, dbc)
}

var listRecentVisualCandidateIDs = queryRecentVisualCandidateIDs

var listArchiveVisualCandidateIDs = queryArchiveVisualCandidateIDs

func queryRecentVisualCandidateIDs(ctx context.Context, dbc *db.DatabaseConnection) ([]pgtype.UUID, error) {
	rows, err := sqlcQueries(dbc).RecentVisualCandidate(ctx)
	if err != nil {
		return nil, err
	}
	var ids []pgtype.UUID
	for _, sqlcRow := range rows {
		var id pgtype.UUID
		if err = sqlcAssign(&id, sqlcRow); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, err
}

func queryArchiveVisualCandidateIDs(ctx context.Context, dbc *db.DatabaseConnection) ([]pgtype.UUID, error) {
	videos, err := dbc.Queries(ctx).ListVisualCandidates(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, 0, len(videos))
	for _, video := range videos {
		if video != nil {
			ids = append(ids, video.ID)
		}
	}
	return ids, nil
}

func handleVision(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob) error {
	return vision.IndexJob(ctx, dbc, job)
}

func handleFaceVision(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob) error {
	return vision.IndexFaceJob(ctx, dbc, job)
}
