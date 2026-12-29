package encode

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/crops"
)

// multicamJobJSON is the JSON envelope stored as the single segment for multicam jobs.
type multicamJobJSON struct {
	Type           string          `json:"type"` // always "multicam"
	VideoID        string          `json:"video_id"`
	Shots          crops.ShotList  `json:"shots"`
	Crops          crops.CropArray `json:"crops"`
	ClipStart      float64         `json:"clip_start"`
	TargetLongEdge int             `json:"target_long_edge,omitempty"` // 0 = default 1920
}

func processMulticam(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow, raw json.RawMessage) error {
	jobID := uuidString(jobRow.ID)
	slog.Info("processing multicam job", "job_id", jobID, "title", jobRow.Title)

	var mcJob multicamJobJSON
	if err := json.Unmarshal(raw, &mcJob); err != nil {
		return fmt.Errorf("failed to parse multicam segment: %w", err)
	}
	if mcJob.VideoID == "" {
		return fmt.Errorf("multicam job missing video_id")
	}
	if len(mcJob.Shots) < 2 {
		return fmt.Errorf("multicam job needs at least 2 shots")
	}
	if len(mcJob.Crops) == 0 {
		return fmt.Errorf("multicam job has no crops")
	}

	var videoUUID pgtype.UUID
	if err := videoUUID.Scan(mcJob.VideoID); err != nil {
		return fmt.Errorf("invalid multicam video_id %q: %w", mcJob.VideoID, err)
	}
	videoRow, err := q.GetVideoByID(ctx, videoUUID)
	if err != nil {
		return fmt.Errorf("load multicam video %q: %w", mcJob.VideoID, err)
	}
	if videoRow.TenantID.Valid && videoRow.TenantID.Bytes != [16]byte{} {
		if incoming, scoped := plugin.TenantScope(ctx); scoped && incoming != videoRow.TenantID.String() {
			return fmt.Errorf("multicam video tenant scope mismatch")
		}
		ctx = plugin.WithTenantScope(ctx, videoRow.TenantID.String(), true)
	} else if plugin.LiveIngest() != nil {
		return fmt.Errorf("live multicam video %q has no workspace tenant", mcJob.VideoID)
	}
	var videoPath string
	if videoRow.VideoPath != nil {
		videoPath = *videoRow.VideoPath
	}
	inputPath, inputCleanup, sourceErr := recordingSource(ctx, mcJob.VideoID, videoPath)
	if sourceErr != nil {
		return fmt.Errorf("resolve multicam recording: %w", sourceErr)
	}
	if inputPath == "" {
		inputPath, inputCleanup, _ = plugin.MasterSource(ctx, mcJob.VideoID)
	}
	defer func() {
		if inputCleanup != nil {
			inputCleanup()
		}
	}()
	videoDir := filepath.Join(downloadsDir, mcJob.VideoID)
	if inputPath == "" {
		inputPath = findVideoFile(videoDir, mcJob.VideoID)
	}
	if inputPath == "" {
		return fmt.Errorf("video file not found in %s", videoDir)
	}

	offsetShots := make(crops.ShotList, len(mcJob.Shots))
	for i, shot := range mcJob.Shots {
		offsetShots[i] = crops.Shot{
			CropID:        shot.CropID,
			Start:         mcJob.ClipStart + shot.Start,
			End:           mcJob.ClipStart + shot.End,
			TransitionOut: shot.TransitionOut,
		}
	}

	cropMap := make(map[string]crops.Crop, len(mcJob.Crops))
	for _, cr := range mcJob.Crops {
		cropMap[cr.ID] = cr
	}

	stitchExportDir := filepath.Join(exportsDir, "stitch")
	if err := os.MkdirAll(stitchExportDir, 0o755); err != nil {
		return fmt.Errorf("failed to create export dir: %w", err)
	}

	videoPreset, audioPreset, ext := ffmpeg.ExportPresetForFormat(jobRow.Format, jobRow.Quality)
	outputPath := filepath.Join(stitchExportDir, jobID+ext)
	defer func() {
		if stitchJobCancelled(ctx, q, jobRow.ID) {
			removeCancelledStitchOutput(ctx, q, jobRow.ID, outputPath, downloadsDir)
		}
	}()

	codecOpts := ffmpeg.Flatten(videoPreset)
	if audioPreset != nil {
		codecOpts = append(codecOpts, ffmpeg.Flatten(audioPreset)...)
	}
	codecOpts = append(codecOpts, ffmpeg.ExportVideoOptions(jobRow.Format, runtimecfg.String(ctx, "processing.export_encoder"), jobRow.Quality)...)
	codecOpts = append(codecOpts,
		ffmpeg.Metadata("encoded_by", "Rewind Video Archive"),
		ffmpeg.Metadata("comment", "Multicam export from Rewind"),
	)
	if jobRow.Title != "" {
		codecOpts = append(codecOpts, ffmpeg.Metadata("title", jobRow.Title))
	}
	codecOpts = append(codecOpts, ffmpeg.ExportThreads(exportThreadBudget(ctx)))

	probe, err := ffmpeg.Probe(ctx, inputPath)
	if err != nil {
		return fmt.Errorf("failed to probe source: %w", err)
	}
	sourceAspect := 16.0 / 9.0
	if probe.Width > 0 && probe.Height > 0 {
		sourceAspect = float64(probe.Width) / float64(probe.Height)
	}

	outW, outH := ffmpeg.InferMulticamDimensions(offsetShots, cropMap, sourceAspect, mcJob.TargetLongEdge)
	if ffmpeg.PreviewQuality(jobRow.Quality) {
		outW, outH = ffmpeg.PreviewCanvasSize(outW, outH)
	}
	slog.Info("multicam output dimensions", "job_id", jobID, "width", outW, "height", outH, "source_aspect", sourceAspect)

	censoring := newCensorJob(q, jobRow.RenderOptions)
	defer censoring.cleanup()
	if jobRow.Format != "gif" && probe.AudioStreams > 0 && len(offsetShots) > 0 {
		earliest := offsetShots[0].Start
		latest := offsetShots[len(offsetShots)-1].End
		window := time.Duration((latest - earliest) * float64(time.Second))
		seg := &ffmpeg.Segment{HasAudio: true, Duration: window}
		if err := censoring.apply(ctx, seg, mcJob.VideoID, time.Duration(earliest*float64(time.Second)), window); err != nil {
			return err
		}
		for _, f := range seg.AudioFilters {
			codecOpts = append(codecOpts, ffmpeg.AudioFilter(f))
		}
		if seg.CensorBed != "" {
			codecOpts = append(codecOpts, ffmpeg.WithCensorBed(seg.CensorBed, seg.CensorEnable))
		}
	}

	cmd := ffmpeg.MultiCropCommand(
		inputPath,
		offsetShots,
		cropMap,
		outW, outH,
		outputPath,
		codecOpts...,
	)

	runArgs, cpuArgs := ffmpeg.ResolveEncoderArgs(cmd.Build())
	slog.Info("multicam ffmpeg command", "job_id", jobID, "args", strings.Join(runArgs, " "))

	var totalDur time.Duration
	for _, shot := range mcJob.Shots {
		totalDur += time.Duration((shot.End - shot.Start) * float64(time.Second))
	}

	progressChan := make(chan ffmpeg.Progress, 100)
	progressDone := make(chan struct{})
	go func() {
		persistStitchProgress(ctx, q, jobRow.ID, totalDur, progressChan)
		close(progressDone)
	}()
	encodeErr := ffmpeg.RunWithEncoderRetry(ctx, runArgs, cpuArgs, func(proc *ffmpeg.Process) error {
		pid := int32(proc.PID())
		_ = q.UpdateStitchJobPID(ctx, &db.UpdateStitchJobPIDParams{ID: jobRow.ID, Pid: &pid})
		registerStitchKill(ctx, proc)
		return nil
	}, func(progress ffmpeg.Progress) { progressChan <- progress })
	close(progressChan)
	<-progressDone

	if encodeErr != nil {
		_ = os.Remove(outputPath)
		if stop := cancelledStitchResult(ctx, q, jobRow.ID, outputPath, downloadsDir); stop != nil {
			return stop
		}
		return fmt.Errorf("ffmpeg failed: %w", encodeErr)
	}
	if stop := cancelledStitchResult(ctx, q, jobRow.ID, outputPath, downloadsDir); stop != nil {
		return stop
	}

	st, err := os.Stat(outputPath)
	if err != nil {
		return fmt.Errorf("output file missing after encode: %w", err)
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

	durSec := probe.Duration
	if err := finishStitchReady(ctx, q, &db.FinishStitchJobReadyParams{
		ID:              jobRow.ID,
		FilePath:        outputPath,
		SizeBytes:       st.Size(),
		DurationSeconds: &durSec,
	}, downloadsDir); err != nil {
		return err
	}
	if jobRow.RenderKind == "export" {
		recordRenderedExportLoudness(ctx, q, jobRow.ID, outputPath)
	}
	noteStitchExport(ctx, q, jobRow.ID, jobRow.RenderKind, true, st.Size(), &durSec, "")
	writeYouTubeSidecar(ctx, q, jobRow.ID, outputPath)
	return nil
}
