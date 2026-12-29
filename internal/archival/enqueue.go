// Package archival turns a user-submitted URL into the right kind of download
// job: a single-video job, or a playlist/channel job that the downloader
// expands into one child job per contained video.
package archival

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/download"
	"thirdcoast.systems/rewind/internal/videoid"
)

// MaxWaitForVideoSeconds caps --wait-for-video from API clients.
const MaxWaitForVideoSeconds = 86400

// LiveExtraArgs builds download-job extra_args for live archive intent.
// Does not add --no-live-from-start, --downloader, or -f; the worker adds
// those after probing.
func LiveExtraArgs(fromStart bool, waitSeconds int, mediaURL string) []string {
	args := make([]string, 0, 4)
	if fromStart {
		args = append(args, "--live-from-start")
	}
	if waitSeconds > 0 {
		if waitSeconds > MaxWaitForVideoSeconds {
			waitSeconds = MaxWaitForVideoSeconds
		}
		args = append(args, "--wait-for-video", strconv.Itoa(waitSeconds))
	}
	if media := strings.TrimSpace(mediaURL); media != "" {
		if u, err := url.Parse(media); err == nil &&
			(u.Scheme == "http" || u.Scheme == "https") &&
			u.Host != "" {
			args = append(args, "--rewind-media-url", media)
		}
	}
	return args
}

// EnqueueResult reports what EnqueueURL created.
type EnqueueResult struct {
	Job        *db.DownloadJob
	IsPlaylist bool // a playlist/channel job (expanded into children by the downloader)
	Refresh    bool // single-video job for an already-archived source (metadata refresh)
	Reused     bool // an existing useful job was returned instead of creating a duplicate
}

// EnqueueOptions controls optional EnqueueURLOpts behavior.
type EnqueueOptions struct {
	ExtraArgs []string
	TenantID  pgtype.UUID
}

// EnqueueURL enqueues a user-submitted URL for archival. Playlist/channel URLs
// become a "playlist" job; any other URL becomes a canonicalized single-video
// job. Repeated submissions reuse an active or succeeded job. Explicit retry
// and redownload actions bypass this helper.
func EnqueueURL(ctx context.Context, q *db.Queries, rawURL string, archivedBy pgtype.UUID) (*EnqueueResult, error) {
	return EnqueueURLOpts(ctx, q, rawURL, archivedBy, EnqueueOptions{})
}

// EnqueueURLOpts is EnqueueURL with options. ExtraArgs are ignored for
// playlist/channel collection jobs.
func EnqueueURLOpts(ctx context.Context, q *db.Queries, rawURL string, archivedBy pgtype.UUID, opts EnqueueOptions) (result *EnqueueResult, resultErr error) {
	if !opts.TenantID.Valid {
		opts.TenantID = db.OSSTenant()
	}
	// Global URL deduplication is an OSS facility. Live acquisition uses its
	// tenant-aware path rather than joining another tenant's job.
	if opts.TenantID != db.OSSTenant() {
		return nil, errors.New("tenant-scoped archival requires tenant-aware acquisition")
	}
	// Explicit callers enroll even when a useful job is reused. Ingest attaches
	// this durable intent later; passive views and repair jobs never call it.
	defer func() {
		if resultErr == nil && result != nil && result.Job != nil && archivedBy.Valid {
			resultErr = q.RecordUserDownloadRequest(ctx, &db.RecordUserDownloadRequestParams{UserID: archivedBy, DownloadJobID: result.Job.ID, TenantID: opts.TenantID})
		}
	}()
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("url is required")
	}

	// Live channel pages before playlist classification so YouTube /…/live is
	// not treated as a collection expansion job.
	if videoid.IsLiveChannelURL(rawURL) {
		if normalized, _, err := videoid.NormalizeSourceURL(rawURL); err == nil {
			rawURL = normalized
		}
		return enqueueVideoURL(ctx, q, rawURL, archivedBy, opts.ExtraArgs, false, true)
	}

	if videoid.IsPlaylistOrChannelURL(rawURL) {
		job, err := q.EnqueuePlaylistJob(ctx, &db.EnqueuePlaylistJobParams{
			URL:        rawURL,
			ArchivedBy: archivedBy,
		})
		if err != nil {
			return nil, err
		}
		return &EnqueueResult{Job: job, IsPlaylist: true}, nil
	}

	if normalized, _, err := videoid.NormalizeSourceURL(rawURL); err == nil {
		rawURL = normalized
	}

	if job, reused, err := download.TryReuseKickVOD(ctx, q, rawURL); err != nil {
		return nil, err
	} else if reused && job != nil {
		if archivedBy.Valid && job.VideoID.Valid {
			if err := q.SaveUserVideo(ctx, &db.SaveUserVideoParams{UserID: archivedBy, VideoID: job.VideoID}); err != nil {
				return nil, err
			}
		}
		return &EnqueueResult{Job: job, Reused: true}, nil
	}

	// A Kick VOD was already checked against the saved broadcast above.
	// When that check declines reuse, only an active media download counts.
	kickVOD := download.IsKickVODURL(rawURL)
	refresh := false
	if existing, err := q.SelectVideoBySrc(ctx, &db.SelectVideoBySrcParams{Src: rawURL, TenantID: db.OSSTenant()}); err == nil && existing != nil {
		if existing.DeletedAt.Valid {
			// A completed download linked to the tombstone cannot be opened.
			// Ingest can restore a newer explicit request if cleanup has not claimed it.
			return enqueueVideoURL(ctx, q, rawURL, archivedBy, opts.ExtraArgs, false, true)
		}
		if archivedBy.Valid {
			if err := q.SaveUserVideo(ctx, &db.SaveUserVideoParams{UserID: archivedBy, VideoID: existing.ID}); err != nil {
				return nil, err
			}
		}
		// A metadata catalog row is only a placeholder. Archiving it must run a
		// full media download so ingest upgrades the same deterministic record.
		refresh = !kickVOD && existing.Media != "metadata"
		if refresh {
			job, jobErr := q.GetReusableDownloadJobForVideo(ctx, &db.GetReusableDownloadJobForVideoParams{
				VideoID:  existing.ID,
				VideoSrc: existing.Src,
			})
			if jobErr == nil {
				return &EnqueueResult{Job: job, Reused: true}, nil
			}
			if !errors.Is(jobErr, pgx.ErrNoRows) {
				return nil, jobErr
			}
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	return enqueueVideoURL(ctx, q, rawURL, archivedBy, opts.ExtraArgs, refresh, kickVOD)
}

func enqueueVideoURL(ctx context.Context, q *db.Queries, rawURL string, archivedBy pgtype.UUID, extraArgs []string, refresh, activeOnly bool) (*EnqueueResult, error) {
	if extraArgs == nil {
		extraArgs = []string{}
	}
	enqueued, err := q.EnqueueDownloadJobOnce(ctx, &db.EnqueueDownloadJobOnceParams{
		URL:        rawURL,
		ArchivedBy: archivedBy,
		Refresh:    refresh,
		ExtraArgs:  extraArgs,
		ActiveOnly: activeOnly,
	})
	if err != nil {
		return nil, err
	}
	job, err := q.GetDownloadJobByID(ctx, enqueued.ID)
	if err != nil {
		return nil, err
	}
	return &EnqueueResult{Job: job, Refresh: refresh && !enqueued.Reused, Reused: enqueued.Reused}, nil
}
