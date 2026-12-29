package ingest

import (
	"context"
	"log/slog"
	"math"
	"os"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// reconcileOpenCaptureVideosLoop closes stale capture rows only after their
// retained, published media can be probed and no recent download owner exists.
func reconcileOpenCaptureVideosLoop(ctx context.Context, dbc *db.DatabaseConnection) {
	reconcileOpenCaptureVideos(ctx, dbc)
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reconcileOpenCaptureVideos(ctx, dbc)
		}
	}
}

func reconcileOpenCaptureVideos(ctx context.Context, dbc *db.DatabaseConnection) {
	q := dbc.Queries(ctx)
	rows, err := q.ListStaleOpenCaptureVideos(ctx)
	if err != nil {
		slog.Warn("capture recovery: list stale rows", "error", err)
		return
	}
	for _, item := range rows {
		if ctx.Err() != nil {
			return
		}
		var secondsPtr *int32
		if item.VideoPath != nil {
			path := *item.VideoPath
			if _, err := os.Stat(path); err == nil {
				probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				probe, probeErr := ffmpeg.Probe(probeCtx, path)
				cancel()
				if probeErr == nil && probe != nil && !math.IsNaN(probe.Duration) && !math.IsInf(probe.Duration, 0) && probe.Duration > 0 && probe.Duration < math.MaxInt32 {
					seconds := int32(math.Round(probe.Duration))
					if seconds < 1 {
						seconds = 1
					}
					secondsPtr = &seconds
				}
			}
		}
		// SQL rechecks owner, version, and path after probing, so a newly claimed
		// capture or a changed published file cannot be closed using stale data.
		_, err := q.CloseStaleOpenCaptureVideo(ctx, &db.CloseStaleOpenCaptureVideoParams{
			ID: item.ID, ExpectedUpdatedAt: item.UpdatedAt,
			ExpectedVideoPath: item.VideoPath, DurationSeconds: secondsPtr,
		})
		if err != nil {
			slog.Warn("capture recovery: close stale row", "video_id", item.ID.String(), "error", err)
		}
	}
}
