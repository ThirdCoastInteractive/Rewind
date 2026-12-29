package encode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/scratch"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/internal/uploadretention"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/crops"
)

const idlePoll = 30 * time.Second

// stitchCancelPoll is how often a running stitch encode looks for a cancelled
// job. The ffmpeg is killed on the next poll, which must stay within 10s.
const stitchCancelPoll = time.Second

// cropIDFromVariant returns the crop id from "crop:<id>", including when a
// scale suffix or censor tag is appended. Other variants return empty.
func cropIDFromVariant(variant string) string {
	id, _, ok := crops.SplitCropVariant(censor.BaseVariant(variant))
	if !ok {
		return ""
	}
	return id
}

var videoExtensions = []string{".webm", ".mp4", ".mkv", ".mov", ".avi"}

// Start runs encoder and stitch workers until ctx is cancelled.
func Start(ctx context.Context, dbc *db.DatabaseConnection, conf *config.Config) error {
	_ = conf

	if _, _, err := ffmpeg.TitleFontPaths(); err != nil {
		return fmt.Errorf("failed to extract title-card fonts: %w", err)
	}
	if err := runtimecfg.Start(ctx, dbc, "encoder"); err != nil {
		return fmt.Errorf("live settings initialization failed: %w", err)
	}

	exportsDir := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
	if exportsDir == "" {
		exportsDir = "/exports"
	}
	if err := os.MkdirAll(filepath.Join(exportsDir, "clips"), 0o755); err != nil {
		return fmt.Errorf("failed to create exports dir %s: %w", exportsDir, err)
	}

	downloadsDir, ok := plugin.LocalRoot()
	if !ok {
		downloadsDir = strings.TrimSpace(os.Getenv("DOWNLOADS_DIR"))
		if downloadsDir == "" {
			downloadsDir = "/downloads"
		}
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = fmt.Sprintf("pid-%d", os.Getpid())
	}
	workerID := fmt.Sprintf("encoder-%s", hostname)

	recoverStartupExports(ctx, dbc.Queries(ctx), strings.EqualFold(strings.TrimSpace(os.Getenv("REWIND_ENCODER_SKIP_STARTUP_RECOVERY")), "true"))
	cleanupMissingExportFiles(ctx, dbc)
	backfillLegacyStitchSettings(ctx, dbc)
	go retrySupersededExportCleanupLoop(ctx, dbc, exportsDir)
	go scratch.RunRenders(ctx, exportsDir)
	go uploadretention.RunDaily(ctx, dbc.Pool, exportsDir)

	wake, wakeClips := workerWakeups(32)
	stitchWake, wakeExports := workerWakeups(32)
	frameWake, wakeFrames := workerWakeups(4)
	go db.RunListenLoop(ctx, dbc, []string{"clip_exports", "stitch_jobs"}, func(n *pgconn.Notification) {
		switch n.Channel {
		case "clip_exports":
			wakeClips()
		case "stitch_jobs":
			wakeExports()
			wakeFrames()
			signalStitchCancelNotifier(n.Payload)
		}
	}, func() {
		wakeClips()
		wakeExports()
		wakeFrames()
	})

	workers := runtimecfg.Int(ctx, "processing.encoder_workers")
	if workers < 1 {
		workers = 1
	}
	slog.Info("Encoder workers started", "workers", workers, "worker_id", workerID)
	var stitchWorkers sync.WaitGroup
	for i := 0; i < 32; i++ {
		go encoderWorker(ctx, dbc, exportsDir, downloadsDir, workerID, wake[i], i)
		stitchWorkers.Go(func() {
			stitchWorker(ctx, dbc, exportsDir, downloadsDir, stitchWorkerID(workerID, i), stitchWake[i], i)
		})
	}
	frames := runtimecfg.Int(ctx, "processing.frame_workers")
	if frames < 1 {
		frames = 1
	}
	slog.Info("Frame workers started", "workers", frames, "worker_id", workerID)
	for i := 0; i < 4; i++ {
		go stitchFrameWorker(ctx, dbc, exportsDir, downloadsDir, stitchFrameWorkerID(workerID, i), frameWake[i], i)
	}
	go func() {
		t := time.NewTicker(2 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				// Stale processing rows only. A cancelled job is not revived.
				if err := dbc.Queries(ctx).ResetStuckStitchJobs(ctx); err != nil {
					slog.Error("reset stuck stitch jobs", "error", err)
				}
				if err := dbc.Queries(ctx).ResetStuckExports(ctx); err != nil {
					slog.Error("reset stuck clip exports", "error", err)
				}
			}
		}
	}()

	<-ctx.Done()
	slog.Info("Encoder service stopping")
	// Allow an interrupted preflight to return its own claim before the DB
	// pool closes. A wedged subprocess still falls back to heartbeat recovery.
	stopped := make(chan struct{})
	go func() { stitchWorkers.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(4 * time.Second):
		slog.Warn("stitch workers still exiting at shutdown")
	}
	return nil
}

func encoderWorker(ctx context.Context, dbc *db.DatabaseConnection, exportsDir, downloadsDir, workerID string, wake <-chan struct{}, index int) {
	q := dbc.Queries(ctx)
	for {
		if ctx.Err() != nil {
			return
		}

		for {
			if !runtimecfg.WaitWorker(ctx, "processing.encoder_workers", index) {
				return
			}
			exportRow, err := q.FindAndLockPendingClipExport(ctx, &workerID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					break
				}
				slog.Error("failed to find/lock pending export", "error", err)
				time.Sleep(2 * time.Second)
				break
			}

			jobCtx, captureErr := runtimecfg.Job(ctx, dbc, "export", exportRow.ID)
			if captureErr != nil {
				message := captureErr.Error()
				_ = q.FinishClipExportError(ctx, &db.FinishClipExportErrorParams{ID: exportRow.ID, LastError: &message})
				noteClipExport(ctx, q, exportRow.ID, false, 0, nil, message)
				continue
			}
			jobCtx, endJob := observability.Start(jobCtx, "job.export",
				attribute.String("job.kind", "export"),
				attribute.String("job.id", exportRow.ID.String()),
			)
			err = processExport(jobCtx, q, exportsDir, downloadsDir, exportRow)
			endJob(err)
			if err != nil {
				exportID := uuidString(exportRow.ID)
				slog.Error("export failed", "export_id", exportID, "error", err)
				errMsg := err.Error()
				if markErr := q.FinishClipExportError(ctx, &db.FinishClipExportErrorParams{
					ID:        exportRow.ID,
					LastError: &errMsg,
				}); markErr != nil {
					slog.Error("export failure was not recorded", "export_id", exportID, "error", markErr)
				}
				noteClipExport(ctx, q, exportRow.ID, false, 0, nil, errMsg)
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

func exportSpecQuality(exportID string, spec []byte) (string, error) {
	if len(spec) == 0 {
		return "", nil
	}
	var specPeek struct {
		Quality string `json:"quality"`
	}
	if err := json.Unmarshal(spec, &specPeek); err != nil {
		return "", fmt.Errorf("export %s spec: %w", exportID, err)
	}
	return specPeek.Quality, nil
}

func processExport(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, exportRow *db.FindAndLockPendingClipExportRow) error {
	return storage.RunMediaWriter(ctx, func(run context.Context) error {
		return encodeClipExport(run, q, exportsDir, downloadsDir, exportRow)
	})
}

func encodeClipExport(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, exportRow *db.FindAndLockPendingClipExportRow) error {
	if err := checkExportWriteVolumes(ctx, exportsDir); err != nil {
		return err
	}
	exportID := uuidString(exportRow.ID)
	clipID := uuidString(exportRow.ClipID)

	slog.Info("processing export", "export_id", exportID, "clip_id", clipID, "variant", exportRow.Variant)

	clipData, err := q.GetClipForExport(ctx, exportRow.ClipID)
	if err != nil {
		return fmt.Errorf("failed to get clip data: %w", err)
	}

	videoID := uuidString(clipData.VideoID)
	if clipData.TenantID.Valid && clipData.TenantID.Bytes != [16]byte{} {
		if incoming, scoped := plugin.TenantScope(ctx); scoped && incoming != clipData.TenantID.String() {
			return fmt.Errorf("clip export tenant scope mismatch")
		}
		ctx = plugin.WithTenantScope(ctx, clipData.TenantID.String(), true)
	} else if plugin.LiveIngest() != nil {
		return fmt.Errorf("live clip export requires a workspace tenant")
	}
	var inputPath string
	var cleanup func()
	var srcErr error
	if clipData.VideoPath != nil && strings.TrimSpace(*clipData.VideoPath) != "" {
		inputPath, cleanup, srcErr = recordingSource(ctx, videoID, *clipData.VideoPath)
	}
	if srcErr != nil {
		return fmt.Errorf("resolve recording for %s: %w", videoID, srcErr)
	}
	if inputPath == "" {
		inputPath, cleanup, srcErr = plugin.MasterSource(ctx, videoID)
	}
	if srcErr != nil || inputPath == "" {
		videoDir := filepath.Join(downloadsDir, videoID)
		inputPath = findVideoFile(videoDir, videoID)
		if inputPath == "" {
			if srcErr != nil {
				return fmt.Errorf("video file not found for %s: %w", videoID, srcErr)
			}
			return fmt.Errorf("video file not found for %s", videoID)
		}
		cleanup = func() {}
	}
	defer cleanup()

	clipExportDir := filepath.Join(exportsDir, "clips", clipID)
	if err := os.MkdirAll(clipExportDir, 0o755); err != nil {
		return fmt.Errorf("failed to create export dir: %w", err)
	}

	specQuality, err := exportSpecQuality(exportID, exportRow.Spec)
	if err != nil {
		return err
	}
	videoPreset, audioPreset, ext := ffmpeg.ExportPresetForFormat(exportRow.Format, specQuality)
	outputPath := filepath.Join(clipExportDir, exportID+ext)

	if err := q.UpdateClipExportFilePath(ctx, &db.UpdateClipExportFilePathParams{
		ID:       exportRow.ID,
		FilePath: outputPath,
	}); err != nil {
		return fmt.Errorf("export %s file path: %w", exportID, err)
	}

	start := time.Duration(clipData.StartTs * float64(time.Second))
	end := time.Duration((clipData.StartTs + clipData.Duration) * float64(time.Second))

	opts := ffmpeg.Flatten(videoPreset)
	if audioPreset != nil {
		opts = append(opts, ffmpeg.Flatten(audioPreset)...)
	}
	opts = append(opts, ffmpeg.ExportVideoOptions(exportRow.Format, runtimecfg.String(ctx, "processing.export_encoder"), specQuality)...)
	opts = append(opts,
		ffmpeg.Metadata("encoded_by", "Rewind Video Archive"),
		ffmpeg.Metadata("comment", "Exported with Rewind https://github.com/ThirdCoastInteractive/Rewind"),
	)

	if clipData.ClipTitle != "" {
		opts = append(opts, ffmpeg.Metadata("title", clipData.ClipTitle))
	}

	if cropID := cropIDFromVariant(exportRow.Variant); cropID != "" {
		for _, cr := range clipData.Crops {
			if cr.ID == cropID {
				cropMeta := cr.Name
				if cr.AspectRatio != "" {
					cropMeta += " (" + cr.AspectRatio + ")"
				}
				opts = append(opts, ffmpeg.Metadata("rewind_crop", cropMeta))
				break
			}
		}
	}

	var specApplied bool
	if len(exportRow.Spec) > 0 {
		var spec ffmpeg.ExportSpec
		if err := json.Unmarshal(exportRow.Spec, &spec); err != nil {
			return fmt.Errorf("export spec: %w", err)
		} else if len(spec.Filters) > 0 {
			filterOpts, filterErr := ffmpeg.CompileFilters(spec.Filters, clipData.Crops)
			if filterErr != nil {
				return fmt.Errorf("export filters: %w", filterErr)
			}
			// Describe only what this export applied, even if saved filters were skipped.
			filterJSON, err := json.Marshal(spec.Filters)
			if err != nil {
				return fmt.Errorf("export filter metadata: %w", err)
			}
			opts = append(opts, ffmpeg.Metadata("rewind_filter_stack", string(filterJSON)))
			opts = append(opts, filterOpts...)
			specApplied = true
		}
	}

	if !specApplied {
		if cropID := cropIDFromVariant(exportRow.Variant); cropID != "" {
			if filter := crops.BuildCropFilterByID(clipData.Crops, cropID); filter != "" {
				opts = append(opts, ffmpeg.Filter(filter))
				opts = append(opts, ffmpeg.EvenDimensions())
			}
		}
	}

	allOpts := append([]ffmpeg.Option{ffmpeg.SeekTo(start, end)}, opts...)
	allOpts = append(allOpts, ffmpeg.ExportThreads(exportThreadBudget(ctx)))
	cmd := ffmpeg.NewCommand(inputPath, outputPath, allOpts...)
	censorCleanup, censorErr := applyClipExport(ctx, q, cmd, exportRow.Spec, exportRow.Format, inputPath, videoID, clipData.StartTs, clipData.Duration)
	if censorErr != nil {
		return censorErr
	}
	defer censorCleanup()
	if sourceProbe, probeErr := ffmpeg.Probe(ctx, inputPath); probeErr != nil {
		return fmt.Errorf("export audio probe %s: %w", inputPath, probeErr)
	} else if sourceProbe.AudioStreams > 0 {
		cmd.SetFinalExportAudio()
	}

	lastPct := -1
	lastUpdate := time.Time{}
	runArgs, cpuArgs := ffmpeg.ResolveEncoderArgs(cmd.Build())
	err = ffmpeg.RunWithEncoderRetry(ctx, runArgs, cpuArgs, func(proc *ffmpeg.Process) error {
		pid := int32(proc.PID())
		if err := q.UpdateClipExportPID(ctx, &db.UpdateClipExportPIDParams{ID: exportRow.ID, Pid: &pid}); err != nil {
			return fmt.Errorf("export %s ffmpeg pid: %w", exportID, err)
		}
		return nil
	}, func(progress ffmpeg.Progress) {
		if clipData.Duration <= 0 {
			return
		}
		pct := int((float64(progress.OutTimeMS()) / (clipData.Duration * 1000)) * 100)
		if pct < 0 {
			pct = 0
		}
		if pct > 99 {
			pct = 99
		}
		now := time.Now()
		if pct != lastPct && now.Sub(lastUpdate) > time.Second {
			lastPct = pct
			lastUpdate = now
			_ = q.UpdateClipExportProgress(ctx, &db.UpdateClipExportProgressParams{
				ID:          exportRow.ID,
				ProgressPct: int32(pct),
			})
		}
	})
	if err != nil {
		_ = os.Remove(outputPath)
		return fmt.Errorf("ffmpeg failed: %w", err)
	}

	st, err := os.Stat(outputPath)
	if err != nil {
		return fmt.Errorf("output file missing: %w", err)
	}

	probe, probeErr := ffmpeg.Probe(ctx, outputPath)
	if probeErr != nil {
		_ = os.Remove(outputPath)
		return fmt.Errorf("output validation failed (ffprobe): %w", probeErr)
	}
	if probe.Duration < 0.5 {
		_ = os.Remove(outputPath)
		return fmt.Errorf("output validation failed: duration too short (%.2fs)", probe.Duration)
	}

	if err := q.FinishClipExportReady(ctx, &db.FinishClipExportReadyParams{
		ID:        exportRow.ID,
		FilePath:  outputPath,
		SizeBytes: st.Size(),
	}); err != nil {
		return fmt.Errorf("failed to mark export ready: %w", err)
	}
	noteClipExport(ctx, q, exportRow.ID, true, st.Size(), &probe.Duration, "")

	if b := plugin.Blobs(); b != nil {
		key := plugin.VideoKey(videoID, "exports/"+filepath.Base(outputPath))
		if _, local := b.LocalPath(key); !local {
			if err := uploadExportBlob(ctx, b, key, outputPath); err != nil {
				return fmt.Errorf("export %s blob %s: %w", exportID, key, err)
			}
		}
	}

	slog.Info("export complete", "export_id", exportID, "clip_id", clipID, "size_bytes", st.Size())
	return nil
}

// Cancel just the renderer so the parent can still remove the partial output
// and persist the reason for failure. Admission already checks the same limits.
func watchRenderSpace(ctx context.Context, interval time.Duration, check func() error) (context.Context, func()) {
	run, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-ticker.C:
				if err := check(); errors.Is(err, storage.ErrDiskLow) {
					cancel(err)
					return
				}
			}
		}
	}()
	return run, func() { cancel(nil); <-done }
}

func checkExportWriteVolumes(ctx context.Context, exportsDir string) error {
	minBytes := uint64(max(0, runtimecfg.Int(ctx, "storage.exports_min_free_bytes")))
	minPercent := runtimecfg.Int(ctx, "storage.exports_min_free_percent")
	roots := []string{exportsDir, os.TempDir()}
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		clean := filepath.Clean(root)
		if clean == "." || seen[clean] {
			continue
		}
		seen[clean] = true
		if _, err := storage.CheckMinimumFree(root, minBytes, minPercent); err != nil {
			return err
		}
	}
	return nil
}

func uploadExportBlob(ctx context.Context, b plugin.Blob, key, path string) error {
	w, err := b.Create(ctx, key)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		_ = w.Close()
		return err
	}
	_, copyErr := io.Copy(w, f)
	closeFileErr := f.Close()
	closeBlobErr := w.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeFileErr != nil {
		return closeFileErr
	}
	return closeBlobErr
}

func findVideoFile(dir, videoID string) string {
	for _, ext := range videoExtensions {
		p := filepath.Join(dir, videoID+".video"+ext)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	b := u.Bytes
	return fmt.Sprintf(
		"%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		b[0], b[1], b[2], b[3],
		b[4], b[5],
		b[6], b[7],
		b[8], b[9],
		b[10], b[11], b[12], b[13], b[14], b[15],
	)
}

func cleanupMissingExportFiles(ctx context.Context, dbc *db.DatabaseConnection) {
	q := dbc.Queries(ctx)

	exports, err := q.FindReadyExportsWithMissingFiles(ctx)
	if err != nil {
		slog.Error("failed to find ready exports for cleanup", "error", err)
		return
	}

	requeuedCount := 0
	for _, exp := range exports {
		if _, err := os.Stat(exp.FilePath); err != nil {
			if reqErr := q.RequeueClipExport(ctx, exp.ID); reqErr != nil {
				slog.Error("failed to requeue missing export", "export_id", uuidString(exp.ID), "error", reqErr)
				continue
			}
			requeuedCount++
			slog.Info("requeued export with missing file", "export_id", uuidString(exp.ID), "clip_id", uuidString(exp.ClipID), "file_path", exp.FilePath)
		}
	}

	if requeuedCount > 0 {
		slog.Info("startup cleanup complete", "requeued_exports", requeuedCount)
	}
}
