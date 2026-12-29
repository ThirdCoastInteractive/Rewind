package download

import (
	"context"
	"fmt"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/comments"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoid"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

const ManualCommentsKind = "comments"
const ManualLiveChatKind = "live-chat"

func processManualCommentFetch(ctx context.Context, q *db.Queries, client *ytdlp.Client, job *db.DownloadJob) error {
	if job == nil || !job.VideoID.Valid {
		return fmt.Errorf("manual comment request has no selected video")
	}
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(video.Src) == "" || video.Src != job.URL {
		return fmt.Errorf("video source changed; request the fetch again")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if job.Kind == ManualLiveChatKind {
		err = FetchVideoLiveChat(ctx, q, client, video.ID, video.Src)
	} else if job.Kind == ManualCommentsKind {
		var info *ytdlp.Info
		info, err = client.GetInfo(ctx, video.Src, "--no-playlist", "--write-comments", "--extractor-args", "youtube:max_comments=4000,all,all,8")
		if err == nil && info == nil {
			err = fmt.Errorf("comment fetch returned no metadata")
		}
		if err == nil {
			_, source, normalizeErr := videoid.NormalizeSourceURL(video.Src)
			if normalizeErr != nil || source == "" {
				source = "unknown"
			}
			err = comments.IngestFromInfoJSON(ctx, q, video.ID, source, info.Raw)
		}
	} else {
		return fmt.Errorf("invalid manual discussion kind")
	}
	if err != nil {
		return err
	}
	return markDownloadSucceeded(ctx, q, &db.MarkDownloadJobSucceededParams{ID: job.ID})
}
