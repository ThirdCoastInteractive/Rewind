package download

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/comments"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoid"
	"thirdcoast.systems/rewind/pkg/encryption"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// fetchAndIngestComments re-fetches one video's comments via yt-dlp and ingests
// them only for an explicit operator request. No background loop calls this.
func fetchAndIngestComments(ctx context.Context, q *db.Queries, encMgr *encryption.Manager, ytdlpPath string, videoID pgtype.UUID, src string, archivedBy pgtype.UUID) {
	src = strings.TrimSpace(src)
	if src == "" {
		return
	}

	client := ytdlp.New()
	client.Path = ytdlpPath
	if cookies, err := q.GetUserCookies(ctx, archivedBy); err == nil && len(cookies) > 0 {
		if content := generateCookiesFile(encMgr, cookies); strings.TrimSpace(content) != "" {
			client.Cookies = content
		}
	}

	fetchCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	info, err := client.GetInfo(fetchCtx, src,
		"--write-comments",
		"--extractor-args", "youtube:max_comments=4000,all,all,8",
	)
	if err != nil {
		slog.Warn("comment catchup fetch failed", "video_id", uuidString(videoID), "error", err)
		return
	}

	source := "unknown"
	if _, canon, derr := videoid.NormalizeSourceURL(src); derr == nil && strings.TrimSpace(canon) != "" {
		source = canon
	}

	if err := comments.IngestFromInfoJSON(ctx, q, videoID, source, info.Raw); err != nil {
		slog.Warn("comment catchup ingest failed", "video_id", uuidString(videoID), "error", err)
	}
}
