package vision

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// IndexFaceJob stores one bounded batch of explicitly selected face samples.
func IndexFaceJob(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob) error {
	q := dbc.Queries(ctx)
	enabled, err := q.FaceIndexEnabled(ctx, job.VideoID)
	if err != nil {
		return err
	}
	if !enabled {
		return fmt.Errorf("face indexing is not enabled for this video")
	}
	c := FromEnv()
	model, err := ModelReady(ctx, q, c, FaceModel)
	if err != nil {
		return err
	}
	if model.Fingerprint != job.ModelDigest {
		return fmt.Errorf("face model fingerprint changed; enqueue a new index")
	}
	asset, err := Asset(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	if asset.Duration <= 0 {
		return fmt.Errorf("video duration unavailable")
	}
	fingerprint := frames.MediaFingerprint(asset)
	start, end, interval := 0.0, asset.Duration, 5.0
	var config struct{ Start, End, Interval float64 }
	if len(job.Checkpoint) > 0 {
		if err = json.Unmarshal(job.Checkpoint, &config); err != nil {
			return fmt.Errorf("invalid face index checkpoint: %w", err)
		}
		if config.Interval > 0 {
			start, end, interval = config.Start, config.End, config.Interval
		}
	}
	if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) || math.IsNaN(interval) || math.IsInf(interval, 0) || start < 0 || end > asset.Duration || end <= start || interval < 1 {
		return fmt.Errorf("invalid face indexing range")
	}
	set, err := q.EnsureFaceIndexSet(ctx, &db.EnsureFaceIndexSetParams{VideoID: job.VideoID, ModelID: model.Fingerprint, AssetFingerprint: fingerprint, IntervalSeconds: interval, StartTs: start, EndTs: end})
	if err != nil {
		return err
	}
	if set.Status == "succeeded" {
		return finishFaceIndex(ctx, dbc, job, set.ID, model.Fingerprint)
	}
	zones, err := deadzone.Spans(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	sigs, times, _, err := fineBlockSignatures(asset)
	if err != nil {
		return err
	}
	plan := sceneFaceSamples(start, end, interval, sigs, times, zones)
	batch, cursor, done := faceSampleBatch(plan, int(set.NextSample), int(math.Ceil((end-start)/interval)))
	return indexFaceScenes(ctx, dbc, job, c, asset, fingerprint, set.ID, batch, cursor, done)
}

func finishFaceIndex(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, setID pgtype.UUID, fingerprint string) error {
	tenant, err := videoTenant(ctx, dbc, job.VideoID)
	if err != nil {
		return err
	}
	q := dbc.Queries(ctx)
	if runtimecfg.Env(ctx, "FACE_AUTO_GROUP_ENABLED") == "true" {
		hasFaces, err := q.FaceIndexHasEligibleFaces(ctx, setID)
		if err != nil {
			return err
		}
		if hasFaces {
			more, err := groupFaceBatch(ctx, dbc, job, fingerprint, tenant, setID)
			if err != nil {
				return err
			}
			if more {
				return ErrYield
			}
			if _, err = ReconcileAutomaticFaces(ctx, dbc, fingerprint, tenant, job.VideoID, true); err != nil {
				log.Printf("automatic face reconciliation after indexing failed: %v", err)
			}
		}
	}
	return q.RefreshFaceRepresentatives(ctx, &db.RefreshFaceRepresentativesParams{TenantID: tenant, VideoID: job.VideoID})
}

func videoTenant(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (pgtype.UUID, error) {
	var tenant pgtype.UUID
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).FaceIndexVideoTenantArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&tenant, v); err != nil {
			return err
		}
		return nil
	}()
	return tenant, err
}
