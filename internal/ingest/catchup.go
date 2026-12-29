package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/masterguard"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// runProbeBackfill fills in probe_data for videos that don't have it yet.
func runProbeBackfill(ctx context.Context, dbc *db.DatabaseConnection) {
	q := dbc.Queries(ctx)
	rows, err := q.ListVideosNeedingProbe(ctx, 50)
	if err != nil {
		slog.Warn("probe backfill query failed", "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	slog.Info("probe backfill start", "videos_needing_probe", len(rows))
	for _, row := range rows {
		if row.VideoPath == nil {
			continue
		}
		videoPath := strings.TrimSpace(*row.VideoPath)
		if videoPath == "" {
			continue
		}
		probeResult, probeErr := ffmpeg.Probe(ctx, videoPath)
		if probeErr != nil {
			slog.Warn("probe backfill failed", "video_id", row.ID, "error", probeErr)
			continue
		}
		pj, marshalErr := json.Marshal(probeResult.RawJSON)
		if marshalErr != nil {
			continue
		}
		if err := q.UpdateVideoProbeData(ctx, &db.UpdateVideoProbeDataParams{ID: row.ID, ProbeData: videoinfo.NewProbeInfo(pj)}); err != nil {
			slog.Warn("probe backfill update failed", "video_id", row.ID, "error", err)
		} else {
			slog.Info("probe backfill stored", "video_id", row.ID,
				"video_streams", probeResult.VideoStreams,
				"audio_streams", probeResult.AudioStreams)
		}
	}
}

// recoverOrphanedVideoPaths resolves videos whose video_path is unset — ingests
// that never completed, leaving a file on disk but no DB path (so the catchup
// loop, which requires a non-null path, skips them forever).
//
// For each, it scans the canonical /downloads/<id>/ directory:
//   - If a readable (ffprobe-validated) video file is found, its path is persisted
//     so the asset-catchup loop will canonicalize and normalize it.
//   - Unprobeable files are retained for later recovery; a probe failure must
//     never destroy archive content.
func recoverOrphanedVideoPaths(ctx context.Context, dbc *db.DatabaseConnection) {
	q := dbc.Queries(ctx)
	ids, err := q.ListVideosMissingVideoPath(ctx, 500)
	if err != nil {
		slog.Warn("orphan path recovery query failed", "error", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	slog.Info("orphan video path recovery start", "candidates", len(ids))

	recovered, unreadable, skipped := 0, 0, 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		dir := filepath.Join(downloadsDir(), id)
		files, _ := filepath.Glob(filepath.Join(dir, "*"))

		// Collect candidate source video files (exclude derived hover previews).
		var videoFiles []string
		for _, f := range files {
			if !isVideoExt(strings.ToLower(filepath.Ext(f))) {
				continue
			}
			base := strings.ToLower(filepath.Base(f))
			if base == "preview.mp4" || strings.Contains(base, ".preview.") {
				continue
			}
			videoFiles = append(videoFiles, f)
		}
		if len(videoFiles) == 0 {
			skipped++
			continue // nothing on disk to recover
		}

		// Partition into readable vs broken via ffprobe.
		var readable, broken []string
		for _, vf := range videoFiles {
			if isReadableVideoFile(ctx, vf) {
				readable = append(readable, vf)
			} else {
				broken = append(broken, vf)
			}
		}

		if len(readable) > 0 {
			candidate := pickPreferredVideoPath(ctx, readable)
			if candidate == "" {
				candidate = readable[0]
			}
			var idUUID pgtype.UUID
			if err := idUUID.Scan(id); err != nil {
				continue
			}
			if err := q.UpdateVideoPath(ctx, &db.UpdateVideoPathParams{ID: idUUID, VideoPath: &candidate}); err != nil {
				slog.Warn("orphan path recovery: failed to set video_path", "video_id", id, "error", err)
				continue
			}
			slog.Info("orphan path recovery: resolved video_path from disk", "video_id", id, "path", candidate)
			recovered++
			continue
		}

		for _, path := range broken {
			slog.Warn("orphan path recovery: retaining unprobeable video", "video_id", id, "path", path)
			unreadable++
		}
	}
	slog.Info("orphan video path recovery complete",
		"recovered", recovered, "unprobeable_retained", unreadable, "skipped_no_file", skipped)
}

// runAssetCatchupUnit performs a small amount of asset backfill work (best-effort).
// It queries for videos that are actually missing assets (incomplete assets_status)
// and processes a small batch. Successfully processed videos update their assets_status
// and drop out of future queries. Errors are collected per-asset and stored in
// assets_status so they can be surfaced to admins.
func runAssetCatchupUnit(ctx context.Context, dbc *db.DatabaseConnection) int {
	const maxVideos = 8
	processed := 0
	q := dbc.Queries(ctx)

	rows, err := q.ListVideosForAssetCatchup(ctx, &db.ListVideosForAssetCatchupParams{
		PriorityCreatorIds: runtimecfg.PriorityCreatorIDs(ctx),
		RowLimit:           int32(maxVideos),
	})
	if err != nil {
		slog.Warn("asset catchup unit query failed", "error", err)
		return 0
	}
	if len(rows) == 0 {
		return 0
	}
	slog.Info("asset catchup unit start", "videos_needing_assets", len(rows))

	for _, row := range rows {
		processed++

		videoID := row.ID
		if row.VideoPath == nil {
			continue
		}
		videoPath := strings.TrimSpace(*row.VideoPath)
		thumbPath := row.ThumbnailPath
		fileHash := row.FileHash

		if videoPath == "" {
			continue
		}
		// Imported Live masters are durable R2 keys. Filesystem catchup cannot
		// canonicalize them and must never replace the authoritative key with a
		// transient spool path.
		if isPrivateMasterKey(videoPath) {
			var idUUID pgtype.UUID
			if err := idUUID.Scan(videoID); err != nil {
				continue
			}
			hold := readAutomationHold(ctx, dbc, idUUID)
			slog.Info("asset catchup scheduling remote master", "video_id", videoID)
			enqueueCatchupAssetsGuarded(ctx, q, idUUID, row.AssetsStatus, fileHashString(fileHash), hold)
			continue
		}

		slog.Info("asset catchup scan", "video_id", videoID, "video_path", videoPath, "thumb_path", derefString(thumbPath), "has_hash", fileHash != nil && strings.TrimSpace(*fileHash) != "", "duration_seconds", loggedInt32(row.DurationSeconds))

		lockID := advisoryLockID("asset-catchup", videoID)
		conn, err := dbc.Acquire(ctx)
		if err != nil {
			slog.Warn("asset catchup lock acquire failed", "video_id", videoID, "error", err)
			continue
		}
		q := db.New(conn)
		acquired, err := q.TryAdvisoryLock(ctx, lockID)
		if err != nil || !acquired {
			if err != nil {
				slog.Warn("asset catchup lock error", "video_id", videoID, "error", err)
			} else {
				slog.Info("asset catchup lock busy", "video_id", videoID)
			}
			conn.Release()
			continue
		}

		// Migration: move from old DB paths into canonical /downloads/<uuid>/ and rename into uuid.<kind>.*.
		migratedVideoPath, migratedThumbPath, _ := migrateVideoAssetsToCanonicalDir(ctx, videoID, videoPath, thumbPath)
		if strings.TrimSpace(migratedVideoPath) != "" && strings.TrimSpace(migratedVideoPath) != videoPath {
			videoPath = strings.TrimSpace(migratedVideoPath)
			slog.Info("asset catchup migrated video path", "video_id", videoID, "new_path", videoPath)
			var idUUID pgtype.UUID
			if err := idUUID.Scan(videoID); err == nil {
				_ = q.UpdateVideoPath(ctx, &db.UpdateVideoPathParams{ID: idUUID, VideoPath: &videoPath})
			}
		}
		if migratedThumbPath != nil && strings.TrimSpace(*migratedThumbPath) != "" {
			slog.Info("asset catchup migrated thumb path", "video_id", videoID, "new_path", strings.TrimSpace(*migratedThumbPath))
			var idUUID pgtype.UUID
			if err := idUUID.Scan(videoID); err == nil {
				_ = q.UpdateVideoThumbnailPath(ctx, &db.UpdateVideoThumbnailPathParams{ID: idUUID, ThumbnailPath: migratedThumbPath})
			}
		}

		if segmentCaptureRetryDue(row.AssetsStatus, time.Now()) || segmentCaptureNeedsRebase(row.AssetsStatus, videoPath, fileHash) {
			receipt := filepath.Join(filepath.Dir(videoPath), videoID+".segment-capture.json")
			if _, statErr := os.Lstat(receipt); statErr == nil {
				if tryStartSegmentCompactionWorker(videoID) {
					working := segmentCaptureWorkingStatus(time.Now(), videoPath)
					if err := updateVideoAssetsStatus(ctx, q, videoID, map[string]any{segmentCaptureStatusKey: working}); err != nil {
						slog.Warn("asset catchup could not claim segment compaction", "video_id", videoID, "error", err)
						finishSegmentCompactionWorker(videoID)
					} else {
						go func(videoID, receiptPath, canonicalPath string, conn *pgxpool.Conn, q *db.Queries, lockID int64) {
							defer finishSegmentCompactionWorker(videoID)
							proofCtx, cancel := context.WithTimeout(ctx, 45*time.Minute)
							var result segmentCompactionResult
							var found bool
							var compactErr error
							func() {
								unlockMaster := masterguard.Lock(canonicalPath)
								defer unlockMaster()
								result, found, compactErr = compactPublishedSegmentCache(proofCtx, receiptPath, canonicalPath)
							}()
							cancel()
							marker := segmentCaptureStatus(result, compactErr, time.Now(), canonicalPath)
							if !found {
								marker = map[string]any{"state": "error", "reason": "receipt_missing", "error": "segment capture: pending receipt is missing from canonical video directory", "updated_at": time.Now().UTC().Format(time.RFC3339Nano)}
							}
							if compactErr != nil {
								if isTerminalSegmentCompaction(compactErr) {
									slog.Warn("segment capture compaction stopped", "video_id", videoID, "error", compactErr)
								} else {
									slog.Warn("segment capture background compaction deferred", "video_id", videoID, "error", compactErr)
								}
							}
							cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
							if err := updateVideoAssetsStatus(cleanupCtx, q, videoID, map[string]any{segmentCaptureStatusKey: marker}); err != nil {
								slog.Warn("segment capture result status update failed", "video_id", videoID, "error", err)
							}
							if _, err := q.AdvisoryUnlock(cleanupCtx, lockID); err != nil {
								slog.Warn("segment capture advisory unlock failed", "video_id", videoID, "error", err)
								if closeErr := conn.Hijack().Close(cleanupCtx); closeErr != nil {
									slog.Warn("segment capture locked connection close failed", "video_id", videoID, "error", closeErr)
								}
							} else {
								conn.Release()
							}
							cleanupCancel()
						}(videoID, receipt, videoPath, conn, q, lockID)
						continue
					}
				} else {
					busy := segmentCaptureWorkerBusyStatus(time.Now(), videoPath)
					if err := updateVideoAssetsStatus(ctx, q, videoID, map[string]any{segmentCaptureStatusKey: busy}); err != nil {
						slog.Warn("asset catchup could not defer segment compaction", "video_id", videoID, "error", err)
					}
				}
			} else if os.IsNotExist(statErr) {
				missing := map[string]any{"state": "error", "reason": "receipt_missing", "error": "segment capture: pending receipt is missing from canonical video directory", "updated_at": time.Now().UTC().Format(time.RFC3339Nano)}
				if err := updateVideoAssetsStatus(ctx, q, videoID, map[string]any{segmentCaptureStatusKey: missing}); err != nil {
					slog.Warn("asset catchup missing receipt status update failed", "video_id", videoID, "error", err)
				}
			} else {
				slog.Warn("asset catchup receipt inspection failed", "video_id", videoID, "error", statErr)
			}
		}

		logDirContents("asset catchup dir", filepath.Dir(videoPath))

		var idUUID pgtype.UUID
		_ = idUUID.Scan(videoID)
		hold := readAutomationHold(ctx, dbc, idUUID)

		// Collect errors from each asset generation step.
		assetErrors := map[string]string{}
		attemptFailures := map[string]string{}

		// Probe video file first - if ffprobe can't read it, all asset generation will fail.
		// Also store probe data if not already present.
		probeResult, probeErr := ffmpeg.Probe(ctx, videoPath)
		if probeErr != nil {
			slog.Warn("asset catchup video unreadable", "video_id", videoID, "error", probeErr)
			assetErrors["video_file"] = probeErr.Error()
		} else {
			// Backfill probe_data if missing
			if pj, marshalErr := json.Marshal(probeResult.RawJSON); marshalErr == nil {
				_ = q.UpdateVideoProbeData(ctx, &db.UpdateVideoProbeDataParams{ID: idUUID, ProbeData: videoinfo.NewProbeInfo(pj)})
			}
		}

		// File hash: compute if missing
		if fileHash == nil || strings.TrimSpace(*fileHash) == "" {
			if h, s, err := computeFileHashAndSize(videoPath); err == nil {
				slog.Info("asset catchup computed file hash", "video_id", videoID, "file_hash", h, "file_size", s)
				_ = q.UpdateVideoFileHashAndSize(ctx, &db.UpdateVideoFileHashAndSizeParams{ID: idUUID, FileHash: &h, FileSize: &s})
				fileHash = &h
			} else {
				slog.Warn("asset catchup hash failed", "video_id", videoID, "error", err)
				assetErrors["file_hash"] = err.Error()
			}
		}
		assetHash := fileHashString(fileHash)
		pendingTiming, _ := row.AssetsStatus["_word_timing_pending"].(bool)
		wasPending := pendingTiming

		primary, primaryErr := q.GetVideoTranscript(ctx, idUUID)
		lookupFailed := primaryErr != nil && !errors.Is(primaryErr, pgx.ErrNoRows)
		if primaryErr != nil {
			primary = nil
		}

		// Only attempt asset generation if the video file is readable
		if _, hasProbeErr := assetErrors["video_file"]; !hasProbeErr {
			// Faststart: repair MP4 moov atom position for instant browser seeking.
			// Stream-copy only — no re-encoding, no quality loss.
			if strings.ToLower(filepath.Ext(videoPath)) == ".mp4" && !mp4HasFaststart(videoPath) {
				slog.Info("asset catchup: applying faststart to existing MP4", "video_id", videoID)
				if err := ffmpeg.ApplyFaststart(ctx, videoPath); err != nil {
					slog.Warn("asset catchup: faststart failed", "video_id", videoID, "error", err)
					assetErrors["faststart"] = err.Error()
				}
			}

			// Thumbnail: find existing or generate. A hold or retry cap skips it.
			if !catchupSkipsAsset(hold, "thumbnail", row.AssetsStatus, assetHash) {
				if p, err := generateVideoThumbnail(ctx, videoPath, filepath.Dir(videoPath), videoID, false); err == nil {
					_ = q.UpdateVideoThumbnailPath(ctx, &db.UpdateVideoThumbnailPathParams{ID: idUUID, ThumbnailPath: p})
				} else {
					slog.Warn("asset catchup thumbnail failed", "video_id", videoID, "error", err)
					assetErrors["thumbnail"] = err.Error()
					attemptFailures["thumbnail"] = err.Error()
				}
			}

			early := verifyAllAssetStatusFor(videoPath, videoID, fileHash, nil, seekCheckDuration(row.DurationSeconds))
			copyAttemptKeys(early, row.AssetsStatus)
			enqueueCatchupAssetsGuarded(ctx, q, idUUID, early, assetHash, hold)

			// Ensure the canonical video is a browser-playable, faststart MP4.
			// (Replaces the old HLS demux/transcode pipeline — playback is now a
			// direct stream of a normalized MP4.)
			if normalized, nErr := ensureStreamableMP4(ctx, videoPath); nErr != nil {
				slog.Warn("asset catchup normalize failed", "video_id", videoID, "error", nErr)
				assetErrors["video_normalize"] = nErr.Error()
			} else if normalized != videoPath {
				videoPath = normalized
				_ = q.UpdateVideoPath(ctx, &db.UpdateVideoPathParams{ID: idUUID, VideoPath: &videoPath})
			}

			// Captions: a primary row is rewritten from the database. Disk import runs
			// only when the switch is on and no primary row exists.
			if lookupFailed {
				slog.Warn("asset catchup transcript lookup failed", "video_id", videoID, "error", primaryErr)
				assetErrors["captions"] = primaryErr.Error()
			}
			importEnabled := captionImportEnabled(ctx)
			if !importEnabled {
				logCatchupCaptionImportDisabled(videoID)
			}
			if !lookupFailed && !catchupImportsCaptionSidecar(importEnabled, primary != nil) {
				if p, l, restored := materializeStoredTranscript(ctx, q, idUUID, filepath.Dir(videoPath), videoID); restored {
					slog.Info("asset catchup restored captions from stored transcript", "video_id", videoID, "lang", l, "path", p)
				} else if !runtimecfg.Bool(ctx, "ml.paused") {
					enqueued, err := enqueueCatchupTranscribe(ctx, q, idUUID, row.AssetsStatus, assetHash, hold)
					if err != nil {
						slog.Warn("asset catchup enqueue transcribe failed", "video_id", videoID, "error", err)
						assetErrors["captions"] = err.Error()
						attemptFailures["transcribe"] = err.Error()
					} else if enqueued {
						slog.Info("asset catchup enqueued transcribe ml job", "video_id", videoID)
					}
				}
			} else if !lookupFailed {
				stored, missing, capErr := ingestCanonicalCaptions(ctx, q, idUUID, filepath.Dir(videoPath), videoID)
				if capErr != nil {
					slog.Warn("asset catchup transcript ingest failed", "video_id", videoID, "error", capErr)
					assetErrors["captions"] = capErr.Error()
				} else if stored {
					pendingTiming = true
				} else if missing && !stored {
					if p, l, restored := materializeStoredTranscript(ctx, q, idUUID, filepath.Dir(videoPath), videoID); restored {
						slog.Info("asset catchup restored captions from stored transcript", "video_id", videoID, "lang", l, "path", p)
					} else if !runtimecfg.Bool(ctx, "ml.paused") {
						enqueued, err := enqueueCatchupTranscribe(ctx, q, idUUID, row.AssetsStatus, assetHash, hold)
						if err != nil {
							slog.Warn("asset catchup enqueue transcribe failed", "video_id", videoID, "error", err)
							assetErrors["captions"] = err.Error()
							attemptFailures["transcribe"] = err.Error()
						} else if enqueued {
							slog.Info("asset catchup enqueued transcribe ml job", "video_id", videoID)
						}
					}
				}
			}
			// Queue only newly imported primaries and failed/deferred checks.
			// A global ML pause stops claims, so queued work can wait for resume.
			if pendingTiming && !lookupFailed && !Held(hold, HoldTranscribe) {
				if err := transcription.QueueMissingWordTimes(ctx, q, idUUID); err != nil {
					slog.Warn("asset catchup queue word timing", "video_id", videoID, "error", err)
					assetErrors["captions"] = err.Error()
				} else {
					pendingTiming = false
				}
			}
			if !catchupSkipsAnalysis(hold) {
				enqueueArchivedAnalysis(ctx, q, idUUID, videoPath)
			}
		}

		// Build final status: disk verification + error tracking.
		// The seek check uses the same known duration the generator writes.
		status := verifyAllAssetStatusFor(videoPath, videoID, fileHash, primary, seekCheckDuration(row.DurationSeconds))
		if pendingTiming != wasPending {
			status["_word_timing_pending"] = pendingTiming
		}
		applyCatchupAttempts(status, row.AssetsStatus, assetHash, attemptFailures)

		if len(assetErrors) > 0 {
			// Increment error count, store errors and timestamp
			prevCount := 0
			if row.AssetsStatus != nil {
				if v, ok := row.AssetsStatus["_error_count"]; ok {
					if f, ok := v.(float64); ok {
						prevCount = int(f)
					}
				}
			}
			status["_error_count"] = prevCount + 1
			status["_last_error_at"] = time.Now().UTC().Format(time.RFC3339)
			status["_errors"] = assetErrors
			slog.Warn("asset catchup completed with errors",
				"video_id", videoID, "error_count", prevCount+1, "errors", assetErrors)
		} else {
			// All assets OK - clear any previous error tracking
			status["_error_count"] = 0
			status["_errors"] = map[string]string{}
		}

		if err := updateVideoAssetsStatus(ctx, q, videoID, status); err != nil {
			slog.Warn("asset catchup assets_status update failed", "video_id", videoID, "error", err)
		}

		_, _ = q.AdvisoryUnlock(ctx, lockID)
		conn.Release()

		// Small throttle to keep CPU/disk sane.
		select {
		case <-ctx.Done():
			return processed
		case <-time.After(10 * time.Millisecond):
		}
	}

	if processed > 0 {
		slog.Info("asset catchup unit complete", "videos_scanned", processed)
	}
	return processed
}

// verifyWaveformAssets checks if waveform assets exist and are valid.
func verifyWaveformAssets(videoPath string) bool {
	wfDir := filepath.Join(filepath.Dir(videoPath), "waveform")

	// Check for no-audio marker (videos without audio are valid)
	if _, err := os.Stat(filepath.Join(wfDir, ".no-audio")); err == nil {
		return true
	}

	// Check for manifest and peaks
	manifestPath := filepath.Join(wfDir, "waveform.json")
	peaksPath := filepath.Join(wfDir, "peaks.i16")

	if _, err := os.Stat(manifestPath); err != nil {
		return false
	}
	if _, err := os.Stat(peaksPath); err != nil {
		return false
	}

	// Validate manifest content
	b, err := os.ReadFile(manifestPath)
	if err != nil {
		return false
	}

	var m waveformManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return false
	}

	if m.Format != waveformFormatV1 || m.BucketMS != 100 || m.SampleRateHz != 8000 {
		return false
	}

	return true
}

// generateVideoThumbnail generates a thumbnail, staging forced regeneration before publication.
func generateVideoThumbnail(ctx context.Context, ffmpegSrc, outDir, videoID string, forceRegenerate bool) (*string, error) {
	thumbPath := filepath.Join(outDir, videoID+".thumbnail.jpg")
	if !forceRegenerate {
		p, err := generateThumbnail(ctx, ffmpegSrc, outDir, videoID)
		if err != nil {
			return nil, err
		}
		return &p, nil
	}

	stageDir, cleanup, err := newDerivedAssetStage()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if _, err = generateThumbnail(ctx, ffmpegSrc, stageDir, videoID); err != nil {
		return nil, err
	}
	stagedPaths := make([]string, 0, len(thumbnailVariants)+1)
	targetPaths := make([]string, 0, len(thumbnailVariants)+1)
	stagedLegacy := filepath.Join(stageDir, videoID+".thumbnail.jpg")
	if _, err = os.Stat(stagedLegacy); err != nil {
		return nil, fmt.Errorf("generated legacy thumbnail missing: %w", err)
	}
	stagedPaths = append(stagedPaths, stagedLegacy)
	targetPaths = append(targetPaths, thumbPath)
	for _, variant := range thumbnailVariants {
		staged := thumbnailVariantPath(stageDir, videoID, variant.Label)
		if !thumbnailIsAcceptable(staged, variant.MaxWidth) {
			return nil, fmt.Errorf("generated thumbnail variant %s is missing or invalid", variant.Label)
		}
		stagedPaths = append(stagedPaths, staged)
		targetPaths = append(targetPaths, thumbnailVariantPath(outDir, videoID, variant.Label))
	}
	if err := publishStagedAssets(ctx, stagedPaths, targetPaths); err != nil {
		return nil, err
	}
	return &thumbPath, nil
}

// generateVideoPreview stages forced regeneration outside the archive before replacing the current preview.
func generateVideoPreview(ctx context.Context, ffmpegSrc, outDir, videoID string, forceRegenerate bool) error {
	if !forceRegenerate {
		return generatePreviewMP4(ctx, ffmpegSrc, outDir, videoID)
	}
	stageDir, cleanup, err := newDerivedAssetStage()
	if err != nil {
		return err
	}
	defer cleanup()
	if err := generatePreviewMP4(ctx, ffmpegSrc, stageDir, videoID); err != nil {
		return err
	}
	staged := filepath.Join(stageDir, videoID+".preview.mp4")
	target := filepath.Join(outDir, videoID+".preview.mp4")
	return publishStagedAssets(ctx, []string{staged}, []string{target})
}

// generateVideoSeekAssets writes seek sheets for one video.
// Finished levels publish into outDir as they complete. Closed sheets stay in
// outDir/.seek-work across a restart. A failed level leaves published files
// alone. forceRegenerate no longer rebuilds the tree in a temp dir first;
// levels that already verify are kept.
func generateVideoSeekAssets(ctx context.Context, ffmpegSrc, outDir, videoID string, durationSeconds *int32, forceRegenerate bool) (bool, error) {
	if forceRegenerate {
		return ensureSeekAssets(ctx, ffmpegSrc, outDir, durationSeconds)
	}
	return ensureSeekAssets(ctx, ffmpegSrc, outDir, durationSeconds)
}

// generateVideoWaveform stages forced regeneration before replacing the current waveform tree.
func generateVideoWaveform(ctx context.Context, ffmpegSrc, outDir, videoID string, durationSeconds *int32, forceRegenerate bool) (bool, error) {
	if !forceRegenerate {
		return ensureWaveformAssets(ctx, ffmpegSrc, outDir, durationSeconds)
	}
	stageDir, cleanup, err := newDerivedAssetStage()
	if err != nil {
		return false, err
	}
	defer cleanup()
	generated, err := ensureWaveformAssets(ctx, ffmpegSrc, stageDir, durationSeconds)
	if err != nil {
		return generated, err
	}
	staged := filepath.Join(stageDir, "waveform")
	entries, err := os.ReadDir(staged)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(entries) == 0 {
		return generated, nil
	}
	if err != nil {
		return generated, err
	}
	stagedPaths, targetPaths, err := stagedAssetFiles(staged, filepath.Join(outDir, "waveform"))
	if err != nil {
		return generated, err
	}
	if len(stagedPaths) == 0 {
		return generated, nil
	}
	if err := publishStagedAssets(ctx, stagedPaths, targetPaths); err != nil {
		return generated, err
	}
	return generated, nil
}

func advisoryLockID(scope, id string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(scope))
	_, _ = h.Write([]byte(":"))
	_, _ = h.Write([]byte(id))
	return int64(h.Sum64())
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func loggedInt32(v *int32) any {
	if v == nil {
		return nil
	}
	return *v
}

func logDirContents(label string, dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		slog.Warn(label+" read failed", "dir", dir, "error", err)
		return
	}
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name = name + "/"
		}
		files = append(files, name)
	}
	slog.Info(label+" contents", "dir", dir, "entries", files)
}

// verifyAllAssetStatus checks which generated assets exist on disk for a video.
func verifyAllAssetStatus(videoPath, videoID string, fileHash *string, primary *db.VideoTranscript) map[string]any {
	return verifyAllAssetStatusFor(videoPath, videoID, fileHash, primary, 0)
}

// verifyAllAssetStatusFor is verifyAllAssetStatus with the shared seek duration.
// duration 0 skips the cue-end check. A known duration must match generation.
func verifyAllAssetStatusFor(videoPath, videoID string, fileHash *string, primary *db.VideoTranscript, duration float64) map[string]any {
	status := map[string]any{}
	dir := filepath.Dir(videoPath)

	// Video file
	_, err := os.Stat(videoPath)
	status["video_file"] = err == nil

	// Stream manifests are optional when playback uses the archived master.
	status["streams"] = streamFileState(dir, err == nil)

	// File hash
	status["file_hash"] = fileHash != nil && strings.TrimSpace(*fileHash) != ""

	// Thumbnail
	_, err = os.Stat(filepath.Join(dir, videoID+".thumbnail.jpg"))
	status["thumbnail"] = err == nil

	// Preview
	_, err = os.Stat(filepath.Join(dir, videoID+".preview.mp4"))
	status["preview"] = err == nil

	// Seek sprites
	if levelStatus, sErr := verifySeekAssetsDetailed(videoPath, duration); sErr == nil {
		status["seek"] = levelStatus
	} else {
		status["seek"] = false
	}

	// Waveform
	status["waveform"] = verifyWaveformAssets(videoPath)

	// Captions. captions_clean follows the stored primary, not the sidecar.
	// No primary row is not a dirty sidecar, so catchup does not treat absence as dirty.
	_, _, capOK := findCanonicalCaptionFilePath(dir, videoID)
	status["captions"] = capOK
	if primary == nil {
		status["captions_clean"] = true
	} else {
		status["captions_clean"] = transcription.PrimaryCaptionsClean(primary.Text, primary.Cues)
	}

	// Faststart: MP4 moov atom at front for instant browser seek.
	// Non-MP4 formats (WebM, MKV) don't use this structure, mark as N/A (true).
	if strings.ToLower(filepath.Ext(videoPath)) == ".mp4" {
		status["faststart"] = mp4HasFaststart(videoPath)
	} else {
		status["faststart"] = true
	}

	return status
}

func derivedAssetsIncomplete(status map[string]any) bool {
	for _, scope := range []string{"preview", "waveform", "seek"} {
		if VerifiedAssetState(scope, status[scope]) != "ready" {
			return true
		}
	}
	return false
}

// runRemoteMasterCatchup queues derived assets for R2 masters. The filesystem
// catchup query ignores org/ keys so it cannot rewrite them to a spool path.
func runRemoteMasterCatchup(ctx context.Context, dbc *db.DatabaseConnection) {
	rows, err := sqlcQueries(dbc).CatchupRunRemoteMasterCatchup(ctx)
	if err != nil {
		slog.Warn("remote master catchup query failed", "error", err)
		return
	}
	q := dbc.Queries(ctx)
	n := 0
	for _, sqlcRow := range rows {
		var id string
		if err := sqlcAssign(&id, sqlcRow); err != nil {
			slog.Warn("remote master catchup scan failed", "error", err)
			return
		}
		var idUUID pgtype.UUID
		if err := idUUID.Scan(id); err != nil {
			continue
		}
		hold := readAutomationHold(ctx, dbc, idUUID)
		enqueueCatchupAssetsGuarded(ctx, q, idUUID, nil, "", hold)
		n++
	}
	if err != nil {
		slog.Warn("remote master catchup rows failed", "error", err)
	}
	if n > 0 {
		slog.Info("remote master catchup", "videos", n)
	}
}

const (
	assetAttemptCap     = 3
	assetAttemptsKey    = "_asset_attempts"
	assetLastErrorKey   = "_asset_last_error"
	assetAttemptHashKey = "_asset_attempt_hash"
)

func fileHashString(fileHash *string) string {
	if fileHash == nil {
		return ""
	}
	return strings.TrimSpace(*fileHash)
}

func stringAnyMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(m))
		for key, value := range m {
			out[key] = value
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(m))
		for key, value := range m {
			out[key] = value
		}
		return out
	case db.AssetMap:
		out := make(map[string]any, len(m))
		for key, value := range m {
			out[key] = value
		}
		return out
	default:
		return map[string]any{}
	}
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}

func assetStatusMap(status any) map[string]any {
	switch m := status.(type) {
	case map[string]any:
		return m
	case db.AssetMap:
		if m == nil {
			return nil
		}
		return map[string]any(m)
	default:
		return nil
	}
}

func copyAttemptKeys(dst map[string]any, prev any) {
	src := assetStatusMap(prev)
	if dst == nil || src == nil {
		return
	}
	if v, ok := src[assetAttemptsKey]; ok {
		dst[assetAttemptsKey] = stringAnyMap(v)
	}
	if v, ok := src[assetLastErrorKey]; ok {
		dst[assetLastErrorKey] = stringAnyMap(v)
	}
	if v, ok := src[assetAttemptHashKey]; ok {
		dst[assetAttemptHashKey] = v
	}
}

// assetAttemptsReset is true when the file hash changed since the counters
// were stored. An unknown hash does not clear them.
func assetAttemptsReset(status any, fileHash string) bool {
	src := assetStatusMap(status)
	fileHash = strings.TrimSpace(fileHash)
	if src == nil || fileHash == "" {
		return false
	}
	prev, _ := src[assetAttemptHashKey].(string)
	prev = strings.TrimSpace(prev)
	if prev == "" {
		return false
	}
	return prev != fileHash
}

func noteAssetFailure(status map[string]any, kind, errText, fileHash string) {
	kind = strings.TrimSpace(kind)
	errText = strings.TrimSpace(errText)
	if status == nil || kind == "" || errText == "" {
		return
	}
	if assetAttemptsReset(status, fileHash) {
		status[assetAttemptsKey] = map[string]any{}
		status[assetLastErrorKey] = map[string]any{}
	}
	if strings.TrimSpace(fileHash) != "" {
		status[assetAttemptHashKey] = strings.TrimSpace(fileHash)
	}
	attempts := stringAnyMap(status[assetAttemptsKey])
	last := stringAnyMap(status[assetLastErrorKey])
	prev, _ := last[kind].(string)
	n, _ := intFromAny(attempts[kind])
	if prev == errText {
		n++
	} else {
		n = 1
	}
	attempts[kind] = n
	last[kind] = errText
	status[assetAttemptsKey] = attempts
	status[assetLastErrorKey] = last
}

// forceAssetCap stops enqueue after a success the verifier still rejects.
func forceAssetCap(status map[string]any, kind, errText, fileHash string) {
	noteAssetFailure(status, kind, errText, fileHash)
	if status == nil {
		return
	}
	attempts := stringAnyMap(status[assetAttemptsKey])
	if n, _ := intFromAny(attempts[kind]); n < assetAttemptCap {
		attempts[kind] = assetAttemptCap
	}
	status[assetAttemptsKey] = attempts
}

func assetKindCapped(status any, kind, fileHash string) bool {
	src := assetStatusMap(status)
	if src == nil || assetAttemptsReset(src, fileHash) {
		return false
	}
	attempts := stringAnyMap(src[assetAttemptsKey])
	last := stringAnyMap(src[assetLastErrorKey])
	n, ok := intFromAny(attempts[kind])
	if !ok || n < assetAttemptCap {
		return false
	}
	msg, _ := last[kind].(string)
	return strings.TrimSpace(msg) != ""
}

func clearAssetAttempt(status map[string]any, kind string) {
	if status == nil {
		return
	}
	_, hasAttempts := status[assetAttemptsKey]
	_, hasErrors := status[assetLastErrorKey]
	if !hasAttempts && !hasErrors {
		return
	}
	attempts := stringAnyMap(status[assetAttemptsKey])
	last := stringAnyMap(status[assetLastErrorKey])
	delete(attempts, kind)
	delete(last, kind)
	status[assetAttemptsKey] = attempts
	status[assetLastErrorKey] = last
}

func rememberAssetFailure(state map[string]any, kind, fileHash string, cause error) {
	if cause == nil {
		return
	}
	var rejected *seekVerifyError
	if errors.As(cause, &rejected) {
		forceAssetCap(state, kind, rejected.Error(), fileHash)
		return
	}
	noteAssetFailure(state, kind, cause.Error(), fileHash)
}

func seekStatusOK(v any) bool {
	// A legacy success can continue to suppress automatic regeneration until
	// the next verification. The UI reports it as unverified in the meantime.
	state := VerifiedAssetState("seek", v)
	return state == "ready" || state == "unverified"
}

func applyAttemptState(status, state map[string]any, fileHash string) {
	if status == nil {
		return
	}
	copyAttemptKeys(status, state)
	if seekStatusOK(status["seek"]) {
		clearAssetAttempt(status, "seek")
	}
	if caps, _ := status["captions"].(bool); caps {
		if clean, _ := status["captions_clean"].(bool); clean {
			clearAssetAttempt(status, "transcribe")
		}
	}
	if strings.TrimSpace(fileHash) != "" && (status[assetAttemptsKey] != nil || status[assetLastErrorKey] != nil) {
		if _, ok := status[assetAttemptHashKey]; !ok {
			status[assetAttemptHashKey] = strings.TrimSpace(fileHash)
		}
	}
}

func applyCatchupAttempts(status map[string]any, prev db.AssetMap, fileHash string, failures map[string]string) {
	if status == nil {
		return
	}
	copyAttemptKeys(status, prev)
	if assetAttemptsReset(status, fileHash) {
		status[assetAttemptsKey] = map[string]any{}
		status[assetLastErrorKey] = map[string]any{}
	}
	for kind, msg := range failures {
		noteAssetFailure(status, kind, msg, fileHash)
	}
	if seekStatusOK(status["seek"]) {
		clearAssetAttempt(status, "seek")
	}
	if ok, _ := status["preview"].(bool); ok {
		clearAssetAttempt(status, "preview")
	}
	if ok, _ := status["waveform"].(bool); ok {
		clearAssetAttempt(status, "waveform")
	}
	if ok, _ := status["thumbnail"].(bool); ok {
		clearAssetAttempt(status, "thumbnail")
	}
	if caps, _ := status["captions"].(bool); caps {
		if clean, _ := status["captions_clean"].(bool); clean {
			clearAssetAttempt(status, "transcribe")
		}
	}
	if strings.TrimSpace(fileHash) != "" && (len(failures) > 0 || status[assetAttemptsKey] != nil || status[assetLastErrorKey] != nil || assetAttemptsReset(prev, fileHash)) {
		status[assetAttemptHashKey] = strings.TrimSpace(fileHash)
	}
}

func catchupSkipsAnalysis(hold []byte) bool {
	return Held(hold, HoldDiarize) || Held(hold, "analysis")
}

// catchupHeld is the catchup guard. Held(all) skips assets, transcribe, and analysis.
func catchupHeld(hold []byte, kind string) bool {
	switch strings.TrimSpace(kind) {
	case "analysis":
		return catchupSkipsAnalysis(hold)
	default:
		return Held(hold, kind)
	}
}

func catchupSkipsAsset(hold []byte, kind string, status any, fileHash string) bool {
	if Held(hold, HoldAssets) || Held(hold, kind) {
		return true
	}
	return assetKindCapped(status, kind, fileHash)
}

func incompleteCatchupAssetKinds(status any) []string {
	src := assetStatusMap(status)
	var kinds []string
	if src == nil || !boolValue(src["preview"]) {
		kinds = append(kinds, "preview")
	}
	if src == nil || !boolValue(src["waveform"]) {
		kinds = append(kinds, "waveform")
	}
	seek := any(nil)
	if src != nil {
		seek = src["seek"]
	}
	if !seekStatusOK(seek) {
		kinds = append(kinds, "seek")
	}
	return kinds
}

func boolValue(v any) bool {
	ok, _ := v.(bool)
	return ok
}

func allowedCatchupAssetKinds(status any, fileHash string, hold []byte) []string {
	if Held(hold, HoldAssets) {
		return nil
	}
	var out []string
	for _, kind := range incompleteCatchupAssetKinds(status) {
		if Held(hold, kind) || assetKindCapped(status, kind, fileHash) {
			continue
		}
		out = append(out, kind)
	}
	return out
}

func assetKindQueued(active []*db.GetActiveAssetJobsForVideoRow, kind string) bool {
	for _, job := range active {
		if job == nil {
			continue
		}
		scope := ""
		if job.AssetScope != nil {
			scope = strings.TrimSpace(*job.AssetScope)
		}
		if scope == "" || scope == "all" || scope == kind {
			return true
		}
	}
	return false
}

// enqueueCatchupAssetsGuarded queues derived asset work that is not held or capped.
// A capped kind is left out so it cannot ride along on an all-scope job.
func enqueueCatchupAssetsGuarded(ctx context.Context, q *db.Queries, videoID pgtype.UUID, status any, fileHash string, hold []byte) {
	allowed := allowedCatchupAssetKinds(status, fileHash, hold)
	if len(allowed) == 0 || q == nil || !videoID.Valid {
		return
	}
	incomplete := incompleteCatchupAssetKinds(status)
	if len(allowed) == len(incomplete) {
		enqueueCatchupAssets(ctx, q, videoID)
		return
	}
	active, err := q.GetActiveAssetJobsForVideo(ctx, videoID)
	if err != nil {
		slog.Warn("asset catchup: list active asset jobs failed", "video_id", videoID, "error", err)
		return
	}
	for _, kind := range allowed {
		if assetKindQueued(active, kind) {
			continue
		}
		scope := kind
		if _, err := q.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{
			VideoID:    videoID,
			AssetScope: &scope,
		}); err != nil {
			slog.Warn("asset catchup: enqueue generation failed", "video_id", videoID, "scope", kind, "error", err)
		} else {
			slog.Info("asset catchup enqueued generation", "video_id", videoID, "scope", kind)
		}
	}
}

// enqueueCatchupTranscribe queues background ASR unless the video is held or
// the same transcribe error has already failed three times.
func enqueueCatchupTranscribe(ctx context.Context, q *db.Queries, videoID pgtype.UUID, status any, fileHash string, hold []byte) (bool, error) {
	if Held(hold, HoldTranscribe) || assetKindCapped(status, "transcribe", fileHash) {
		return false, nil
	}
	if q == nil || !videoID.Valid {
		return false, nil
	}
	if err := enqueueTranscribeJob(ctx, q, videoID); err != nil {
		return false, err
	}
	return true, nil
}

type holdQueryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func automationHoldMissingColumn(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42703"
}

// readAutomationHold loads videos.automation_hold. A missing column (42703)
// is not a hold. Any other read error is also not a hold.
func readAutomationHold(ctx context.Context, q holdQueryer, videoID pgtype.UUID) []byte {
	if q == nil || !videoID.Valid {
		return nil
	}
	var raw []byte
	err := func() error {
		v, err := sqlcQueries(q).CatchupReadAutomationHoldArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if err == nil || automationHoldMissingColumn(err) || errors.Is(err, pgx.ErrNoRows) {
		return raw
	}
	slog.Warn("automation hold read failed", "video_id", videoID, "error", err)
	return nil
}

func enqueueCatchupAssets(ctx context.Context, q *db.Queries, videoID pgtype.UUID) {
	active, err := q.GetActiveAssetJobsForVideo(ctx, videoID)
	if err != nil {
		slog.Warn("asset catchup: list active asset jobs failed", "video_id", videoID, "error", err)
		return
	}
	if !shouldEnqueuePostIngestAssets(active, pgtype.UUID{}) {
		slog.Info("asset catchup: generation already queued", "video_id", videoID)
		return
	}
	if _, err := q.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{VideoID: videoID}); err != nil {
		slog.Warn("asset catchup: enqueue generation failed", "video_id", videoID, "error", err)
		return
	}
	slog.Info("asset catchup enqueued generation", "video_id", videoID)
}

// mp4HasFaststart reports whether an MP4 file's moov atom appears before the
// first mdat atom.  When true, browsers can seek without buffering the file.
func mp4HasFaststart(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	buf := make([]byte, 8)
	for {
		if _, err := io.ReadFull(f, buf); err != nil {
			return false
		}
		size := uint64(buf[0])<<24 | uint64(buf[1])<<16 | uint64(buf[2])<<8 | uint64(buf[3])
		atomType := string(buf[4:8])

		if atomType == "moov" {
			return true
		}
		if atomType == "mdat" {
			return false
		}

		// Extended size: size==1 means 8-byte size follows immediately.
		if size == 1 {
			var extBuf [8]byte
			if _, err := io.ReadFull(f, extBuf[:]); err != nil {
				return false
			}
			size = uint64(extBuf[0])<<56 | uint64(extBuf[1])<<48 | uint64(extBuf[2])<<40 | uint64(extBuf[3])<<32 |
				uint64(extBuf[4])<<24 | uint64(extBuf[5])<<16 | uint64(extBuf[6])<<8 | uint64(extBuf[7])
			if size < 16 {
				return false
			}
			if _, err := f.Seek(int64(size-16), io.SeekCurrent); err != nil {
				return false
			}
		} else {
			if size < 8 {
				return false
			}
			if _, err := f.Seek(int64(size-8), io.SeekCurrent); err != nil {
				return false
			}
		}
	}
}

func updateVideoAssetsStatus(ctx context.Context, q db.Querier, videoID string, status map[string]any) error {
	if strings.TrimSpace(videoID) == "" || len(status) == 0 {
		return nil
	}
	var videoUUID pgtype.UUID
	if err := videoUUID.Scan(videoID); err != nil {
		return err
	}
	return q.UpdateVideoAssetsStatus(ctx, &db.UpdateVideoAssetsStatusParams{
		ID:           videoUUID,
		AssetsStatus: db.AssetMap(status),
	})
}
