package download

import (
	"context"
	"log/slog"
	"strings"

	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
)

// noteDownloadFailed records video.download_failed after a terminal video
// download. Playlist and metadata jobs are not video downloads. A cancelled
// context is shutdown, so it does not emit.
func noteDownloadFailed(ctx context.Context, q *db.Queries, job *db.DownloadJob, message string) {
	if ctx.Err() != nil || q == nil || job == nil || !videoDownloadKind(job.Kind) {
		return
	}
	if err := clipready.RecordDownloadFailed(ctx, q, job.VideoID, job.ID, job.URL, message); err != nil {
		slog.Warn("record download failure", "job_id", uuidString(job.ID), "error", err)
	}
}

func videoDownloadKind(kind string) bool {
	kind = strings.TrimSpace(kind)
	return kind == "" || kind == "video"
}
