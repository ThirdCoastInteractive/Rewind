package download

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/scratch"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/encryption"
	"thirdcoast.systems/rewind/pkg/utils/crypto"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

const (
	defaultSpoolDir  = "/spool"
	defaultYTDLPPath = "/usr/local/bin/yt-dlp"
	maxWorkers       = 32
	idlePoll         = 30 * time.Second
)

// Start runs download workers and background loops until ctx is cancelled.
func Start(ctx context.Context, dbc *db.DatabaseConnection, conf *config.Config) error {
	if conf == nil {
		return errors.New("nil config")
	}

	spoolDir := strings.TrimSpace(os.Getenv("SPOOL_DIR"))
	if spoolDir == "" {
		spoolDir = defaultSpoolDir
	}
	if err := os.MkdirAll(filepath.Join(spoolDir, "downloads"), 0o755); err != nil {
		return fmt.Errorf("create spool dir: %w", err)
	}

	ytdlpPath := strings.TrimSpace(os.Getenv("YTDLP_PATH"))
	if ytdlpPath == "" {
		ytdlpPath = defaultYTDLPPath
	}

	if pinned := os.Getenv("YTDLP_PINNED"); pinned != "" {
		slog.Info("yt-dlp pinned at build time, skipping self-update")
	} else {
		ytdlpUpdateCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := ytdlp.New().Update(ytdlpUpdateCtx); err != nil {
			slog.Warn("failed to update yt-dlp", "error", err)
		} else {
			slog.Info("yt-dlp updated successfully")
		}
		cancel()
	}

	encMgr, err := application.InitEncryptionManager()
	if err != nil {
		return fmt.Errorf("initialize encryption manager: %w", err)
	}

	if err := runtimecfg.Start(ctx, dbc, "downloader"); err != nil {
		return fmt.Errorf("live settings initialization: %w", err)
	}

	slog.Info("Recovering stuck download jobs from previous service instances")
	if err := dbc.Queries(ctx).RecoverStuckDownloadJobs(ctx); err != nil {
		slog.Error("failed to recover stuck download jobs", "error", err)
	}
	if err := dbc.Queries(ctx).ReleasePartialFinishDownloads(ctx); err != nil {
		slog.Error("failed to release kept partial downloads", "error", err)
	}
	cleanupCancelledDownloadSpools(ctx, dbc.Queries(ctx), spoolDir)

	client := ytdlp.New()
	client.Path = ytdlpPath

	wake := make(chan struct{}, 1)
	signalWake := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	go db.RunListenLoop(ctx, dbc, []string{"download_jobs"}, func(*pgconn.Notification) {
		signalWake()
	}, signalWake)

	workers := runtimecfg.Int(ctx, "downloads.workers")
	if workers <= 0 {
		workers = 2
	}
	slog.Info("Downloader workers started", "workers", workers, "max", maxWorkers)
	for i := 0; i < maxWorkers; i++ {
		go downloadWorker(ctx, dbc, client, spoolDir, encMgr, wake, i)
	}

	go partialFinishLoop(ctx, dbc.Queries(ctx), spoolDir)
	go cancelledDownloadCleanupLoop(ctx, dbc.Queries(ctx), spoolDir)
	go downloadSpoolVacuumLoop(ctx, dbc, spoolDir)
	go scratch.RunProofs(ctx, spoolDir)
	go metadataRefreshLoop(ctx, dbc, encMgr, ytdlpPath)
	go watchSchedulerLoop(ctx, dbc)
	go catalogCrawlLoop(ctx, dbc, client.Path)
	go subtitleBackfillLoop(ctx, dbc)

	<-ctx.Done()
	slog.Info("Downloader service stopping")
	return nil
}

func downloadWorker(ctx context.Context, dbc *db.DatabaseConnection, client *ytdlp.Client, spoolDir string, encMgr *encryption.Manager, wake <-chan struct{}, index int) {
	q := dbc.Queries(ctx)
	for {
		if ctx.Err() != nil {
			return
		}

		for {
			if !runtimecfg.WaitWorker(ctx, "downloads.workers", index) {
				return
			}
			job, err := q.DequeueDownloadJob(ctx)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					break
				}
				slog.Error("failed to dequeue download job", "error", err)
				time.Sleep(2 * time.Second)
				break
			}

			jobClient := ytdlp.New()
			jobClient.Path = client.Path
			jobClient.ExtraArgs = client.ExtraArgs

			err = runWithDownloadCancellation(ctx, q, job.ID, func(jobCtx context.Context) error {
				jobCtx, endJob := observability.Start(jobCtx, "job.download",
					attribute.String("job.kind", "download"),
					attribute.String("job.id", job.ID.String()),
				)
				err := processDownloadJob(jobCtx, dbc, q, jobClient, spoolDir, encMgr, job)
				endJob(err)
				return err
			})
			if ctx.Err() != nil {
				// Startup recovery resumes this interrupted claim from its spool.
				return
			}
			if downloadJobCancelled(ctx, q, job.ID) {
				if errors.Is(err, ytdlp.ErrProcessTreeStillRunning) {
					markCancelledSpoolRetained(ctx, q, job.ID, "Cancelled; temporary spool retained because yt-dlp process group did not stop after termination")
				} else if cleanupErr := cleanupCancelledSpool(ctx, q, spoolDir, job.ID); cleanupErr != nil {
					markCancelledSpoolRetained(ctx, q, job.ID, "Cancelled; temporary spool retained because cleanup failed: "+cleanupErr.Error())
					slog.Warn("failed to remove cancelled download spool", "job_id", uuidString(job.ID), "error", cleanupErr)
				}
				continue
			}
			if err != nil {
				jobID := uuidString(job.ID)

				var execErr *ytdlp.ExecError
				if errors.As(err, &execErr) {
					slog.Error("download job failed",
						"job_id", jobID,
						"error", err,
						"exit_code", execErr.ExitCode,
						"stdout", execErr.Stdout,
						"stderr", execErr.Stderr)
				} else {
					slog.Error("download job failed", "job_id", jobID, "error", err)
				}

				errMsg := err.Error()
				if rows, markErr := q.MarkDownloadJobFailed(ctx, &db.MarkDownloadJobFailedParams{ID: job.ID, LastError: &errMsg}); markErr == nil && rows == 1 {
					noteDownloadFailed(ctx, q, job, errMsg)
				}
				continue
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(idlePoll):
		}
	}
}

func processDownloadJob(ctx context.Context, dbc *db.DatabaseConnection, q *db.Queries, client *ytdlp.Client, spoolDir string, encMgr *encryption.Manager, job *db.DownloadJob) error {
	var captureErr error
	ctx, captureErr = runtimecfg.Job(ctx, dbc, "download", job.ID)
	if captureErr != nil {
		return captureErr
	}
	client.PIDCallback = func(pid int) {
		processPID := int64(pid)
		_ = q.UpdateDownloadJobPID(ctx, &db.UpdateDownloadJobPIDParams{ID: job.ID, ProcessPid: &processPID})
	}
	defer func() { client.PIDCallback = nil }()
	if err := checkDownloadWriteVolumes(ctx, spoolDir); err != nil {
		return err
	}
	jobID := uuidString(job.ID)
	if jobID == "" {
		return errors.New("invalid job id")
	}
	userID := uuidString(job.ArchivedBy)
	if userID != "" {
		cacheDir, err := filepath.Abs(filepath.Join(spoolDir, "segments", userID))
		if err != nil {
			return fmt.Errorf("resolve segment cache directory: %w", err)
		}
		// Client passes this only to media Download invocations. Metadata,
		// subtitle, and comment commands never receive the cache environment.
		client.SegmentCacheDir = cacheDir
		// The downloader checks this exact per-user cache-root path and accepts
		// it only when it is a regular descriptor file. It never searches for
		// source media on behalf of the user.
		client.LocalRangesPath = filepath.Join(cacheDir, "local-ranges.json")
	}

	client.EnableCookieJar = true
	defer func() {
		if strings.TrimSpace(client.UpdatedCookies) == "" {
			return
		}
		persistCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		persistNetscapeCookies(persistCtx, q, encMgr, job.ArchivedBy, client.UpdatedCookies)
	}()

	var lastPIDHeartbeat time.Time
	policy := logPersistencePolicy{now: time.Now}
	var callbackStateMu sync.Mutex
	client.LogCallback = func(stream string, line string) {
		callbackStateMu.Lock()
		persist := shouldPersistYTDLPLine(line, &policy, func() {
			// Throttle PID/updated_at heartbeats so long live downloads stay visible.
			if client.LastPID > 0 && time.Since(lastPIDHeartbeat) >= 30*time.Second {
				lastPIDHeartbeat = time.Now()
				lastPID := int64(client.LastPID)
				_ = q.UpdateDownloadJobPID(ctx, &db.UpdateDownloadJobPIDParams{ID: job.ID, ProcessPid: &lastPID})
			}
		})
		callbackStateMu.Unlock()
		if !persist {
			return
		}
		if err := q.InsertYtdlpLog(ctx, &db.InsertYtdlpLogParams{
			JobID: job.ID, Stream: db.LogStream(stream), Message: line,
		}); err != nil {
			slog.Warn("failed to insert ytdlp log", "job_id", jobID, "error", err)
		}
	}
	defer func() {
		client.LogCallback = nil
	}()

	cookies, err := q.GetUserCookies(ctx, job.ArchivedBy)
	if err != nil {
		slog.Warn("failed to get user cookies", "job_id", jobID, "user_id", job.ArchivedBy, "error", err)
		client.Cookies = cookiesHeader()
	} else if len(cookies) == 0 {
		slog.Warn("no cookies found for user", "job_id", jobID, "user_id", job.ArchivedBy)
		client.Cookies = cookiesHeader()
	} else {
		cookiesContent := generateCookiesFile(encMgr, cookies)
		if strings.TrimSpace(cookiesContent) == "" {
			cookiesContent = cookiesHeader()
		}
		client.Cookies = cookiesContent

		lines := strings.Split(cookiesContent, "\n")
		slog.Info("Using cookies for authenticated download", "job_id", jobID, "user_id", job.ArchivedBy, "cookie_count", len(cookies), "cookies_bytes", len(cookiesContent), "line_count", len(lines))
	}

	if job.Kind == ManualCommentsKind || job.Kind == ManualLiveChatKind {
		return processManualCommentFetch(ctx, q, client, job)
	}
	if job.Kind == "playlist" {
		return processPlaylistJob(ctx, dbc, q, client, job)
	}
	if job.Kind == "metadata-catalog" {
		return processMetadataCatalogJob(ctx, q, client, job)
	}

	destDir := filepath.Join(spoolDir, "downloads", jobID)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}

	var infoPath string
	if job.Kind == "metadata" {
		return processMetadataJob(ctx, q, client, job, destDir)
	}
	if job.Refresh {
		infoPath = filepath.Join(destDir, "refresh.info.json")
		slog.Info("Refreshing metadata", "job_id", jobID, "url", job.URL)
		if err := client.DumpInfoJSON(ctx, job.URL, infoPath, "--no-playlist"); err != nil {
			return err
		}

		if err := client.WriteThumbnail(ctx, job.URL, destDir); err != nil {
			var execErr *ytdlp.ExecError
			if errors.As(err, &execErr) {
				slog.Warn("failed to fetch thumbnail", "job_id", jobID, "error", err, "stderr", execErr.Stderr)
			} else {
				slog.Warn("failed to fetch thumbnail", "job_id", jobID, "error", err)
			}
		}
		if err := client.WriteSubtitles(ctx, job.URL, destDir); err != nil {
			recordSubtitleFetchError(destDir, err)
			var execErr *ytdlp.ExecError
			if errors.As(err, &execErr) {
				slog.Warn("failed to fetch subtitles", "job_id", jobID, "error", err, "stderr", execErr.Stderr)
			} else {
				slog.Warn("failed to fetch subtitles", "job_id", jobID, "error", err)
			}
		}

		if client.LastPID > 0 {
			lastPID := int64(client.LastPID)
			_ = q.UpdateDownloadJobPID(ctx, &db.UpdateDownloadJobPIDParams{ID: job.ID, ProcessPid: &lastPID})
		}
	} else {
		slog.Info("Downloading", "job_id", jobID, "url", job.URL)

		if maxH, err := q.GetMaxDownloadHeight(ctx); err != nil {
			if !db.IsUndefinedColumnErr(err) {
				slog.Warn("failed to read download quality cap; downloading uncapped", "job_id", jobID, "error", err)
			}
		} else if maxH > 0 {
			client.MaxHeight = int(maxH)
			slog.Info("Applying download quality cap", "job_id", jobID, "max_height", maxH)
		}

		mediaURL, extraArgs := ytdlp.StripRewindExtraArgs(job.ExtraArgs)
		liveOpts, hasLiveHint, extraArgs := ytdlp.ParseLiveExtraArgs(extraArgs)

		pageURL := job.URL
		info, probeErr := client.GetInfo(ctx, pageURL, "--no-playlist")
		if _, channelErr := kickChannelSlug(pageURL); channelErr == nil && job.VideoID.Valid {
			saved, err := q.GetVideoByIDAndTenant(ctx, &db.GetVideoByIDAndTenantParams{ID: job.VideoID, TenantID: db.OSSTenant()})
			if err != nil {
				return fmt.Errorf("load original Kick capture: %w", err)
			}
			target, err := kickRetryTarget(pageURL, saved.Src, saved.Info.RawJSON(), info)
			if err != nil {
				return err
			}
			if target != pageURL {
				pageURL = target
				info, probeErr = client.GetInfo(ctx, pageURL, "--no-playlist")
				if probeErr != nil {
					return fmt.Errorf("probe original Kick recording: %w", probeErr)
				}
				if info == nil || info.CurrentlyLive() || !srcHasKickID(pageURL, info.ID) {
					return errors.New("Kick has not returned the original completed recording")
				}
				client.KickDVRTail = hasKickDVRCheckpoint(destDir)
				destDir = filepath.Join(destDir, "recording")
				if err := os.MkdirAll(destDir, 0o755); err != nil {
					return err
				}
			}
		}
		var probeLive bool
		var sourceSeconds float64
		if probeErr != nil {
			slog.Warn("live probe failed; continuing as VOD", "job_id", jobID, "url", pageURL, "error", probeErr)
		} else if info != nil {
			probeLive = info.CurrentlyLive()
			sourceSeconds = info.Duration
			if !probeLive && IsKickVODURL(pageURL) {
				// The original DVR flags and expiring live playlist refer to
				// the live session. Fetch this recording with VOD settings.
				mediaURL, hasLiveHint = "", false
			}
		}

		// --rewind-media-url is enqueue's live media sentinel; treat it as live-shaped.
		liveJob := probeLive || hasLiveHint || mediaURL != ""

		downloadURL := pageURL
		if mediaURL != "" {
			downloadURL = mediaURL
		}

		downloadArgs := []string{"--no-playlist"}
		if liveJob {
			client.Live = true
			liveOpts = applyLiveFromStart(true, liveOpts)
			downloadArgs = append(downloadArgs, ytdlp.LiveDownloadArgs(liveOpts)...)
			slog.Info("Live download mode", "job_id", jobID, "from_start", liveOpts.FromStart, "wait", liveOpts.Wait, "media_url_set", mediaURL != "")
		}
		if len(extraArgs) > 0 {
			downloadArgs = append(downloadArgs, extraArgs...)
		}

		// Stop-and-keep signals the yt-dlp process started below. The same
		// Client.LastPID is replaced when Download starts, so a signal sent at
		// the probe is not the capture we need to finish.
		watchCtx, watchStop := context.WithCancel(ctx)
		defer watchStop()
		go watchFinishRequest(watchCtx, q, job.ID, func() int { return client.LastPID })
		var watchDone sync.WaitGroup
		if liveJob {
			watchDone.Add(1)
			go func() {
				defer watchDone.Done()
				watchGrowingDownload(watchCtx, q, job, destDir, client.SegmentCacheDir)
			}()
		}

		dlErr := storage.RunMediaWriter(ctx, func(run context.Context) error {
			return downloadWithRecovery(run, downloadArgs, func(args []string) error {
				return client.Download(run, downloadURL, destDir, args...)
			}, func() bool {
				return downloadFinishRequested(run, q, job.ID)
			}, client.LogCallback)
		})
		watchStop()
		watchDone.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		keep := downloadFinishRequested(ctx, q, job.ID)
		// Kick can take the live endpoint offline before it serves ENDLIST.
		// Keep this claim and give only the original replay time to settle.
		if dlErr != nil && liveJob && !keep && job.VideoID.Valid && hasKickDVRCheckpoint(destDir) &&
			!errors.Is(dlErr, ytdlp.ErrProcessTreeStillRunning) {
			if saved, e := q.GetVideoByIDAndTenant(ctx, &db.GetVideoByIDAndTenantParams{ID: job.VideoID, TenantID: db.OSSTenant()}); e == nil {
				if target, ok := KickRecoveryURL(saved.Src, saved.Info.RawJSON()); ok {
					replayDir := filepath.Join(destDir, "recording")
					for attempt := 0; attempt < 6; attempt++ {
						if attempt > 0 {
							select {
							case <-ctx.Done():
								return ctx.Err()
							case <-time.After(15 * time.Second):
							}
						}
						if downloadFinishRequested(ctx, q, job.ID) {
							keep = true
							break
						}
						replay, e := client.GetInfo(ctx, target, "--no-playlist")
						if e != nil || replay == nil || replay.CurrentlyLive() || !srcHasKickID(target, replay.ID) || replay.Duration <= 0 {
							continue
						}
						if err := os.MkdirAll(replayDir, 0o755); err != nil {
							return err
						}
						client.Live, client.KickDVRTail = false, true
						client.LogCallback("stdout", "[rewind] Live feed ended. Checking the matching Kick replay for missing fragments.")
						dlErr = storage.RunMediaWriter(ctx, func(run context.Context) error {
							return client.Download(run, target, replayDir, "--no-playlist")
						})
						if dlErr == nil {
							destDir, mediaURL, sourceSeconds = replayDir, "", replay.Duration
							break
						}
						if errors.Is(dlErr, ytdlp.ErrProcessTreeStillRunning) || ctx.Err() != nil {
							return dlErr
						}
					}
				}
			}
		}
		finishCtx, finishCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		// A live DVR has no trustworthy final duration on transport failure.
		// Leave its playlist and checkpoint open for the next attempt.
		incremental := false
		if job.VideoID.Valid && (liveJob || keep || client.KickDVRTail) {
			if v, err := q.GetVideoByID(finishCtx, job.VideoID); err == nil && v.VideoPath != nil {
				incremental = filepath.Base(*v.VideoPath) == livedvr.Name(uuidString(job.VideoID), jobID)
			}
		}
		if dlErr == nil && incremental && !keep {
			// The last publish can fall between two 5s watcher ticks. Complete
			// the preview and the short caption interval before archive ingest.
			if err := publishDVRFinal(finishCtx, q, job, destDir, client.SegmentCacheDir); err != nil {
				slog.Warn("publish final DVR fragments", "job_id", jobID, "error", err)
			}
		}
		if dlErr != nil && !keep && (incremental || partialCaptureIncomplete(finishCtx, destDir, sourceSeconds)) {
			slog.Warn("download failed before a complete file; leaving the video unfinished", "job_id", jobID, "source_seconds", sourceSeconds, "error", dlErr)
			finishCancel()
			return dlErr
		}
		if dlErr != nil {
			if !keep {
				finishOpenDownload(finishCtx, q, job, destDir)
				finishCancel()
				return dlErr
			}
			slog.Info("download stopped early; keeping captured media", "job_id", jobID, "error", dlErr)
			if err := prepareKeptSpool(ctx, destDir); err != nil {
				finishOpenDownload(finishCtx, q, job, destDir)
				finishCancel()
				return fmt.Errorf("stop and keep: %w", err)
			}
		} else if keep {
			if err := stampCapturedDuration(ctx, destDir); err != nil {
				slog.Warn("could not record captured duration", "job_id", jobID, "error", err)
			}
		}
		// A finished VOD is published by ingest after yt-dlp exits. Closing the
		// ingest here would store a partial file when the download failed, and
		// a successful VOD does not need the live playable remux.
		// Ingest converts a finished DVR once. Keep serving the EVENT
		// playlist until the verified archive has actually replaced it.
		if !incremental && (liveJob || keep || dlErr != nil) {
			finishOpenDownload(finishCtx, q, job, destDir)
		}
		finishCancel()

		if mediaURL != "" {
			pageInfoPath := filepath.Join(destDir, "page.info.json")
			if err := client.DumpInfoJSON(ctx, job.URL, pageInfoPath, "--no-playlist"); err != nil {
				slog.Warn("failed to dump page info.json for media-url download", "job_id", jobID, "error", err)
			} else {
				infoPath = pageInfoPath
			}
		}

		if infoPath == "" {
			found, ferr := firstInfoJSON(destDir)
			if ferr != nil && downloadFinishRequested(ctx, q, job.ID) {
				pageInfo := filepath.Join(destDir, "page.info.json")
				if derr := client.DumpInfoJSON(ctx, job.URL, pageInfo, "--no-playlist"); derr != nil {
					return fmt.Errorf("stop and keep: %w", ferr)
				}
				found = pageInfo
				if err := stampCapturedDuration(ctx, destDir); err != nil {
					slog.Warn("could not record captured duration", "job_id", jobID, "error", err)
				}
			} else if ferr != nil {
				return ferr
			}
			infoPath = found
		}

		if client.LastPID > 0 {
			lastPID := int64(client.LastPID)
			_ = q.UpdateDownloadJobPID(ctx, &db.UpdateDownloadJobPIDParams{ID: job.ID, ProcessPid: &lastPID})
		}
	}

	if err := markDownloadSucceeded(ctx, q, &db.MarkDownloadJobSucceededParams{ID: job.ID, SpoolDir: &destDir, InfoJsonPath: &infoPath}); err != nil {
		return err
	}

	_, err = ingest.EnqueueForDownload(ctx, q, job)
	return err
}

func checkDownloadWriteVolumes(ctx context.Context, spoolDir string) error {
	checks := []downloadVolumeThreshold{
		{Root: spoolDir, MinBytes: uint64(max(0, runtimecfg.Int(ctx, "storage.spool_min_free_bytes"))), MinPercent: runtimecfg.Int(ctx, "storage.spool_min_free_percent")},
		{Root: strings.TrimSpace(os.Getenv("DOWNLOADS_DIR")), MinBytes: uint64(max(0, runtimecfg.Int(ctx, "storage.downloads_min_free_bytes"))), MinPercent: runtimecfg.Int(ctx, "storage.downloads_min_free_percent")},
	}
	if checks[1].Root == "" {
		checks[1].Root = "/downloads"
	}
	return checkDownloadVolumeThresholds(checks)
}

type downloadVolumeThreshold struct {
	Root       string
	MinBytes   uint64
	MinPercent int
}

func checkDownloadVolumeThresholds(checks []downloadVolumeThreshold) error {
	type aggregate struct {
		root       string
		minBytes   uint64
		minPercent int
	}
	byRoot := make(map[string]aggregate, len(checks))
	order := make([]string, 0, len(checks))
	for _, check := range checks {
		root := filepath.Clean(check.Root)
		if root == "." {
			continue
		}
		current, ok := byRoot[root]
		if !ok {
			current.root = check.Root
			order = append(order, root)
		}
		if check.MinBytes > current.minBytes {
			current.minBytes = check.MinBytes
		}
		if check.MinPercent > current.minPercent {
			current.minPercent = check.MinPercent
		}
		byRoot[root] = current
	}
	for _, key := range order {
		check := byRoot[key]
		if _, err := storage.CheckMinimumFree(check.root, check.minBytes, check.minPercent); err != nil {
			return err
		}
	}
	return nil
}

type logPersistencePolicy struct {
	lastProgress time.Time
	now          func() time.Time
}

func (p *logPersistencePolicy) shouldPersist(line string) bool {
	if benignHLSLogLine(line) {
		return false
	}
	if strings.HasPrefix(line, "frame=") || strings.HasPrefix(line, "size=") {
		now := p.now()
		if !p.lastProgress.IsZero() && now.Sub(p.lastProgress) < 10*time.Second {
			return false
		}
		p.lastProgress = now
	}
	return true
}

func shouldPersistYTDLPLine(line string, policy *logPersistencePolicy, heartbeat func()) bool {
	heartbeat()
	return policy.shouldPersist(line)
}

func benignHLSLogLine(line string) bool {
	// Only suppress exact, informational HLS demuxer messages. A message that
	// merely mentions the same phrases (especially a warning/error) is retained.
	if !strings.HasPrefix(line, "[hls @ ") {
		return false
	}
	close := strings.Index(line, "] ")
	if close < 0 {
		return false
	}
	message := line[close+2:]
	for _, tag := range []string{"#EXT-X-PROGRAM-DATE-TIME", "#EXT-X-DATERANGE", "#EXT-X-VERSION"} {
		if strings.HasPrefix(message, "Skip ('"+tag+":") || strings.HasPrefix(message, "Skip ('"+tag+"'") {
			return !strings.Contains(strings.ToLower(message), "error") && !strings.Contains(strings.ToLower(message), "warning")
		}
	}
	return strings.HasPrefix(message, "Opening '") && strings.HasSuffix(message, " for reading") &&
		!strings.Contains(strings.ToLower(message), "error") && !strings.Contains(strings.ToLower(message), "warning")
}

// applyLiveFromStart records the stream from the beginning unless the job
// passed --no-live-from-start (ForceEdge). A VOD is left unchanged.
func applyLiveFromStart(live bool, opts ytdlp.LiveOpts) ytdlp.LiveOpts {
	if !live {
		return opts
	}
	if opts.ForceEdge {
		opts.FromStart = false
		return opts
	}
	opts.FromStart = true
	return opts
}

func generateCookiesFile(encMgr *encryption.Manager, cookies []*db.GetUserCookiesRow) string {
	if len(cookies) == 0 {
		return ""
	}

	var lines []string
	lines = append(lines, "# Netscape HTTP Cookie File")
	lines = append(lines, "# This is a generated file! Do not edit.")

	skipped := 0
	youtubeCookies := 0

	for _, cookie := range cookies {
		if strings.Contains(cookie.Domain, "youtube") {
			youtubeCookies++
		}

		var cookieValue crypto.EncryptedString = cookie.Value
		if err := encryption.Decrypt(encMgr, &cookieValue); err != nil {
			slog.Error("failed to decrypt cookie value", "error", err, "domain", cookie.Domain, "name", cookie.Name)
			skipped++
			continue
		}
		value, valid := cookieValue.Get()
		if !valid {
			slog.Warn("cookie value invalid after decryption", "domain", cookie.Domain, "name", cookie.Name)
			skipped++
			continue
		}

		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%d\t%s\t%s",
			cookie.Domain,
			cookie.Flag,
			cookie.Path,
			cookie.Secure,
			cookie.Expiration,
			cookie.Name,
			value,
		)
		lines = append(lines, line)
	}

	slog.Info("Cookie generation complete", "total", len(cookies), "youtube_cookies", youtubeCookies, "generated_lines", len(lines)-2, "skipped", skipped)

	return strings.Join(lines, "\n")
}

func cookiesHeader() string {
	return "# Netscape HTTP Cookie File\n# This is a generated file! Do not edit.\n"
}

func persistNetscapeCookies(ctx context.Context, q *db.Queries, encMgr *encryption.Manager, userID pgtype.UUID, cookiesContent string) {
	cookiesContent = strings.TrimSpace(cookiesContent)
	if cookiesContent == "" {
		return
	}

	normalizedContent := strings.ReplaceAll(cookiesContent, "\r\n", "\n")
	normalizedContent = strings.ReplaceAll(normalizedContent, "\r", "\n")
	lines := strings.Split(normalizedContent, "\n")

	validCount := 0
	invalidCount := 0

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		parts := strings.Split(trimmed, "\t")
		if len(parts) < 7 {
			invalidCount++
			continue
		}
		expiration, err := strconv.ParseInt(parts[4], 10, 64)
		if err != nil {
			invalidCount++
			continue
		}

		encryptedValue, err := encryption.Encrypt(encMgr, parts[6])
		if err != nil {
			invalidCount++
			continue
		}

		if err := q.InsertCookie(ctx, &db.InsertCookieParams{
			UserID:     userID,
			Domain:     parts[0],
			Flag:       parts[1],
			Path:       parts[2],
			Secure:     parts[3],
			Expiration: expiration,
			Name:       parts[5],
			Value:      encryptedValue,
		}); err != nil {
			invalidCount++
			continue
		}
		validCount++
	}

	if validCount > 0 {
		slog.Info("persisted updated cookies", "user_id", userID, "valid", validCount, "invalid", invalidCount)
	}
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return fmtUUID(u.Bytes)
}

func fmtUUID(b [16]byte) string {
	return strings.ToLower(
		fmt.Sprintf(
			"%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x",
			b[0], b[1], b[2], b[3],
			b[4], b[5],
			b[6], b[7],
			b[8], b[9],
			b[10], b[11], b[12], b[13], b[14], b[15],
		),
	)
}
