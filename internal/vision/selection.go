package vision

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// FaceSelectionResult describes whether an explicitly selected video is current, queued, or unavailable.
type FaceSelectionResult struct {
	Status  string
	Message string
}

// AutoSelectCompletedMedia enrolls only newly completed media when the live
// admin setting is enabled. Explicit per-video and per-channel exclusions are
// preserved by the SQL insert.
func AutoSelectCompletedMedia(ctx context.Context, q *db.Queries, video *db.Video, newlyCompleted bool) error {
	if !newlyCompleted || video == nil || video.Media != "file" || video.DurationSeconds == nil || *video.DurationSeconds <= 0 || runtimecfg.Env(ctx, "FACE_AUTO_SCAN_ENABLED") == "false" {
		return nil
	}
	return q.AutoSelectFaceVideo(ctx, video.ID)
}

// SelectFaceIndex enables one video and queues its current fingerprint when the model and media are ready.
// The caller must authorize video write access before calling this function.
func SelectFaceIndex(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) FaceSelectionResult {
	return selectFaceIndex(ctx, dbc, videoID, false)
}

// RequeueFaceIndex enables one video and forces a new face scan even when a current index already exists.
func RequeueFaceIndex(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) FaceSelectionResult {
	return selectFaceIndex(ctx, dbc, videoID, true)
}

func selectFaceIndex(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, force bool) FaceSelectionResult {
	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return FaceSelectionResult{Status: "rejected", Message: "video is unavailable"}
	}
	if err != nil || video == nil {
		return FaceSelectionResult{Status: "rejected", Message: "could not read video"}
	}
	if video.Media != "file" || video.DurationSeconds == nil || *video.DurationSeconds <= 0 || video.VideoPath == nil || strings.TrimSpace(*video.VideoPath) == "" {
		return FaceSelectionResult{Status: "unavailable", Message: "completed media is unavailable"}
	}
	if err := q.SelectFaceVideo(ctx, &db.SelectFaceVideoParams{VideoID: videoID, Enabled: true}); err != nil {
		return FaceSelectionResult{Status: "rejected", Message: "could not save selection"}
	}
	model, err := ModelReady(ctx, q, FromEnv(), FaceModel)
	if err != nil || model.Fingerprint == "" {
		return FaceSelectionResult{Status: "unavailable", Message: "face model is unavailable"}
	}
	asset, err := Asset(ctx, q, videoID)
	if err != nil {
		return FaceSelectionResult{Status: "unavailable", Message: "media file is unavailable"}
	}
	fingerprint := frames.MediaFingerprint(asset)
	if !force {
		var current bool
		if err = func() error {
			v, err := sqlcQueries(dbc.Pool).SelectionSelectFaceIndexArgs(ctx, videoID, model.Fingerprint, fingerprint)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&current, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return FaceSelectionResult{Status: "rejected", Message: "could not read face index status"}
		}
		if current {
			return FaceSelectionResult{Status: "current"}
		}
	}
	const runnableFacePriority int32 = 100
	job := &db.EnqueueMLJobParams{VideoID: videoID, Kind: "face_index", Priority: runnableFacePriority, TranscriptHash: fingerprint, ModelDigest: model.Fingerprint, PromptVersion: "samples-5s-v1", InputHash: ""}
	if err = q.EnqueueMLJob(ctx, job); err != nil {
		return FaceSelectionResult{Status: "rejected", Message: "could not queue face scan"}
	}
	if err = q.RequeueMLJob(ctx, &db.RequeueMLJobParams{VideoID: videoID, Kind: "face_index", TranscriptHash: fingerprint, ModelDigest: model.Fingerprint, PromptVersion: "samples-5s-v1"}); err != nil {
		return FaceSelectionResult{Status: "rejected", Message: "could not queue face scan"}
	}
	if jobs, lerr := q.ListMLJobsForVideo(ctx, videoID); lerr == nil {
		for _, row := range jobs {
			if row != nil && row.Kind == "face_index" && row.TranscriptHash == fingerprint && row.ModelDigest == model.Fingerprint && row.Priority > runnableFacePriority {
				_, _ = q.SetMLJobPriority(ctx, &db.SetMLJobPriorityParams{Priority: runnableFacePriority, ID: row.ID})
				break
			}
		}
	}
	var active bool
	err = func() error {
		v, err := sqlcQueries(dbc.Pool).SelectionSelectFaceIndex2Args(ctx, videoID, fingerprint, model.Fingerprint)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&active, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil || !active {
		return FaceSelectionResult{Status: "rejected", Message: "face scan could not be queued"}
	}
	return FaceSelectionResult{Status: "queued"}
}
