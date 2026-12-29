package vision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const indexPromptVersion = "samples-5s-v1"

// EnqueueVideo queues one visual index when this process can see the vision model.
// An empty fingerprint is not queued: IndexJob rejects a digest mismatch and would
// never finish. A missing vision service is not an error; ml maintenance enqueues
// recent files once it can read the model.
func EnqueueVideo(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	c := FromEnv()
	if c == nil || strings.TrimSpace(c.URL) == "" || q == nil {
		return nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		return err
	}
	if video == nil || video.DurationSeconds == nil || *video.DurationSeconds <= 0 {
		return nil
	}
	if covered, err := visualIndexCoversFile(ctx, q, videoID); err == nil && covered {
		return nil
	}
	model, err := ModelReady(ctx, q, c, CLIPModel)
	if err != nil || strings.TrimSpace(model.Fingerprint) == "" {
		return nil
	}
	return EnqueueFingerprint(ctx, q, videoID, model.Fingerprint)
}

// EnqueueFingerprint queues the same visual_index identity as ml maintenance.
// An empty model digest returns without writing a job.
func EnqueueFingerprint(ctx context.Context, q *db.Queries, videoID pgtype.UUID, fingerprint string) error {
	if q == nil || strings.TrimSpace(fingerprint) == "" {
		return nil
	}
	if err := q.RecordVisionAssetCheck(ctx, &db.RecordVisionAssetCheckParams{VideoID: videoID, Kind: "visual_index"}); err != nil {
		return err
	}
	asset, err := Asset(ctx, q, videoID)
	if err != nil {
		return nil
	}
	return plugin.Enqueue(ctx, plugin.Job{
		VideoID:        uuid.UUID(videoID.Bytes).String(),
		Kind:           plugin.KindEmbed,
		Priority:       500,
		TranscriptHash: frames.Fingerprint(asset),
		ModelDigest:    fingerprint,
		PromptVersion:  indexPromptVersion,
	})
}

// EnqueueAgain queues a visual index even when this file is already covered.
func EnqueueAgain(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	c := FromEnv()
	if c == nil || strings.TrimSpace(c.URL) == "" || q == nil {
		return fmt.Errorf("visual index model is not available from this server")
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		return err
	}
	if video == nil || video.DurationSeconds == nil || *video.DurationSeconds <= 0 {
		return fmt.Errorf("this video has no duration yet")
	}
	model, err := ModelReady(ctx, q, c, CLIPModel)
	if err != nil || strings.TrimSpace(model.Fingerprint) == "" {
		return fmt.Errorf("visual index model is not available from this server")
	}
	if err := q.RecordVisionAssetCheck(ctx, &db.RecordVisionAssetCheckParams{VideoID: videoID, Kind: "visual_index"}); err != nil {
		return err
	}
	asset, err := Asset(ctx, q, videoID)
	if err != nil {
		return fmt.Errorf("visual index needs the video file")
	}
	return plugin.Requeue(ctx, plugin.Job{
		VideoID:        uuid.UUID(videoID.Bytes).String(),
		Kind:           plugin.KindEmbed,
		Priority:       500,
		TranscriptHash: frames.Fingerprint(asset),
		ModelDigest:    model.Fingerprint,
		PromptVersion:  indexPromptVersion,
	})
}

// visualIndexCoversFile reports whether the active index already matches this file.
func visualIndexCoversFile(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (bool, error) {
	set, err := q.GetActiveVisualIndexSet(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || set == nil {
		return false, err
	}
	asset, err := Asset(ctx, q, videoID)
	if err != nil {
		return false, nil
	}
	return frames.Describes(asset, set.AssetFingerprint), nil
}

// IndexCovers reports whether a stored visual index still describes this asset.
func IndexCovers(setFingerprint, assetFingerprint string) bool {
	return strings.TrimSpace(setFingerprint) != "" && setFingerprint == assetFingerprint
}

// IndexRange requests baseline or supplemental dense samples without replacing other recipes.
type IndexRange struct {
	VideoID string  `json:"video_id"`
	Start   jsnum.F `json:"start,omitempty"`
	End     jsnum.F `json:"end,omitempty"`
	Dense   bool    `json:"dense,omitempty"`
}

// QueueRange idempotently queues an explicit visual canary or supplemental range.
func QueueRange(ctx context.Context, dbc *db.DatabaseConnection, in IndexRange) (pgtype.UUID, error) {
	id, err := UUID(in.VideoID)
	if err != nil || !id.Valid {
		return pgtype.UUID{}, fmt.Errorf("video_id is required")
	}
	q := dbc.Queries(ctx)
	asset, err := Asset(ctx, q, id)
	if err != nil {
		return pgtype.UUID{}, err
	}
	start, end := float64(in.Start), float64(in.End)
	if end == 0 {
		end = asset.Duration
	}
	if math.IsNaN(start) || math.IsNaN(end) || start < 0 || end > asset.Duration || end <= start {
		return pgtype.UUID{}, fmt.Errorf("invalid indexing range")
	}
	model, err := ModelReady(ctx, q, FromEnv(), CLIPModel)
	if err != nil {
		return pgtype.UUID{}, err
	}
	interval := 5.0
	if in.Dense {
		interval = 1
	}
	checkpoint, _ := json.Marshal(map[string]float64{"Start": start, "End": end, "Interval": interval})
	recipe := fmt.Sprintf("samples-%gs-v1:%g:%g", interval, start, end)
	return q.QueueVisualRange(ctx, &db.QueueVisualRangeParams{VideoID: id, AssetFingerprint: frames.Fingerprint(asset), ModelID: model.Fingerprint, Recipe: recipe, Checkpoint: checkpoint})
}
