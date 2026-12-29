package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/automarkers"
	"thirdcoast.systems/rewind/internal/clipjudge"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/videoid"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/format"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

// processAssetRegenerationJob handles regeneration of assets for an existing video
func processAssetRegenerationJob(ctx context.Context, q *db.Queries, job *db.DequeueIngestJobRow) error {
	slog.Info("processing asset regeneration job", "ingest_job_id", job.IngestJobID, "download_job_id", job.DownloadJobID, "video_id", job.VideoID)

	// VideoID is now returned directly from DequeueIngestJob
	if !job.VideoID.Valid {
		return errors.New("asset regeneration job has no video_id")
	}

	// Get the existing video by ID
	videoRow, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return fmt.Errorf("get video by id: %w", err)
	}
	if videoRow.TenantID.Valid && videoRow.TenantID.Bytes != [16]byte{} {
		if incoming, scoped := plugin.TenantScope(ctx); scoped && incoming != videoRow.TenantID.String() {
			return errors.New("asset regeneration tenant scope mismatch")
		}
		ctx = plugin.WithTenantScope(ctx, videoRow.TenantID.String(), true)
	} else if plugin.LiveIngest() != nil {
		return errors.New("live asset regeneration requires a workspace tenant")
	}

	videoID := videoRow.ID.String()

	// Resolve video_path: use DB value, or discover on disk if NULL
	var videoPath string
	if videoRow.VideoPath != nil && strings.TrimSpace(*videoRow.VideoPath) != "" {
		videoPath = *videoRow.VideoPath
	} else {
		// video_path not set in DB - try to find the file at the canonical location
		dir := filepath.Join(downloadsDir(), videoID)
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		discovered := pickPreferredVideoPath(ctx, files)
		if discovered == "" {
			videoPath = ""
			slog.Info("video_path unset; will resolve via MasterSource", "video_id", videoID)
		} else {
			videoPath = discovered
			slog.Info("discovered video file on disk (video_path was NULL)", "video_id", videoID, "path", videoPath)

			// Persist the discovered path so future operations don't need to re-discover
			if err := q.UpdateVideoPath(ctx, &db.UpdateVideoPathParams{ID: videoRow.ID, VideoPath: &videoPath}); err != nil {
				slog.Warn("failed to persist discovered video_path", "video_id", videoID, "error", err)
			}
		}
	}
	if strings.TrimSpace(videoPath) != "" && segmentCaptureNeedsRebase(videoRow.AssetsStatus, videoPath, videoRow.FileHash) {
		receipt := filepath.Join(filepath.Dir(videoPath), videoID+".segment-capture.json")
		if _, statErr := os.Lstat(receipt); statErr == nil {
			marker := segmentCaptureQueuedStatus(time.Now(), videoPath)
			if err := updateVideoAssetsStatus(ctx, q, videoID, map[string]any{segmentCaptureStatusKey: marker}); err != nil {
				slog.Warn("failed to queue segment capture rebase", "video_id", videoID, "error", err)
			}
		} else if !os.IsNotExist(statErr) {
			slog.Warn("failed to inspect segment capture receipt", "video_id", videoID, "error", statErr)
		}
	}

	work, err := prepareAssetWork(ctx, videoID, videoPath)
	if err != nil {
		return fmt.Errorf("resolve asset source for %s: %w", videoID, err)
	}
	defer work.Cleanup()

	// Parse the existing info JSON to get duration
	var info ytdlpInfo
	_ = json.Unmarshal(videoRow.Info.RawJSON(), &info)
	norm := normalizeInfo(videoRow.Info.RawJSON())

	slog.Info("regenerating assets", "video_id", videoID, "ffmpeg_src", work.Src, "out_dir", work.Dir, "duration", loggedInt32(norm.DurationSeconds))

	// Catchup reads duration_seconds. Prefer that over info JSON so both checks
	// use one known length and a 2ms cue-end gap cannot pass only one of them.
	seekDur := videoRow.DurationSeconds
	if seekCheckDuration(seekDur) == 0 {
		seekDur = norm.DurationSeconds
	}
	attemptState := map[string]any{}
	copyAttemptKeys(attemptState, videoRow.AssetsStatus)
	assetHash := fileHashString(videoRow.FileHash)

	// Determine which assets to regenerate
	scope := "all"
	if job.AssetScope != nil && strings.TrimSpace(*job.AssetScope) != "" {
		scope = strings.TrimSpace(*job.AssetScope)
	}
	slog.Info("asset regeneration scope", "video_id", videoID, "scope", scope)

	// Streams first so the manifest exists before thumbnails and the long
	// decodes. Seek still runs last: a full job queues it and returns.
	dur := ingestDuration(norm.DurationSeconds)
	for _, step := range assetRegenSteps(scope) {
		switch step {
		case "streams":
			setIngestStep(ctx, "streams", 0)
			if st, err := os.Stat(work.Src); err == nil && st.Mode().IsRegular() {
				writeStreamsManifest(ctx, work.Src)
			}
			setIngestPercent(ctx, 100)
		case "thumbnail":
			setIngestStep(ctx, "thumbnail", 0)
			if p, genErr := generateVideoThumbnail(ctx, work.Src, work.Dir, videoID, true); genErr != nil {
				slog.Warn("failed to generate thumbnail", "video_id", videoID, "error", genErr)
			} else {
				slog.Info("regenerated thumbnail", "video_id", videoID, "path", *p)
				if err := q.UpdateVideoThumbnailPath(ctx, &db.UpdateVideoThumbnailPathParams{ID: videoRow.ID, ThumbnailPath: p}); err != nil {
					slog.Warn("failed to update thumbnail path", "video_id", videoID, "error", err)
				}
				if err := persistDirToBlob(ctx, videoID, work.Dir); err != nil {
					slog.Warn("persist thumbnail to blob failed", "video_id", videoID, "error", err)
				}
			}
			setIngestPercent(ctx, 100)
		case "preview":
			setIngestStep(ctx, "preview", previewStepSeconds)
			if genErr := generateVideoPreview(ctx, work.Src, work.Dir, videoID, true); genErr != nil {
				slog.Warn("failed to generate preview", "video_id", videoID, "error", genErr)
			} else {
				slog.Info("regenerated preview", "video_id", videoID)
			}
			setIngestPercent(ctx, 100)
		case "waveform":
			setIngestStep(ctx, "waveform", dur)
			if ok, genErr := generateVideoWaveform(ctx, work.Src, work.Dir, videoID, norm.DurationSeconds, true); genErr != nil {
				slog.Warn("failed to generate waveform assets", "video_id", videoID, "error", genErr)
			} else if ok {
				slog.Info("regenerated waveform", "video_id", videoID)
			}
			setIngestPercent(ctx, 100)
		case "captions":
			// All-assets regen continues a missing or partial transcript. It does not
			// replace captions that already cover the file. The Captions button does.
			setIngestStep(ctx, "captions", 0)
			if scope == "captions" {
				if err := enqueueCaptionReplace(ctx, q, videoRow.ID); err != nil {
					slog.Warn("enqueue caption replacement failed", "video_id", videoID, "error", err)
				} else {
					slog.Info("enqueued caption replacement", "video_id", videoID)
				}
			} else if err := enqueueTranscriptIfMissing(ctx, q, videoRow.ID, work.Src); err != nil {
				slog.Warn("enqueue transcribe ml job failed", "video_id", videoID, "error", err)
				rememberAssetFailure(attemptState, "transcribe", assetHash, err)
				if uErr := updateVideoAssetsStatus(ctx, q, videoID, attemptState); uErr != nil {
					slog.Warn("record transcribe failure", "video_id", videoID, "error", uErr)
				}
			}
			setIngestPercent(ctx, 100)
		case "seek":
			setIngestStep(ctx, "seek", dur)
			var seekErr error
			switch scheduleSeek(scope) {
			case seekNow:
				seekErr = generateSeekAssets(ctx, work.Src, work.Dir, videoID, seekDur)
			case seekAfter:
				if err := enqueueDeferredSeek(ctx, q, videoRow.ID); err != nil {
					slog.Warn("enqueue seek after fast assets failed", "video_id", videoID, "error", err)
					seekErr = generateSeekAssets(ctx, work.Src, work.Dir, videoID, seekDur)
				}
			}
			if seekErr != nil {
				rememberAssetFailure(attemptState, "seek", assetHash, seekErr)
				// A failed rebuild may have invalidated an earlier successful verification.
				levels, verifyErr := verifySeekAssetsDetailed(filepath.Join(work.Dir, videoID+".video.mp4"), seekCheckDuration(seekDur), ctx)
				if verifyErr == nil {
					attemptState["seek"] = levels
				} else {
					attemptState["seek"] = false
				}
				if uErr := updateVideoAssetsStatus(ctx, q, videoID, attemptState); uErr != nil {
					slog.Warn("record seek failure", "video_id", videoID, "error", uErr)
				}
				return seekErr
			}
			setIngestPercent(ctx, 100)
		}
	}

	if err := persistDirToBlob(ctx, videoID, work.Dir); err != nil {
		slog.Warn("persist regenerated assets to blob failed", "video_id", videoID, "error", err)
	}

	slog.Info("asset regeneration complete", "video_id", videoID)

	statusPath := work.Src
	if st, err := os.Stat(work.Src); err != nil || !st.Mode().IsRegular() {
		statusPath = filepath.Join(work.Dir, videoID+".video.mp4")
	}
	status := verifyAllAssetStatusFor(statusPath, videoID, videoRow.FileHash, storedPrimaryTranscript(ctx, q, videoRow.ID), seekCheckDuration(seekDur))
	applyAttemptState(status, attemptState, assetHash)
	if videoRow.VideoPath != nil && isPrivateMasterKey(*videoRow.VideoPath) {
		omitRemoteSourceStatus(status)
	}
	if err := updateVideoAssetsStatus(ctx, q, videoID, status); err != nil {
		slog.Warn("failed to update assets_status after regeneration", "video_id", videoID, "error", err)
	}

	// Link the download job to the video
	if err := linkIngestVideo(ctx, q, job.DownloadJobID, job.IngestJobID, videoRow.ID); err != nil {
		slog.Warn("failed to link download job video", "error", err)
	}

	return q.MarkIngestJobSucceeded(ctx, job.IngestJobID)
}

const (
	seekSkip  = "skip"
	seekNow   = "now"
	seekAfter = "after"
)

// scheduleSeek reports when seek sheets run. A full job defers them so the
// worker can finish posters for every queued video before decoding one master.
func scheduleSeek(scope string) string {
	switch strings.TrimSpace(scope) {
	case "seek":
		return seekNow
	case "all":
		return seekAfter
	default:
		return seekSkip
	}
}

func generateSeekAssets(ctx context.Context, src, dir, videoID string, duration *int32) error {
	succeeded, genErr := finishSeekAssets(ctx, src, dir, duration, runFFmpegSeekSheets)
	if genErr != nil || !succeeded {
		if genErr == nil {
			genErr = errors.New("seek assets incomplete")
		}
		slog.Warn("failed to generate seek assets", "video_id", videoID, "error", genErr)
		return genErr
	}
	slog.Info("regenerated seek assets", "video_id", videoID)
	return nil
}

func linkIngestVideo(ctx context.Context, q *db.Queries, downloadID, ingestID, videoID pgtype.UUID) error {
	if err := q.LinkDownloadJobVideo(ctx, &db.LinkDownloadJobVideoParams{ID: downloadID, VideoID: videoID}); err != nil {
		return err
	}
	return q.SetIngestJobVideo(ctx, &db.SetIngestJobVideoParams{ID: ingestID, VideoID: videoID})
}

func enqueueDeferredSeek(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	active, err := q.GetActiveAssetJobsForVideo(ctx, videoID)
	if err != nil {
		return err
	}
	for _, job := range active {
		if job == nil || job.AssetScope == nil {
			continue
		}
		if strings.TrimSpace(*job.AssetScope) == "seek" {
			slog.Info("seek already queued", "video_id", videoID)
			return nil
		}
	}
	scope := "seek"
	if _, err := q.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{
		VideoID:    videoID,
		AssetScope: &scope,
	}); err != nil {
		return err
	}
	slog.Info("enqueued seek after fast assets", "video_id", videoID)
	return nil
}

func omitRemoteSourceStatus(status map[string]any) {
	// The source remains in R2, so local source/hash/MP4/caption checks do not
	// apply. Derived asset checks still reflect generated temp files.
	delete(status, "video_file")
	delete(status, "file_hash")
	delete(status, "faststart")
	delete(status, "captions_clean")
}

// ingestMediaKind is "metadata" only for skip-download jobs that still have no
// video file. Any real path (or a later full download of the same src) is "file".
func ingestMediaKind(jobKind string, videoPath *string) string {
	if videoPath != nil && strings.TrimSpace(*videoPath) != "" {
		return "file"
	}
	if strings.TrimSpace(jobKind) == "metadata" {
		return "metadata"
	}
	return "file"
}

func processIngestJob(ctx context.Context, dbc *db.DatabaseConnection, q *db.Queries, job *db.DequeueIngestJobRow) error {
	// This handles normal ingest from a download job with info.json
	if job.InfoJsonPath == nil || strings.TrimSpace(*job.InfoJsonPath) == "" {
		return errors.New("missing info_json_path on download job")
	}
	infoPath := *job.InfoJsonPath

	b, err := os.ReadFile(infoPath)
	if err != nil {
		// A previous ingest may have moved only the metadata. A retained
		// closed recording takes priority over rebuilding the shorter prefix.
		if job.VideoID.Valid && os.IsNotExist(err) {
			if job.Kind == "video" && !job.Refresh && job.SpoolDir != nil {
				if handled, recoverErr := recoverKickSpool(ctx, q, job); handled || recoverErr != nil {
					return recoverErr
				}
			}
			slog.Warn("spool cleaned up but video exists - converting to asset regeneration",
				"ingest_job_id", job.IngestJobID, "video_id", job.VideoID)
			return processAssetRegenerationJob(ctx, q, job)
		}
		return fmt.Errorf("read info json: %w", err)
	}

	var info ytdlpInfo
	_ = json.Unmarshal(b, &info)
	norm := normalizeInfo(b)

	// Prefer the *input URL* as the stable src, rather than yt-dlp's webpage_url,
	// so embeds don't accidentally get re-attributed to the extractor's domain.
	// Live sessions override this below so channel pages are not reused across streams.
	rawJobURL := strings.TrimSpace(job.URL)
	src := rawJobURL
	canonicalDomain := ""
	expandedJobURL := ""
	if src != "" {
		if expanded, err := videoid.ExpandAndCanonicalizeURL(ctx, src); err == nil {
			expandedJobURL = expanded.ExpandedURL
			src = expandedJobURL
			canonicalDomain = expanded.CanonicalDomain
		}
		if normalized, canon2, err := videoid.NormalizeSourceURL(src); err == nil && strings.TrimSpace(normalized) != "" {
			src = normalized
			if canon2 != "" {
				canonicalDomain = canon2
			}
		}
	}

	// Fall back to yt-dlp URLs only if the job URL is missing.
	if src == "" {
		src = strings.TrimSpace(info.WebpageURL)
		if src == "" {
			src = strings.TrimSpace(info.OriginalURL)
		}
		if src != "" {
			if expanded, err := videoid.ExpandAndCanonicalizeURL(ctx, src); err == nil {
				src = expanded.ExpandedURL
				canonicalDomain = expanded.CanonicalDomain
			}
			if normalized, canon2, err := videoid.NormalizeSourceURL(src); err == nil && strings.TrimSpace(normalized) != "" {
				src = normalized
				if canon2 != "" {
					canonicalDomain = canon2
				}
			}
		}
	}

	src, candidates := resolveVideosSrc(videosSrcInput{
		RawJobURL:       rawJobURL,
		ExpandedJobURL:  expandedJobURL,
		JobDerivedSrc:   src,
		WebpageURL:      strings.TrimSpace(info.WebpageURL),
		OriginalURL:     strings.TrimSpace(info.OriginalURL),
		InfoID:          strings.TrimSpace(info.ID),
		CaptureID:       strings.TrimSpace(info.CaptureID),
		CanonicalDomain: canonicalDomain,
		LiveStatus:      info.LiveStatus,
		IsLive:          info.IsLive,
		WasLive:         info.WasLive,
	})
	if src != "" {
		if _, canon2, err := videoid.NormalizeSourceURL(src); err == nil && canon2 != "" {
			canonicalDomain = canon2
		}
	}
	if src == "" {
		src = filepath.Base(infoPath)
	}

	title := format.PlainTitle(info.Title)
	if title == "" {
		title = src
	}

	existing, err := selectIngestVideo(ctx, q, job.VideoID, candidates)
	if err != nil {
		return fmt.Errorf("select existing video: %w", err)
	}

	if existing != nil && existing.DeletedAt.Valid {
		if err := storage.RestoreVideoForRearchive(ctx, dbc, existing.ID, job.DownloadJobID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.New("this video is scheduled for deletion and this download cannot restore it")
			}
			return fmt.Errorf("restore video for re-archive: %w", err)
		}
	}

	// If we found an existing row by any candidate, do not rewrite src here.
	// Rewriting src would require a dedicated migration/merge strategy.
	if existing != nil {
		src = existing.Src
	}

	// We are migrating to normalized `video_comments`; keep `videos.comments` empty to avoid
	// massive JSONB rows. Preserve existing `videos.comments` only to avoid destructive updates.
	comments := []byte("[]")
	if existing != nil {
		comments = existing.Comments
	}

	// Preserve existing permanent paths during refreshes; some refresh jobs only fetch metadata.
	var preservedVideoPath *string
	var preservedThumbPath *string
	if existing != nil {
		preservedVideoPath = existing.VideoPath
		preservedThumbPath = existing.ThumbnailPath
	}

	// Determine the video UUID.
	// - Refresh: keep the existing UUID (do not rewrite storage paths).
	// - New: deterministic UUIDv5 based on canonical domain + yt-dlp info.id.
	videoRowID := pgUUIDFromGoogle(uuid.New())
	if existing != nil {
		videoRowID = existing.ID
	} else {
		videoMetaID := strings.TrimSpace(info.ID)
		if videoMetaID != "" && canonicalDomain != "" {
			videoRowID = pgUUIDFromGoogle(videoid.VideoUUID(canonicalDomain, videoMetaID))
		}
	}

	gradStart, gradEnd, gradAngle := placeholderGradientForVideoID(videoRowID.String())
	videoArchivedBy := job.ArchivedBy
	if existing != nil {
		videoArchivedBy = existing.ArchivedBy
	}

	infoVI, err := videoinfo.NewVideoInfo(b)
	if err != nil {
		slog.Warn("failed to parse info JSON into VideoInfo", "error", err)
	}

	video, err := q.InsertVideo(ctx, &db.InsertVideoParams{
		ID:                 videoRowID,
		Src:                src,
		ArchivedBy:         videoArchivedBy,
		Title:              title,
		ThumbGradientStart: &gradStart,
		ThumbGradientEnd:   &gradEnd,
		ThumbGradientAngle: &gradAngle,
		Description:        norm.Description,
		Tags:               norm.Tags,
		Uploader:           norm.Uploader,
		UploaderID:         norm.UploaderID,
		ChannelID:          norm.ChannelID,
		UploadDate:         norm.UploadDate,
		DurationSeconds:    norm.DurationSeconds,
		ViewCount:          norm.ViewCount,
		LikeCount:          norm.LikeCount,
		Info:               infoVI,
		Comments:           comments,
		VideoPath:          preservedVideoPath,
		ThumbnailPath:      preservedThumbPath,
		FileHash:           nil,
		FileSize:           nil,
		ProbeData:          nil,
		Media:              ingestMediaKind(job.Kind, preservedVideoPath),
		TenantID:           db.OSSTenant(),
	})
	if err != nil {
		return fmt.Errorf("insert video: %w", err)
	}
	attachChannel(ctx, q, video, src, infoVI)
	automarkers.IngestFromInfoJSON(ctx, q, video, b)

	// Transcript ingest (best-effort). Intended for search.
	subtitleState := "pending"
	subtitleError := ""
	if job.SpoolDir != nil && strings.TrimSpace(*job.SpoolDir) != "" {
		capPath, lang, ok := findCaptionFilePath(infoPath, *job.SpoolDir)
		if ok {
			if err := ingestTranscriptFile(ctx, q, video.ID, lang, capPath); err != nil {
				slog.Warn("failed to ingest transcript", "video_id", video.ID, "path", capPath, "error", err)
				subtitleState, subtitleError = "failed", err.Error()
			} else {
				slog.Info("Transcript ingested", "video_id", video.ID, "lang", lang)
				subtitleState = subtitleKindFromInfo(b)
			}
		} else if strings.TrimSpace(job.Kind) == "metadata" {
			failurePath := filepath.Join(*job.SpoolDir, "subtitle-fetch.error")
			if failure, err := os.ReadFile(failurePath); err == nil && strings.TrimSpace(string(failure)) != "" {
				subtitleState, subtitleError = "failed", strings.TrimSpace(string(failure))
				_ = os.Remove(failurePath)
			} else {
				subtitleState = "unavailable"
			}
		}
	}
	if subtitleState != "pending" {
		if err := q.SetVideoSubtitleState(ctx, &db.SetVideoSubtitleStateParams{ID: video.ID, SubtitleState: subtitleState, LastError: subtitleError}); err != nil {
			slog.Warn("failed to set subtitle state", "video_id", video.ID, "error", err)
		}
	}

	// Comments and live chat are imported only through explicit manual actions.
	// Ordinary media/metadata ingest leaves existing sidecars and saved rows alone.

	// Asset generation/regeneration logic
	var videoPath *string
	var thumbPath *string
	var fileHash *string
	var fileSize *int64

	preview := filepath.Join(downloadsDir(), video.ID.String(), livedvr.Name(video.ID.String(), job.DownloadJobID.String()))
	finishDVR := strings.TrimSpace(job.Kind) != "metadata" && existing != nil && existing.IngestOpen && preservedVideoPath != nil && filepath.Clean(*preservedVideoPath) == preview

	// FORMAT-SPECIFIC DOWNLOAD: When extra_args contains -f, this is a supplementary
	// format download (e.g. a specific quality chip). Don't overwrite the main video.
	// Instead, store the downloaded file alongside it and regenerate HLS.
	if !finishDVR && isFormatSpecificDownload(job.ExtraArgs) && existing != nil && preservedVideoPath != nil && *preservedVideoPath != "" {
		slog.Info("format-specific download detected, merging without overwrite",
			"video_id", video.ID, "extra_args", job.ExtraArgs)

		if job.SpoolDir != nil && *job.SpoolDir != "" {
			if err := mergeFormatDownload(ctx, video.ID.String(), *job.SpoolDir, *preservedVideoPath); err != nil {
				slog.Error("failed to merge format download", "video_id", video.ID, "error", err)
			}
		}

		// Link the download job to the video
		if err := linkIngestVideo(ctx, q, job.DownloadJobID, job.IngestJobID, video.ID); err != nil {
			return fmt.Errorf("link download job video: %w", err)
		}
		return q.MarkIngestJobSucceeded(ctx, job.IngestJobID)
	}

	// Keep retries attached to this row even if the spool move is interrupted.
	if err := linkIngestVideo(ctx, q, job.DownloadJobID, job.IngestJobID, video.ID); err != nil {
		return fmt.Errorf("link download job before moving media: %w", err)
	}

	// Move files from spool to permanent storage. The remux reports percent
	// from ffmpeg -progress against the known duration.
	if job.SpoolDir != nil && *job.SpoolDir != "" {
		setIngestStep(ctx, "normalize", ingestDuration(norm.DurationSeconds))
		videoPath, thumbPath, fileHash, fileSize, err = moveVideoToPermanentStorage(ctx, video.ID.String(), *job.SpoolDir, func(path string) error {
			if strings.TrimSpace(job.Kind) == "metadata" {
				return nil
			}
			if finishDVR {
				probe, err := ffmpeg.Probe(ctx, path)
				if err != nil {
					return err
				}
				if !ffmpeg.IsStreamableMP4(probe) || probe.VideoStreams == 0 || !(probe.Duration > 0) || probe.Duration > math.MaxInt32 ||
					(existing.PlayableThrough != nil && probe.Duration+1 < *existing.PlayableThrough) {
					return fmt.Errorf("final archive does not cover the published live recording")
				}
				seconds := int32(math.Round(probe.Duration))
				tq, tx, err := dbc.NewWithTX(ctx)
				if err != nil {
					return err
				}
				defer tx.Rollback(ctx)
				if err := publishIngestMedia(ctx, tq, video.ID, path, nil, nil); err != nil {
					return err
				}
				if err := tq.CloseVideoIngest(ctx, &db.CloseVideoIngestParams{ID: video.ID, DurationSeconds: &seconds}); err != nil {
					return err
				}
				if err := diarize.BindFinal(ctx, tq, video.ID, preview, path); err != nil {
					return fmt.Errorf("bind live speakers to archive: %w", err)
				}
				if err := tx.Commit(ctx); err != nil {
					return err
				}
				norm.DurationSeconds = &seconds
				video.IngestOpen = false
				return nil
			}
			return publishIngestMedia(ctx, q, video.ID, path, nil, nil)
		})
		if err != nil {
			return fmt.Errorf("move video to permanent storage: %w", err)
		}
	}

	if finishDVR && (videoPath == nil || video.IngestOpen) {
		return errors.New("live recording has no completed archive to publish")
	}

	// Metadata-only jobs must never write a video_path (thumbnails/info.json are fine).
	if strings.TrimSpace(job.Kind) == "metadata" {
		videoPath = preservedVideoPath
		fileHash = nil
		fileSize = nil
	}

	// Preserve existing permanent paths if the spool dir didn't contain a new video/thumbnail,
	// or if this is a regeneration job (no spool dir)
	if videoPath == nil {
		videoPath = preservedVideoPath
	}
	if thumbPath == nil {
		thumbPath = preservedThumbPath
	}

	// The source file is durable now. Publish playback here; preview/seek/waveform
	// run on the asset worker pool so this ingest job can return.
	if videoPath != nil && strings.TrimSpace(*videoPath) != "" {
		if err := publishIngestMedia(ctx, q, video.ID, *videoPath, thumbPath, fileHash); err != nil {
			return fmt.Errorf("publish stored media: %w", err)
		}
		if finishDVR && !video.IngestOpen && *videoPath != preview && fileHash != nil {
			// Only remove this job's derived copy after a durable handoff.
			for _, name := range []string{preview + ".m3u8", preview} {
				if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
					slog.Warn("clean live preview", "path", name, "error", err)
				}
			}
		}
		// Alternate qualities are optional. The manifest is a short probe and
		// the player streams the source file when it is absent.
		setIngestStep(ctx, "streams", 0)
		writeStreamsManifest(ctx, *videoPath)
		setIngestPercent(ctx, 100)
	} else if strings.TrimSpace(job.Kind) != "metadata" {
		return fmt.Errorf("download has no source video in permanent storage")
	}
	if err := linkIngestVideo(ctx, q, job.DownloadJobID, job.IngestJobID, video.ID); err != nil {
		return fmt.Errorf("link download job before publish: %w", err)
	}

	// If we have a video path, finish cheap ingest work and hand derived assets
	// (preview/seek/waveform) to the asset worker pool so this job can return.
	needTranscript := false
	if videoPath != nil && *videoPath != "" {
		videoID := video.ID.String()
		slog.Info("publishing ingest media", "video_id", videoID, "video_path", *videoPath)

		// Library cards need a thumbnail; a single JPEG is not long-tail generation.
		setIngestStep(ctx, "thumbnail", 0)
		if p, genErr := generateVideoThumbnail(ctx, *videoPath, filepath.Dir(*videoPath), videoID, false); genErr != nil {
			slog.Warn("failed to generate thumbnail", "video_id", videoID, "error", genErr)
		} else {
			thumbPath = p
		}

		// Captions already on disk are cheap to ingest. Whisper is an ML job.
		// A sidecar that is only "[no audio]" is not a transcript.
		dir := filepath.Dir(*videoPath)
		stored, missing, capErr := ingestCanonicalCaptions(ctx, q, video.ID, dir, video.ID.String())
		if capErr != nil {
			slog.Warn("failed to ingest transcript", "video_id", video.ID, "error", capErr)
		} else if stored {
			slog.Info("Transcript ingested", "video_id", video.ID)
			if transcriptNeedsWordTimes(ctx, q, video.ID) {
				needTranscript = true
			}
		} else if missing {
			if p, l, restored := materializeStoredTranscript(ctx, q, video.ID, dir, video.ID.String()); restored {
				slog.Info("restored captions from stored transcript", "video_id", video.ID, "lang", l, "path", p)
			} else {
				needTranscript = true
			}
		}

		// Run ffprobe to capture real stream metadata (best-effort).
		var probeInfo *videoinfo.ProbeInfo
		var measuredSeconds float64
		if probeResult, probeErr := ffmpeg.Probe(ctx, *videoPath); probeErr != nil {
			slog.Warn("failed to probe video", "video_id", videoID, "error", probeErr)
		} else {
			measuredSeconds = probeResult.Duration
			if pj, marshalErr := json.Marshal(probeResult.RawJSON); marshalErr == nil {
				probeInfo = videoinfo.NewProbeInfo(pj)
				slog.Info("ffprobe data captured",
					"video_id", videoID,
					"video_streams", probeResult.VideoStreams,
					"audio_streams", probeResult.AudioStreams,
					"codec", probeResult.VideoCodec,
				)
			}
		}

		// Persist permanent paths now that the file is in the archive.
		video, err = q.InsertVideo(ctx, &db.InsertVideoParams{
			ID:                 videoRowID,
			Src:                src,
			ArchivedBy:         videoArchivedBy,
			Title:              title,
			ThumbGradientStart: &gradStart,
			ThumbGradientEnd:   &gradEnd,
			ThumbGradientAngle: &gradAngle,
			Description:        norm.Description,
			Tags:               norm.Tags,
			Uploader:           norm.Uploader,
			UploaderID:         norm.UploaderID,
			ChannelID:          norm.ChannelID,
			UploadDate:         norm.UploadDate,
			DurationSeconds:    norm.DurationSeconds,
			ViewCount:          norm.ViewCount,
			LikeCount:          norm.LikeCount,
			Info:               infoVI,
			Comments:           comments,
			VideoPath:          videoPath,
			ThumbnailPath:      thumbPath,
			FileHash:           fileHash,
			FileSize:           fileSize,
			ProbeData:          probeInfo,
			Media:              ingestMediaKind(job.Kind, videoPath),
			TenantID:           db.OSSTenant(),
		})
		if err != nil {
			return fmt.Errorf("update video with permanent paths: %w", err)
		} else {
			// A full VOD can replace a shorter live prefix. Reconcile the saved
			// playback cursor only for this exact published, probed file.
			if video.PlayableThrough != nil && !video.IngestOpen && fileHash != nil && *fileHash != "" &&
				measuredSeconds > 0 && measuredSeconds < math.MaxInt32 {
				if _, err := q.UpdateRecoveredVideoPlayback(ctx, &db.UpdateRecoveredVideoPlaybackParams{
					ID: video.ID, ExpectedPath: *videoPath, ExpectedHash: *fileHash, MeasuredSeconds: measuredSeconds,
				}); err != nil {
					return fmt.Errorf("update recovered video playback: %w", err)
				}
			}
			attachChannel(ctx, q, video, src, infoVI)
			// New completed media opts into bounded face discovery. A video-level
			// explicit choice wins later; ON CONFLICT DO NOTHING preserves it.
			newlyCompletedMedia := existing == nil || existing.Media != "file" || existing.IngestOpen
			if newlyCompletedMedia {
				if err := vision.AutoSelectCompletedMedia(ctx, q, video, newlyCompletedMedia); err != nil {
					slog.Warn("failed to select newly archived media for face indexing", "video_id", videoID, "error", err)
				}
			}
		}
		if videoPath != nil && strings.TrimSpace(*videoPath) != "" {
			receipt := filepath.Join(filepath.Dir(*videoPath), video.ID.String()+".segment-capture.json")
			if _, statErr := os.Lstat(receipt); statErr == nil {
				marker := segmentCaptureQueuedStatus(time.Now(), *videoPath)
				if err := updateVideoAssetsStatus(ctx, q, video.ID.String(), map[string]any{segmentCaptureStatusKey: marker}); err != nil {
					slog.Warn("failed to queue segment capture compaction", "video_id", video.ID, "error", err)
				}
			} else if !os.IsNotExist(statErr) {
				slog.Warn("failed to inspect segment capture receipt", "video_id", video.ID, "error", statErr)
			}
		}

		assetStatus := verifyAllAssetStatusFor(*videoPath, video.ID.String(), fileHash, storedPrimaryTranscript(ctx, q, video.ID), seekCheckDuration(norm.DurationSeconds))
		if err := updateVideoAssetsStatus(ctx, q, video.ID.String(), assetStatus); err != nil {
			slog.Warn("failed to update assets_status after ingest", "video_id", video.ID, "error", err)
		}
	} else if thumbPath != nil && strings.TrimSpace(*thumbPath) != "" {
		if err := q.UpdateVideoThumbnailPath(ctx, &db.UpdateVideoThumbnailPathParams{ID: video.ID, ThumbnailPath: thumbPath}); err != nil {
			slog.Warn("failed to update thumbnail path", "video_id", video.ID, "error", err)
		}
	}

	// Store a revision diff when refreshing an existing video.
	if existing != nil && job.Refresh {
		oldTitle := strings.TrimSpace(existing.Title)
		newTitle := strings.TrimSpace(video.Title)
		oldDesc := extractJSONString(existing.Info.RawJSON(), "description")
		newDesc := extractJSONString(b, "description")

		diff := map[string]any{}
		if oldTitle != newTitle {
			diff["title"] = map[string]string{"old": oldTitle, "new": newTitle}
		}
		if oldDesc != newDesc {
			diff["description"] = map[string]string{"old": oldDesc, "new": newDesc}
		}

		if len(diff) > 0 {
			diffJSON, _ := json.Marshal(diff)
			kind := "refresh"
			_ = q.InsertVideoRevision(ctx, &db.InsertVideoRevisionParams{
				VideoID:        video.ID,
				Kind:           kind,
				Diff:           diffJSON,
				OldTitle:       &oldTitle,
				NewTitle:       &newTitle,
				OldDescription: &oldDesc,
				NewDescription: &newDesc,
				OldInfo:        existing.Info.RawJSON(),
				NewInfo:        b,
			})
		}
	}

	if err := linkIngestVideo(ctx, q, job.DownloadJobID, job.IngestJobID, video.ID); err != nil {
		return fmt.Errorf("link download job video: %w", err)
	}

	if strings.TrimSpace(job.Kind) != "metadata" && videoPath != nil && strings.TrimSpace(*videoPath) != "" {
		mediaPath := strings.TrimSpace(*videoPath)
		if !needTranscript && !video.IngestOpen {
			if err := transcription.QueueMissingWordTimes(ctx, q, video.ID); err != nil {
				return fmt.Errorf("queue missing word times: %w", err)
			}
		}
		liveCapture := finishDVR || liveTranscribePriority(info.IsLive, info.WasLive, info.LiveStatus) == LiveTranscribePriority
		if !runtimecfg.Bool(ctx, "ml.paused") && needTranscript && liveCapture {
			if err := enqueueTranscribe(ctx, q, video.ID, LiveTranscribePriority, ""); err != nil {
				slog.Warn("enqueue live transcribe", "video_id", video.ID, "error", err)
			} else {
				needTranscript = false
			}
		}
		clipready.OnArchived(ctx, q, video.ID, mediaPath, needTranscript, existing == nil)
		if liveCapture {
			enqueueLiveCaptureFollowOn(ctx, q, video.ID, mediaPath)
		}
		enqueuePostIngestAssets(ctx, q, video.ID, job.DownloadJobID, job.IngestJobID)
	}

	return q.MarkIngestJobSucceeded(ctx, job.IngestJobID)
}

// enqueueLiveCaptureFollowOn queues diarize and clip judgment when OnArchived
// did not. Priority stays in the fresh band, behind live transcribe.
// Context waits until speakers and sound events are stored.
func enqueueLiveCaptureFollowOn(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) {
	if q == nil || !videoID.Valid || runtimecfg.Bool(ctx, "ml.paused") {
		return
	}
	have := map[string]bool{}
	if rows, err := q.ListMLJobsForVideo(ctx, videoID); err != nil {
		slog.Warn("list live follow-on jobs", "video_id", videoID, "error", err)
	} else {
		for _, row := range rows {
			if row != nil {
				have[row.Kind] = true
			}
		}
	}
	if !have[plugin.KindDiarize] {
		if err := diarize.EnqueueIfMissing(ctx, q, videoID, mediaPath); err != nil {
			slog.Warn("enqueue live diarize", "video_id", videoID, "error", err)
		}
	}
	if !have[plugin.KindClipJudgment] {
		if err := plugin.Enqueue(ctx, plugin.Job{
			VideoID:       videoID.String(),
			Kind:          plugin.KindClipJudgment,
			Priority:      plugin.PriorityFresh,
			PromptVersion: clipjudge.RubricVersion,
		}); err != nil {
			slog.Warn("enqueue live clip judgment", "video_id", videoID, "error", err)
		}
	}
	if err := q.PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{
		VideoID:  videoID,
		Priority: plugin.PriorityFresh,
	}); err != nil {
		slog.Warn("promote live follow-on", "video_id", videoID, "error", err)
	}
}

func shouldEnqueuePostIngestAssets(active []*db.GetActiveAssetJobsForVideoRow, current pgtype.UUID) bool {
	for _, job := range active {
		if job == nil {
			continue
		}
		if job.IngestJobID != current {
			return false
		}
	}
	return true
}

func enqueuePostIngestAssets(ctx context.Context, q *db.Queries, videoID, downloadJobID, ingestJobID pgtype.UUID) {
	active, err := q.GetActiveAssetJobsForVideo(ctx, videoID)
	if err != nil {
		slog.Warn("failed to list active asset jobs", "video_id", videoID, "error", err)
		return
	}
	if !shouldEnqueuePostIngestAssets(active, ingestJobID) {
		slog.Info("post-ingest assets already queued", "video_id", videoID)
		return
	}
	job, err := q.EnqueuePostIngestAssetsJob(ctx, downloadJobID)
	if err != nil {
		slog.Warn("failed to enqueue post-ingest asset generation", "video_id", videoID, "error", err)
		return
	}
	slog.Info("enqueued post-ingest asset generation", "video_id", videoID, "ingest_job_id", job.ID)
}
