package encode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/audiobeds"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/crops"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

type stitchStageTrackerKey struct{}
type stitchDatabaseKey struct{}
type stitchWorkerContext struct {
	db         *db.DatabaseConnection
	exportsDir string
}

type stitchStageTracker struct {
	mu        sync.Mutex
	stage     ExportStage
	lastWrite time.Time
}

// stitchSegmentJSON is the on-the-wire / JSONB format for a sequence segment.
type stitchSegmentJSON struct {
	Type     string  `json:"type"`
	Duration jsnum.F `json:"duration"`
	Title    string  `json:"title,omitempty"`

	// Common media fields (clip, video, stitch). DataStar may send "".
	StartTs           jsnum.F              `json:"start_ts,omitempty"`
	EndTs             jsnum.F              `json:"end_ts,omitempty"`
	Filters           []ffmpeg.FilterSpec  `json:"filters,omitempty"`
	AudioFilters      []string             `json:"audio_filters,omitempty"`
	ProxyCensorSample string               `json:"proxy_censor_sample,omitempty"`
	ProxyCensorSpans  []censor.Span        `json:"proxy_censor_spans,omitempty"`
	TimelineStartUS   int64                `json:"timeline_start_us,omitempty"`
	SegmentID         string               `json:"segment_id,omitempty"`
	Crops             crops.CropArray      `json:"crops,omitempty"`
	Shots             crops.ShotList       `json:"shots,omitempty"`
	Layout            *stitch.TeaserLayout `json:"layout,omitempty"`
	// ClipStartUS is the original clip in-point (µs). Shot times are clip-relative.
	ClipStartUS int64 `json:"clip_start_us,omitempty"`

	// Clip-only
	ClipID  string `json:"clip_id,omitempty"`
	VideoID string `json:"video_id,omitempty"`
	Variant string `json:"variant,omitempty"`

	// Export references (stitch exports)
	ExportJobID string `json:"export_job_id,omitempty"`

	// Title card fields
	BgColor   string  `json:"bg_color,omitempty"`
	Text      string  `json:"text,omitempty"`
	Subtitle  string  `json:"subtitle,omitempty"`
	TextColor string  `json:"text_color,omitempty"`
	FontSize  jsnum.I `json:"font_size,omitempty"`
	Font      string  `json:"font,omitempty"`
	Position  string  `json:"position,omitempty"`
	Audio     string  `json:"audio,omitempty"`
	Role      string  `json:"role,omitempty"`

	// Mix: per-clip trim and look. Match-loudness is a project flag.
	GainDb jsnum.F `json:"gain_db,omitempty"`
	Look   string  `json:"look,omitempty"`
	// Speed is the playback rate. Zero and one keep the source trim.
	Speed jsnum.F `json:"speed,omitempty"`

	// Split sound. AudioAtUS is the project time where this sound starts.
	AudioSplit        bool          `json:"audio_split,omitempty"`
	AudioStartTs      jsnum.F       `json:"audio_start_ts,omitempty"`
	AudioEndTs        jsnum.F       `json:"audio_end_ts,omitempty"`
	AudioAtUS         int64         `json:"audio_at_us,omitempty"`
	ManualCensorSpans []censor.Span `json:"manual_censor_spans,omitempty"`

	// Transition INTO this segment from the previous one.
	// DataStar coerces null signals to "" so we accept raw JSON and parse manually.
	RawTransition json.RawMessage `json:"transition,omitempty"`

	// Parsed lazily by parseTransition().
	Transition *stitchTransitionJSON `json:"-"`
}

func (s *stitchSegmentJSON) parseTransition() {
	if len(s.RawTransition) > 0 && s.RawTransition[0] == '{' {
		var t stitchTransitionJSON
		if json.Unmarshal(s.RawTransition, &t) == nil && (t.Duration > 0 || t.Out > 0 || t.In > 0) {
			s.Transition = &t
		}
	}
}

type stitchTransitionJSON struct {
	Type     string  `json:"type"`
	Duration jsnum.F `json:"duration"` // overlap seconds; zero for a leading fade-in
	Out      jsnum.F `json:"out,omitempty"`
	In       jsnum.F `json:"in,omitempty"`
}

// stitchWorkerID suffixes the base encoder worker id so concurrent stitch
// workers do not share the same locked_by value.
func stitchWorkerID(base string, index int) string {
	return fmt.Sprintf("%s-stitch-%d", base, index)
}

func stitchFrameWorkerID(base string, index int) string {
	return fmt.Sprintf("%s-frame-%d", base, index)
}

// stitchWorker polls for pending stitch jobs and processes them.
// The Exports page limit is the stitch slot count. processing.encoder_workers
// still caps clip exports, and it caps stitch only while queue concurrency is automatic.
func stitchWorker(ctx context.Context, dbc *db.DatabaseConnection, exportsDir, downloadsDir, workerID string, wake <-chan struct{}, index int) {
	if index == 0 {
		go watchStoppedTimings(ctx, dbc)
	}
	q := dbc.Queries(ctx)
	for {
		if ctx.Err() != nil {
			return
		}

		for {
			if !awaitStitchSlot(ctx, dbc, index) {
				return
			}
			if !stitchExportMayClaim(ctx, dbc, index) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
				continue
			}
			jobRow, err := claimStitchSlot(ctx, dbc, workerID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					break
				}
				slog.Error("failed to find/lock pending stitch job", "error", err)
				time.Sleep(2 * time.Second)
				break
			}

			workerCtx := context.WithValue(ctx, stitchDatabaseKey{}, stitchWorkerContext{db: dbc, exportsDir: exportsDir})
			if err := processStitch(workerCtx, q, exportsDir, downloadsDir, jobRow); err != nil {
				jobIDStr := uuidString(jobRow.ID)
				if ctx.Err() != nil && !errors.Is(err, errStitchLostClaim) && !errors.Is(err, errStitchCancelled) {
					cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
					n, releaseErr := q.ReleaseInterruptedPreflight(cleanup, &db.ReleaseInterruptedPreflightParams{
						ID: jobRow.ID, LockedBy: &workerID,
					})
					if releaseErr != nil {
						slog.Warn("could not release interrupted preflight", "job_id", jobIDStr, "error", releaseErr)
					} else if n == 1 {
						recordStitchJobEvent(cleanup, q, jobRow.ID, "queued", "Encoder stopped during preparation. Saved measurements will be reused.")
					}
					cancel()
					return
				}
				if errors.Is(err, errStitchLostClaim) {
					slog.Warn("stitch job lost its claim; left the row with its current owner", "job_id", jobIDStr)
					continue
				}
				if errors.Is(err, errStitchCancelled) || stitchJobCancelled(ctx, q, jobRow.ID) {
					removeCancelledStitchOutput(ctx, q, jobRow.ID, "", downloadsDir)
					ackCtx := context.WithoutCancel(ctx)
					if ackErr := q.AckCancelledStitchJob(ackCtx, jobRow.ID); ackErr != nil {
						slog.Error("failed to acknowledge cancelled stitch job", "job_id", jobIDStr, "error", ackErr)
					}
					recordStitchJobEvent(ackCtx, q, jobRow.ID, "cancelled", "worker stopped and cleaned up the cancelled export")
					slog.Info("stitch job cancelled", "job_id", jobIDStr)
					continue
				}
				var timing *exportTimingError
				if errors.As(err, &timing) {
					dependency, repairErr := queueExportPassage(ctx, q, jobRow.ID, workerID, timing)
					if repairErr != nil {
						slog.Warn("could not schedule export passage repair", "job_id", jobIDStr, "error", repairErr)
					} else if dependency.Valid {
						slog.Info("export awaiting source word verification", "job_id", jobIDStr, "ml_job_id", dependency.String())
						recordStitchJobEvent(ctx, q, jobRow.ID, "held", "Checking disputed source words with "+dependency.String())
						continue
					}
				}
				slog.Error("stitch job failed", "job_id", jobIDStr, "error", err)
				recordStitchJobEvent(context.WithoutCancel(ctx), q, jobRow.ID, "error", err.Error())
				errMsg := err.Error()
				owned, finishErr := q.FinishStitchJobErrorOwned(ctx, &db.FinishStitchJobErrorParams{
					ID:        jobRow.ID,
					LastError: &errMsg,
				}, workerID)
				if finishErr != nil {
					slog.Error("failed to record stitch job error", "job_id", jobIDStr, "error", finishErr)
				}
				if !owned {
					slog.Warn("stitch failure did not apply; claim moved", "job_id", jobIDStr)
					continue
				}
				noteStitchExport(ctx, q, jobRow.ID, jobRow.RenderKind, false, 0, nil, errMsg)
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

// Concurrent workers can observe the same available slot. Lock the
// same control row as queue reordering, then read
// capacity in a new READ COMMITTED statement before taking the job lease.
func claimStitchSlot(ctx context.Context, dbc *db.DatabaseConnection, workerID string) (*db.FindAndLockPendingStitchJobRow, error) {
	var row *db.FindAndLockPendingStitchJobRow
	err := pgx.BeginTxFunc(ctx, dbc.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := dbc.Queries(ctx).WithTx(tx)
		if _, err := q.ServiceReorder(ctx); err != nil {
			return err
		}
		g, err := q.ExportQueueGate(ctx)
		if err != nil {
			return err
		}
		if g.Paused || g.Concurrency > 0 && g.Column4 >= g.Concurrency {
			return nil
		}
		row, err = q.FindAndLockPendingStitchJob(ctx, &workerID)
		// Preserve the claim query's housekeeping even when no job was selected.
		if errors.Is(err, pgx.ErrNoRows) {
			row = nil
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, pgx.ErrNoRows
	}
	return row, nil
}

// stitchFrameWorker claims frames, previews, and thumbnail renders.
// index is gated by processing.frame_workers. This lane does not read the
// export concurrency cap, so a full export pool still leaves a frame claim free.
func stitchFrameWorker(ctx context.Context, dbc *db.DatabaseConnection, exportsDir, downloadsDir, workerID string, wake <-chan struct{}, index int) {
	q := dbc.Queries(ctx)
	for {
		if ctx.Err() != nil {
			return
		}

		for {
			if !runtimecfg.WaitWorker(ctx, "processing.frame_workers", index) {
				return
			}
			claimed, err := q.FindAndLockPendingStitchFrameJob(ctx, &workerID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					break
				}
				slog.Error("failed to find/lock pending stitch frame job", "error", err)
				time.Sleep(2 * time.Second)
				break
			}
			jobRow := stitchJobFromFrameClaim(claimed)

			workerCtx := context.WithValue(ctx, stitchDatabaseKey{}, stitchWorkerContext{db: dbc, exportsDir: exportsDir})
			if err := processStitch(workerCtx, q, exportsDir, downloadsDir, jobRow); err != nil {
				jobIDStr := uuidString(jobRow.ID)
				if errors.Is(err, errStitchLostClaim) {
					slog.Warn("stitch frame job lost its claim; left the row with its current owner", "job_id", jobIDStr)
					continue
				}
				if errors.Is(err, errStitchCancelled) || stitchJobCancelled(ctx, q, jobRow.ID) {
					removeCancelledStitchOutput(ctx, q, jobRow.ID, "", downloadsDir)
					ackCtx := context.WithoutCancel(ctx)
					if ackErr := q.AckCancelledStitchJob(ackCtx, jobRow.ID); ackErr != nil {
						slog.Error("failed to acknowledge cancelled stitch frame job", "job_id", jobIDStr, "error", ackErr)
					}
					recordStitchJobEvent(ackCtx, q, jobRow.ID, "cancelled", "worker stopped and cleaned up the cancelled render")
					slog.Info("stitch frame job cancelled", "job_id", jobIDStr)
					continue
				}
				slog.Error("stitch frame job failed", "job_id", jobIDStr, "error", err)
				recordStitchJobEvent(context.WithoutCancel(ctx), q, jobRow.ID, "error", err.Error())
				errMsg := err.Error()
				owned, finishErr := q.FinishStitchJobErrorOwned(ctx, &db.FinishStitchJobErrorParams{
					ID:        jobRow.ID,
					LastError: &errMsg,
				}, workerID)
				if finishErr != nil {
					slog.Error("failed to record stitch frame job error", "job_id", jobIDStr, "error", finishErr)
				}
				if !owned {
					slog.Warn("stitch frame failure did not apply; claim moved", "job_id", jobIDStr)
					continue
				}
				noteStitchExport(ctx, q, jobRow.ID, jobRow.RenderKind, false, 0, nil, errMsg)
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

func stitchJobFromFrameClaim(row *db.FindAndLockPendingStitchFrameJobRow) *db.FindAndLockPendingStitchJobRow {
	if row == nil {
		return nil
	}
	return &db.FindAndLockPendingStitchJobRow{
		ID:               row.ID,
		CreatedBy:        row.CreatedBy,
		Title:            row.Title,
		Format:           row.Format,
		Quality:          row.Quality,
		Segments:         row.Segments,
		GlobalFilters:    row.GlobalFilters,
		DocumentSnapshot: row.DocumentSnapshot,
		ProjectRevision:  row.ProjectRevision,
		RenderOptions:    row.RenderOptions,
		RenderKind:       row.RenderKind,
		RangeStartUs:     row.RangeStartUs,
		RangeEndUs:       row.RangeEndUs,
		FrameTimeUs:      row.FrameTimeUs,
	}
}

func processStitch(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow) error {
	if jobRow.RenderKind == "export" {
		return storage.RunMediaWriter(ctx, func(run context.Context) error {
			return encodeStitchJob(run, q, exportsDir, downloadsDir, jobRow)
		})
	}
	return encodeStitchJob(ctx, q, exportsDir, downloadsDir, jobRow)
}

func encodeStitchJob(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow) error {
	if err := checkExportWriteVolumes(ctx, exportsDir); err != nil {
		return err
	}
	owner := ""
	if q != nil {
		if snap, err := q.StitchLeaseSnapshot(ctx, jobRow.ID); err == nil {
			owner = snap.LockedBy
		}
	}
	tracker := &stitchStageTracker{}
	ctx = context.WithValue(ctx, stitchStageTrackerKey{}, tracker)
	ctx, stop := watchStitchCancel(ctx, q, jobRow.ID, owner)
	defer stop()
	if err := cancelledStitchResult(ctx, q, jobRow.ID, "", downloadsDir); err != nil {
		return err
	}
	recordStitchJobEvent(ctx, q, jobRow.ID, "claimed", "worker claimed export")
	setStitchJobStage(ctx, q, jobRow.ID, "preparing")
	jobID := uuidString(jobRow.ID)
	logFile, logRing, logErr := beginExportAttemptLog(exportsDir, jobID)
	if logErr == nil {
		activeExportLogs.Store(jobID, logRing)
		ctx = ffmpeg.WithStderrLogWriter(ctx, io.MultiWriter(logFile, logRing))
		defer func() {
			lines := logRing.snapshot()
			tail := strings.Join(lines, "\n")
			if len(lines) > 0 {
				tail += "\n"
			}
			persistCtx := context.WithoutCancel(ctx)
			if lostStitchClaimResult(persistCtx, q, jobRow.ID) == nil {
				if err := q.UpdateStitchJobLogTail(persistCtx, &db.UpdateStitchJobLogTailParams{ID: jobRow.ID, LogTail: &tail}); err != nil {
					slog.Warn("could not persist export log tail", "job_id", jobID, "error", err)
				}
			}
			activeExportLogs.Delete(jobID)
			_ = logFile.Close()
		}()
	} else {
		slog.Warn("could not create export attempt log", "job_id", jobID, "error", logErr)
	}
	if jobRow.RenderKind == "export" {
		ctx = withStitchSourceProbeCache(ctx)
		// The finalizer extracts an exact frame from the finished file. Rendering
		// the same layout synchronously just for a queue poster duplicates source
		// decoding before the encoder can start. UI-requested posters still reuse
		// EnsureExportPoster; existing valid posters remain reusable here.
	}
	if jobRow.RenderKind == "frame" {
		return processCanonicalFrame(ctx, q, exportsDir, downloadsDir, jobRow)
	}
	if len(jobRow.DocumentSnapshot) > 0 {
		return processCanonicalStitch(ctx, q, exportsDir, downloadsDir, jobRow)
	}
	return processStitchBody(ctx, q, exportsDir, downloadsDir, jobRow)
}

func processStitchBody(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow) error {
	return processStitchBodyWithPost(ctx, q, exportsDir, downloadsDir, jobRow, nil)
}

func processStitchBodyWithPost(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow, post func(string) error) error {
	return processStitchBodyWithPostFinalize(ctx, q, exportsDir, downloadsDir, jobRow, post, true)
}

func processStitchBodyWithPostFinalize(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow, post func(string) error, finalize bool) error {
	return processStitchBodyWithFrame(ctx, q, exportsDir, downloadsDir, jobRow, post, finalize, nil)
}

type directFrameOutput struct {
	Path       string
	At         time.Duration
	Data       *[]byte
	ExtraFiles []*os.File
	Env        []string
}

type stitchSourceProbeCache struct {
	mu      sync.Mutex
	results map[string]*ffmpeg.ProbeResult
	probe   func(context.Context, string) (*ffmpeg.ProbeResult, error)
}

type stitchSourceProbeCacheContextKey struct{}

func withStitchSourceProbeCache(ctx context.Context) context.Context {
	if _, ok := ctx.Value(stitchSourceProbeCacheContextKey{}).(*stitchSourceProbeCache); ok {
		return ctx
	}
	return context.WithValue(ctx, stitchSourceProbeCacheContextKey{}, newStitchSourceProbeCache())
}

func stitchSourceProbeCacheFor(ctx context.Context) *stitchSourceProbeCache {
	if cache, ok := ctx.Value(stitchSourceProbeCacheContextKey{}).(*stitchSourceProbeCache); ok && cache != nil {
		return cache
	}
	return newStitchSourceProbeCache()
}

func newStitchSourceProbeCache() *stitchSourceProbeCache {
	return &stitchSourceProbeCache{
		results: make(map[string]*ffmpeg.ProbeResult),
		probe:   ffmpeg.Probe,
	}
}

func (cache *stitchSourceProbeCache) get(ctx context.Context, path string) (*ffmpeg.ProbeResult, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if result, ok := cache.results[path]; ok {
		return result, nil
	}
	result, err := cache.probe(ctx, path)
	if err != nil {
		return nil, err
	}
	if result != nil {
		cache.results[path] = result
	}
	return result, nil
}

func processStitchBodyWithFrame(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow, post func(string) error, finalize bool, frame *directFrameOutput) error {
	return processStitchBodyWithOutput(ctx, q, exportsDir, downloadsDir, jobRow, post, finalize, frame, nil)
}

type directProxyOutput struct {
	Data       *[]byte
	MaxBytes   int64
	ExtraFiles []*os.File
	Env        []string
}

func processStitchBodyWithOutput(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow, post func(string) error, finalize bool, frame *directFrameOutput, proxy *directProxyOutput) error {
	frameOnly := frame != nil
	proxyOnly := proxy != nil
	canonicalJob := len(jobRow.DocumentSnapshot) > 0
	canvasWidth, canvasHeight := stitch.DefaultTeaserCanvasWidth, stitch.DefaultTeaserCanvasHeight
	var mixDoc stitch.Document
	var effectTrimStart, effectTrimDuration int64
	var hasMixDoc bool
	if canonicalJob {
		var snapshot stitch.RenderSnapshot
		if err := json.Unmarshal(jobRow.DocumentSnapshot, &snapshot); err != nil {
			return fmt.Errorf("stitch %s document: %w", uuidString(jobRow.ID), err)
		}
		mixDoc = snapshot.Document
		effectTrimStart, effectTrimDuration = snapshot.EffectTrimStartUS, snapshot.EffectTrimDurationUS
		hasMixDoc = true
		if snapshot.Document.Width > 0 && snapshot.Document.Height > 0 {
			canvasWidth, canvasHeight = snapshot.Document.Width, snapshot.Document.Height
		}
	}
	jobID := uuidString(jobRow.ID)
	slog.Info("processing stitch job", "job_id", jobID, "title", jobRow.Title, "format", jobRow.Format)

	var rawCheck []json.RawMessage
	if err := json.Unmarshal(jobRow.Segments, &rawCheck); err == nil && len(rawCheck) == 1 {
		var peek struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(rawCheck[0], &peek) == nil && peek.Type == "multicam" {
			return processMulticam(ctx, q, exportsDir, downloadsDir, jobRow, rawCheck[0])
		}
	}

	var rawSegs []stitchSegmentJSON
	if err := json.Unmarshal(jobRow.Segments, &rawSegs); err != nil {
		return fmt.Errorf("failed to parse segments: %w", err)
	}
	for i := range rawSegs {
		rawSegs[i].parseTransition()
	}
	if len(rawSegs) == 0 {
		return fmt.Errorf("stitch job has no segments")
	}

	var globalFilterSpecs []ffmpeg.FilterSpec
	if len(jobRow.GlobalFilters) > 0 && string(jobRow.GlobalFilters) != "[]" && string(jobRow.GlobalFilters) != "null" {
		if err := json.Unmarshal(jobRow.GlobalFilters, &globalFilterSpecs); err != nil {
			return fmt.Errorf("stitch %s global filters: %w", jobID, err)
		}
	}
	burnCaptions := ffmpeg.BurnCaptionsEnabled(globalFilterSpecs)
	captionFont := ffmpeg.BurnCaptionsFont(globalFilterSpecs)
	globalFilterSpecs = ffmpeg.StripControlFilters(globalFilterSpecs)

	clipIDMap := map[string]*db.GetClipsForStitchRow{}
	var clipPGUUIDs []pgtype.UUID
	for _, seg := range rawSegs {
		if seg.Type == "clip" && seg.ClipID != "" {
			var u pgtype.UUID
			if err := u.Scan(seg.ClipID); err != nil {
				return fmt.Errorf("invalid clip_id %q: %w", seg.ClipID, err)
			}
			clipPGUUIDs = append(clipPGUUIDs, u)
		}
	}

	if len(clipPGUUIDs) > 0 {
		rows, err := q.GetClipsForStitch(ctx, clipPGUUIDs)
		if err != nil {
			return fmt.Errorf("failed to load clips: %w", err)
		}
		for _, r := range rows {
			clipIDMap[uuidString(r.ID)] = r
		}
	}

	segments := make([]ffmpeg.Segment, 0, len(rawSegs))
	transitions := make([]*ffmpeg.Transition, 0, len(rawSegs))
	var totalDur time.Duration
	sourceProbeCache := stitchSourceProbeCacheFor(ctx)
	var inputCleanups []func()
	defer func() {
		for _, cleanup := range inputCleanups {
			if cleanup != nil {
				cleanup()
			}
		}
	}()
	var censoring *censorJob
	var visualCheck *exportVisualCheck
	if !frameOnly && !proxyOnly {
		censoring = newCensorJob(q, jobRow.RenderOptions)
		if censoring != nil && jobRow.RenderKind == "export" {
			censoring.precomputeTone = true
			censoring.trimStart, censoring.trimDuration = float64(effectTrimStart)/1e6, float64(effectTrimDuration)/1e6
		}
		if finalize && jobRow.RenderKind == "export" && censoring != nil && censoring.opt.Enabled {
			var snapshot stitch.RenderSnapshot
			if json.Unmarshal(jobRow.DocumentSnapshot, &snapshot) == nil && snapshot.Document.Height > snapshot.Document.Width {
				visualCheck = startExportVisualCheck(ctx, func(checkCtx context.Context) map[string]any {
					started := time.Now()
					result := stitch.VisualCoverage(checkCtx, q, snapshot.Document, true)
					recordStitchJobEvent(checkCtx, q, jobRow.ID, "visual_checked", fmt.Sprintf("stored face observations %v; check took %.3fs", result["status"], time.Since(started).Seconds()))
					return result
				})
				defer visualCheck.close()
			}
		}
		defer censoring.cleanup()
		defer func() {
			if err := SaveCensorResult(context.WithoutCancel(ctx), q, jobRow.ID, censorResultOf(censoring)); err != nil {
				slog.Warn("censor result not saved", "job_id", jobID, "error", err)
			}
		}()
	}

	probeHasAudio := func(path string) (bool, error) {
		probe, err := sourceProbeCache.get(ctx, path)
		if err != nil {
			return false, err
		}
		has := probe.AudioStreams > 0
		return has, nil
	}

	var err error
	for i, raw := range rawSegs {
		var tr *ffmpeg.Transition
		if raw.Transition != nil && (raw.Transition.Duration > 0 || raw.Transition.Out > 0 || raw.Transition.In > 0) {
			tr = &ffmpeg.Transition{
				Type:     raw.Transition.Type,
				Duration: time.Duration(float64(raw.Transition.Duration) * float64(time.Second)),
				Out:      time.Duration(float64(raw.Transition.Out) * float64(time.Second)),
				In:       time.Duration(float64(raw.Transition.In) * float64(time.Second)),
			}
			if i == 0 {
				// The first segment fades in from black. That is not an overlap.
				if tr.In <= 0 {
					tr.In = tr.Duration
				}
				tr.Duration = 0
				tr.Out = 0
			}
		}
		transitions = append(transitions, tr)

		switch raw.Type {
		case "title":
			dur := time.Duration(float64(raw.Duration) * float64(time.Second))
			if dur <= 0 {
				dur = 3 * time.Second
			}
			var titleFilters []string
			if len(raw.Filters) > 0 {
				compiled, _, compileErr := ffmpeg.CompileFilterStrings(raw.Filters, nil)
				if compileErr != nil {
					return fmt.Errorf("title segment filters: %w", compileErr)
				}
				titleFilters = compiled
			}
			segments = append(segments, ffmpeg.Segment{
				Type:          ffmpeg.SegmentTitle,
				TitleDuration: dur,
				BgColor:       raw.BgColor,
				Text:          raw.Text,
				Subtitle:      raw.Subtitle,
				TextColor:     raw.TextColor,
				Font:          raw.Font,
				FontSize:      int(raw.FontSize),
				Position:      raw.Position,
				Audio:         resolveTitleAudio(raw.Audio),
				VideoFilters:  titleFilters,
				AudioFilters:  append([]string(nil), raw.AudioFilters...),
				Speed:         segmentPlaybackSpeed(raw),
			})
			totalDur += dur
			if tr != nil {
				totalDur -= tr.Duration
			}

		case "clip":
			clipData, ok := clipIDMap[raw.ClipID]
			if !ok {
				return fmt.Errorf("clip %q not found in database", raw.ClipID)
			}

			videoID := uuidString(clipData.VideoID)
			if clipData.TenantID.Valid && clipData.TenantID.Bytes != [16]byte{} {
				if incoming, scoped := plugin.TenantScope(ctx); scoped && incoming != clipData.TenantID.String() {
					return fmt.Errorf("stitch clip tenant scope mismatch")
				}
				ctx = plugin.WithTenantScope(ctx, clipData.TenantID.String(), true)
			} else if plugin.LiveIngest() != nil {
				return fmt.Errorf("live stitch clip %q has no workspace tenant", raw.ClipID)
			}
			var inputPath string
			var inputCleanup func()
			var sourceErr error
			if clipData.VideoPath != nil {
				inputPath, inputCleanup, sourceErr = recordingSource(ctx, videoID, *clipData.VideoPath)
			}
			if sourceErr != nil {
				return fmt.Errorf("resolve recording for clip %q: %w", raw.ClipID, sourceErr)
			}
			if inputPath == "" {
				inputPath, inputCleanup, _ = plugin.MasterSource(ctx, videoID)
			}
			if inputCleanup != nil {
				inputCleanups = append(inputCleanups, inputCleanup)
			}
			videoDir := filepath.Join(downloadsDir, videoID)
			if inputPath == "" {
				inputPath = findVideoFile(videoDir, videoID)
			}
			if inputPath == "" {
				return fmt.Errorf("video file not found for clip %q in %s", raw.ClipID, videoDir)
			}

			start := time.Duration(clipData.StartTs * float64(time.Second))
			dur := time.Duration(clipData.Duration * float64(time.Second))
			hasAudio := false
			if !frameOnly {
				var probeErr error
				hasAudio, probeErr = probeHasAudio(inputPath)
				if probeErr != nil {
					return fmt.Errorf("failed to probe clip source audio %q: %w", inputPath, probeErr)
				}
			}

			var videoFilters, audioFilters []string
			if len(raw.Filters) > 0 {
				var err error
				cropData := clipData.Crops
				if raw.Crops != nil {
					cropData = raw.Crops
				}
				videoFilters, audioFilters, err = ffmpeg.CompileFilterStrings(raw.Filters, cropData)
				if err != nil {
					return fmt.Errorf("clip %s filters: %w", raw.ClipID, err)
				}
			} else if len(clipData.FilterStack) > 0 && string(clipData.FilterStack) != "[]" && string(clipData.FilterStack) != "null" {
				var specs []ffmpeg.FilterSpec
				if err := json.Unmarshal(clipData.FilterStack, &specs); err != nil {
					return fmt.Errorf("clip %s filter stack: %w", raw.ClipID, err)
				}
				if len(specs) > 0 {
					var err error
					cropData := clipData.Crops
					if raw.Crops != nil {
						cropData = raw.Crops
					}
					videoFilters, audioFilters, err = ffmpeg.CompileFilterStrings(specs, cropData)
					if err != nil {
						return fmt.Errorf("clip %s filters: %w", raw.ClipID, err)
					}
				}
			}
			videoFilters, audioFilters = ffmpeg.AppendStitchMix(videoFilters, audioFilters, raw.Look, float64(raw.GainDb))
			audioFilters = append(audioFilters, raw.AudioFilters...)

			clipStartUS := raw.ClipStartUS
			if clipStartUS == 0 {
				clipStartUS = int64(clipData.StartTs * 1e6)
			}
			mcRaw := raw
			mcRaw.ClipStartUS = clipStartUS
			if len(mcRaw.Crops) == 0 {
				mcRaw.Crops = clipData.Crops
			}
			if len(mcRaw.Shots) == 0 {
				mcRaw.Shots = clipData.ShotList
			}
			segCrops, segShots, segLayout, multicamErr := encoderMulticam(mcRaw, start.Seconds(), dur.Seconds())
			if multicamErr != nil {
				return fmt.Errorf("video %s multicam: %w", videoID, multicamErr)
			}

			clipBase := ffmpeg.Segment{
				Type:         ffmpeg.SegmentClip,
				Input:        inputPath,
				Start:        start,
				Duration:     dur,
				Speed:        segmentPlaybackSpeed(raw),
				HasAudio:     hasAudio,
				VideoFilters: videoFilters,
				AudioFilters: audioFilters,
				Crops:        segCrops,
				Shots:        segShots,
			}
			applySegmentAudio(&clipBase, raw)
			segments, transitions, err = appendExpanded(ctx, segments, transitions, canvasWidth, canvasHeight, clipBase, segLayout, censoring, videoID, burnCaptions, captionFont, videoDir, segmentOutputStart(totalDur, tr, raw.TimelineStartUS))
			if err != nil {
				return err
			}
			totalDur += dur
			if tr != nil {
				totalDur -= tr.Duration
			}

		case "video":
			if raw.VideoID == "" {
				return fmt.Errorf("segment %d: video segment missing video_id", i)
			}
			var videoUUID pgtype.UUID
			if err := videoUUID.Scan(raw.VideoID); err != nil {
				return fmt.Errorf("invalid video_id %q: %w", raw.VideoID, err)
			}
			videoRow, rowErr := q.GetVideoByID(ctx, videoUUID)
			if rowErr != nil {
				return fmt.Errorf("video %q not found: %w", raw.VideoID, rowErr)
			}
			if videoRow.TenantID.Valid && videoRow.TenantID.Bytes != [16]byte{} {
				if incoming, scoped := plugin.TenantScope(ctx); scoped && incoming != videoRow.TenantID.String() {
					return fmt.Errorf("stitch video tenant scope mismatch")
				}
				ctx = plugin.WithTenantScope(ctx, videoRow.TenantID.String(), true)
			} else if plugin.LiveIngest() != nil {
				return fmt.Errorf("live stitch video %q has no workspace tenant", raw.VideoID)
			}
			var videoPath string
			if videoRow.VideoPath != nil {
				videoPath = *videoRow.VideoPath
			}
			inputPath, inputCleanup, sourceErr := recordingSource(ctx, raw.VideoID, videoPath)
			if sourceErr != nil {
				return fmt.Errorf("resolve recording for video %q: %w", raw.VideoID, sourceErr)
			}
			if inputPath == "" {
				inputPath, inputCleanup, _ = plugin.MasterSource(ctx, raw.VideoID)
			}
			if inputCleanup != nil {
				inputCleanups = append(inputCleanups, inputCleanup)
			}
			videoDir := filepath.Join(downloadsDir, raw.VideoID)
			if inputPath == "" {
				inputPath = findVideoFile(videoDir, raw.VideoID)
			}
			if inputPath == "" {
				return fmt.Errorf("video file not found for video %q in %s", raw.VideoID, videoDir)
			}

			start := time.Duration(float64(raw.StartTs) * float64(time.Second))
			dur := time.Duration(float64(raw.Duration) * float64(time.Second))
			hasAudio := false
			if !frameOnly {
				var probeErr error
				hasAudio, probeErr = probeHasAudio(inputPath)
				if probeErr != nil {
					return fmt.Errorf("failed to probe video source audio %q: %w", inputPath, probeErr)
				}
			}
			if raw.EndTs > raw.StartTs {
				dur = time.Duration(float64(raw.EndTs-raw.StartTs) * float64(time.Second))
			}
			if dur <= 0 {
				info, err := ffmpeg.Probe(ctx, inputPath)
				if err != nil {
					return fmt.Errorf("failed to probe video %q: %w", raw.VideoID, err)
				}
				dur = time.Duration(info.Duration*float64(time.Second)) - start
			}

			var videoFilters, audioFilters []string
			if len(raw.Filters) > 0 {
				var err error
				videoFilters, audioFilters, err = ffmpeg.CompileFilterStrings(raw.Filters, raw.Crops)
				if err != nil {
					return fmt.Errorf("video %s filters: %w", raw.VideoID, err)
				}
			}
			videoFilters, audioFilters = ffmpeg.AppendStitchMix(videoFilters, audioFilters, raw.Look, float64(raw.GainDb))
			audioFilters = append(audioFilters, raw.AudioFilters...)

			segCrops, segShots, segLayout, multicamErr := encoderMulticam(raw, start.Seconds(), dur.Seconds())
			if multicamErr != nil {
				return fmt.Errorf("video %s multicam: %w", raw.VideoID, multicamErr)
			}

			firstExpanded := len(segments)
			videoBase := ffmpeg.Segment{
				Type:         ffmpeg.SegmentClip,
				Input:        inputPath,
				Start:        start,
				Duration:     dur,
				Speed:        segmentPlaybackSpeed(raw),
				HasAudio:     hasAudio,
				VideoFilters: videoFilters,
				AudioFilters: audioFilters,
				Crops:        segCrops,
				Shots:        segShots,
			}
			applySegmentAudio(&videoBase, raw)
			segments, transitions, err = appendExpanded(ctx, segments, transitions, canvasWidth, canvasHeight, videoBase, segLayout, censoring, raw.VideoID, burnCaptions, captionFont, videoDir, segmentOutputStart(totalDur, tr, raw.TimelineStartUS))
			if err != nil {
				return err
			}
			if proxyOnly && raw.ProxyCensorSample != "" {
				proxySource := start.Seconds()
				if raw.AudioSplit && raw.AudioEndTs > raw.AudioStartTs {
					proxySource = float64(raw.AudioStartTs)
				}
				if err := applyProxyClipCensor(segments, firstExpanded, raw.ProxyCensorSample, raw.ProxyCensorSpans, proxySource); err != nil {
					return fmt.Errorf("proxy segment %q censor clip: %w", raw.SegmentID, err)
				}
			}
			totalDur += dur
			if tr != nil {
				totalDur -= tr.Duration
			}

		case "stitch":
			inputPath, dur, err := resolveExportFile(ctx, q, raw.Type, raw.ExportJobID, float64(raw.Duration), float64(raw.StartTs), float64(raw.EndTs))
			if err != nil {
				return fmt.Errorf("segment %d: %w", i, err)
			}

			start := time.Duration(float64(raw.StartTs) * float64(time.Second))
			hasAudio := false
			if !frameOnly {
				var probeErr error
				hasAudio, probeErr = probeHasAudio(inputPath)
				if probeErr != nil {
					return fmt.Errorf("failed to probe %s source audio %q: %w", raw.Type, inputPath, probeErr)
				}
			}

			var videoFilters, audioFilters []string
			if len(raw.Filters) > 0 {
				var compileErr error
				videoFilters, audioFilters, compileErr = ffmpeg.CompileFilterStrings(raw.Filters, nil)
				if compileErr != nil {
					return fmt.Errorf("export %s: segment filters: %w", raw.ExportJobID, compileErr)
				}
			}
			videoFilters, audioFilters = ffmpeg.AppendStitchMix(videoFilters, audioFilters, raw.Look, float64(raw.GainDb))
			audioFilters = append(audioFilters, raw.AudioFilters...)

			stitchBase := ffmpeg.Segment{
				Type:         ffmpeg.SegmentClip,
				Input:        inputPath,
				Start:        start,
				Duration:     dur,
				Speed:        segmentPlaybackSpeed(raw),
				HasAudio:     hasAudio,
				VideoFilters: videoFilters,
				AudioFilters: audioFilters,
			}
			applySegmentAudio(&stitchBase, raw)
			segments, transitions, err = appendExpanded(ctx, segments, transitions, canvasWidth, canvasHeight, stitchBase, encoderLayout(raw.Layout), nil, "", false, "", "", segmentOutputStart(totalDur, tr, raw.TimelineStartUS))
			if err != nil {
				return err
			}
			totalDur += dur
			if tr != nil {
				totalDur -= tr.Duration
			}

		default:
			return fmt.Errorf("unknown segment type: %q", raw.Type)
		}
	}

	if !frameOnly && !proxyOnly && (jobRow.RenderKind == "export" || jobRow.RenderKind == "") {
		if err := censoring.preflight(); err != nil {
			return err
		}
	}
	var globalVideoFilters, globalAudioFilters []string
	if len(globalFilterSpecs) > 0 {
		var err error
		globalVideoFilters, globalAudioFilters, err = ffmpeg.CompileFilterStrings(globalFilterSpecs, nil)
		if err != nil {
			return fmt.Errorf("stitch %s global filters: %w", jobID, err)
		}
	}
	globalAudioFilters = ffmpeg.FinalExportAudioFilters(globalAudioFilters)

	stitchExportDir := filepath.Join(exportsDir, "stitch")
	if !frameOnly && !proxyOnly {
		if err := os.MkdirAll(stitchExportDir, 0o755); err != nil {
			return fmt.Errorf("failed to create stitch export dir: %w", err)
		}
	}

	videoPreset, audioPreset, ext := ffmpeg.ExportPresetForFormat(jobRow.Format, jobRow.Quality)
	outputPath := filepath.Join(stitchExportDir, jobID+ext)
	if frameOnly {
		outputPath = frame.Path
	} else if proxyOnly {
		outputPath = "pipe:1"
	}
	checkCancelled := func(path string) error {
		if frameOnly || proxyOnly {
			if ctx.Err() != nil {
				return errStitchCancelled
			}
			return nil
		}
		return cancelledStitchResult(ctx, q, jobRow.ID, path, downloadsDir)
	}
	defer func() {
		if !frameOnly && !proxyOnly && stitchJobCancelled(ctx, q, jobRow.ID) {
			removeCancelledStitchOutput(ctx, q, jobRow.ID, outputPath, downloadsDir)
		}
	}()

	exportThreads := exportThreadBudget(ctx)
	if (frameOnly || proxyOnly) && exportThreads > 2 {
		exportThreads = 2
	}
	codecOpts := []ffmpeg.Option{ffmpeg.ExportThreads(exportThreads)}
	if hasMixDoc {
		if integrated, truePeak, lra, ok := stitch.MasterLoudnormTargets(mixDoc.Settings.Master); ok {
			codecOpts = append(codecOpts, ffmpeg.WithExportLoudnorm(ffmpeg.LoudnormFilter(integrated, truePeak, lra)))
		}
	}
	if proxyOnly {
		codecOpts = []ffmpeg.Option{ffmpeg.VideoCodec("libx264"), ffmpeg.Preset("ultrafast"), ffmpeg.CRF(30), ffmpeg.PixelFormat("yuv420p"), ffmpeg.AudioCodec("aac"), ffmpeg.AudioBitrate("96k"), ffmpeg.AudioSampleRate(48000), ffmpeg.ExportThreads(exportThreads)}
	} else if !frameOnly {
		codecOpts = ffmpeg.Flatten(videoPreset)
		if audioPreset != nil {
			codecOpts = append(codecOpts, ffmpeg.Flatten(audioPreset)...)
		}
		codecOpts = append(codecOpts,
			ffmpeg.Metadata("encoded_by", "Rewind Video Archive"),
			ffmpeg.Metadata("comment", "Stitched with Rewind https://github.com/ThirdCoastInteractive/Rewind"),
		)
		if jobRow.Title != "" {
			codecOpts = append(codecOpts, ffmpeg.Metadata("title", jobRow.Title))
		}
		codecOpts = append(codecOpts, ffmpeg.ExportThreads(exportThreads))
		codecOpts = append(codecOpts, ffmpeg.ExportVideoOptions(jobRow.Format, runtimecfg.String(ctx, "processing.export_encoder"), jobRow.Quality)...)
	}

	outW, outH := 1920, 1080
	outFPS := 30.0
	canonicalDimensions := false
	if len(jobRow.DocumentSnapshot) > 0 {
		var canonical stitch.RenderSnapshot
		if err := json.Unmarshal(jobRow.DocumentSnapshot, &canonical); err == nil {
			if config, configErr := canonicalRenderConfigFromSnapshot(canonical); configErr == nil {
				outW, outH, outFPS = config.Width, config.Height, config.FPS
				canonicalDimensions = true
			}
		}
	}
	var srcProbe *ffmpeg.ProbeResult
	for _, seg := range segments {
		if seg.Type != ffmpeg.SegmentClip || seg.Input == "" {
			continue
		}
		p, err := sourceProbeCache.get(ctx, seg.Input)
		if err == nil && p != nil {
			srcProbe = p
			if !canonicalDimensions && p.Width > 0 && p.Height > 0 {
				outW, outH = ffmpeg.FitExportSize(p.Width, p.Height, 1920, 1080)
			}
			if !canonicalDimensions && p.FPS >= 1 && p.FPS <= 120 {
				outFPS = p.FPS
			}
		}
		break
	}

	if proxyOnly {
		proxyW, proxyH := CanonicalProxyDimensions(outW, outH)
		segments = scalePreviewTitleFonts(segments, outH, proxyH)
		outW, outH = proxyW, proxyH
		codecOpts = append(codecOpts, ffmpeg.FastScale())
	} else if !frameOnly && ffmpeg.PreviewQuality(jobRow.Quality) {
		nextW, nextH := ffmpeg.PreviewCanvasSize(outW, outH)
		segments = scalePreviewTitleFonts(segments, outH, nextH)
		if nextW != outW || nextH != outH {
			slog.Info("stitch preview canvas", "job_id", jobID, "from", fmt.Sprintf("%dx%d", outW, outH), "to", fmt.Sprintf("%dx%d", nextW, nextH))
		}
		outW, outH = nextW, nextH
	}

	var mixLanes []ffmpeg.MixLane
	if len(mixDoc.Effects) > 0 {
		codecOpts = append(codecOpts, ffmpeg.WithTimedEffects(mixDoc.Effects, effectTrimStart, effectTrimDuration))
	}
	if hasMixDoc && stitch.HasActiveTracks(mixDoc) {
		lanes, cleanups, laneErr := resolveMixLanes(ctx, q, downloadsDir, mixDoc, probeHasAudio)
		inputCleanups = append(inputCleanups, cleanups...)
		if laneErr != nil {
			return laneErr
		}
		scaleMixLanes(lanes, canvasWidth, canvasHeight, outW, outH)
		mixLanes = lanes
		if len(mixLanes) > 0 {
			codecOpts = append(codecOpts, ffmpeg.WithMixLanes(mixLanes))
			for _, lane := range mixLanes {
				if end := lane.At + lane.Duration; end > totalDur {
					totalDur = end
				}
			}
		}
	}

	if err := checkCancelled(outputPath); err != nil {
		return err
	}

	copied := false
	if len(mixDoc.Effects) == 0 && len(mixLanes) == 0 && !frameOnly && !proxyOnly && !ffmpeg.PreviewQuality(jobRow.Quality) && srcProbe != nil && (jobRow.Format == "mp4" || jobRow.Format == "") &&
		len(globalVideoFilters) == 0 && len(globalAudioFilters) == 0 &&
		ffmpeg.StitchCopyEligible(segments, transitions) && !ffmpeg.StitchNeedsRetimedGraph(segments, transitions) {
		slog.Info("stitch copy-concat", "job_id", jobID, "w", outW, "h", outH, "fps", outFPS)
		copyProgress := make(chan ffmpeg.Progress, 100)
		copyProgressDone := make(chan struct{})
		go func() {
			defer close(copyProgressDone)
			persistStitchProgress(ctx, q, jobRow.ID, totalDur, copyProgress)
		}()
		pidCallback := func(proc *ffmpeg.Process) {
			if proc == nil {
				setStitchPIDOwned(ctx, q, jobRow.ID, nil)
				registerStitchKill(ctx, nil)
				return
			}
			pid := int32(proc.PID())
			setStitchPIDOwned(ctx, q, jobRow.ID, &pid)
			registerStitchKill(ctx, proc)
		}
		copyErr := ffmpeg.StitchCopyConcatWithProcess(ctx, segments, outputPath, srcProbe, copyProgress, exportThreads, pidCallback)
		close(copyProgress)
		<-copyProgressDone
		if copyErr != nil {
			if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
				return lost
			}
			if stop := checkCancelled(outputPath); stop != nil {
				return stop
			}
			_ = os.Remove(outputPath)
			slog.Warn("stitch copy-concat failed, re-encoding", "job_id", jobID, "error", copyErr)
		} else if stop := checkCancelled(outputPath); stop != nil {
			return stop
		} else if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
			return lost
		} else if avErr := ffmpeg.CheckExportAVStart(ctx, outputPath); avErr != nil {
			// N-104: stream-copied clips can start video on an earlier
			// keyframe than audio. Re-encode is frame-accurate, so fall back.
			_ = os.Remove(outputPath)
			slog.Warn("stitch copy-concat A/V start skew, re-encoding", "job_id", jobID, "error", avErr)
		} else {
			copied = true
		}
	}

	if !copied {
		if frameOnly {
			cmd := ffmpeg.StitchFrameCommandFPSStrict(segments, transitions, outputPath, globalVideoFilters, outW, outH, outFPS, frame.At, codecOpts...)
			slog.Info("stitch frame ffmpeg command", "job_id", jobID, "args", strings.Join(cmd.Build(), " "))
			if frame.Data != nil {
				args := cmd.Build()
				if len(args) == 0 || args[len(args)-1] != outputPath {
					return fmt.Errorf("frame renderer command has unexpected output path")
				}
				args = append([]string{"-nostdin"}, args[:len(args)-1]...)
				args = append(args, "-f", "image2pipe", "-vcodec", "png", "pipe:1")
				data, runErr := runFFmpegOutputEnv(ctx, args, nil, frame.ExtraFiles, maxCanonicalFramePNG, frame.Env)
				if runErr != nil {
					return fmt.Errorf("frame render failed: %w", runErr)
				}
				*frame.Data = data
				return checkCancelled(outputPath)
			}
			result := cmd.RunCapture(ctx)
			if result.Err != nil {
				return fmt.Errorf("frame render failed: %w (%s)", result.Err, strings.TrimSpace(result.Logs))
			}
			return checkCancelled(outputPath)
		}
		if proxyOnly {
			cmd := ffmpeg.StitchCommandFPSStrict(segments, transitions, outputPath, globalVideoFilters, globalAudioFilters, outW, outH, outFPS, codecOpts...)
			args := cmd.Build()
			if len(args) == 0 || args[len(args)-1] != outputPath {
				return fmt.Errorf("proxy renderer command has unexpected output path")
			}
			args = append([]string{"-nostdin"}, args[:len(args)-1]...)
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-movflags" && args[i+1] == "+faststart" {
					args = append(args[:i], args[i+2:]...)
					break
				}
			}
			args = append(args, "-movflags", "+frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1")
			data, runErr := runFFmpegOutputEnv(ctx, args, nil, proxy.ExtraFiles, proxy.MaxBytes, proxy.Env)
			if runErr != nil {
				return fmt.Errorf("proxy render failed: %w", runErr)
			}
			*proxy.Data = data
			return checkCancelled(outputPath)
		}
		slog.Info("rendering stitch", "job_id", jobID, "segments", len(segments), "fps", outFPS)
		setStitchJobStage(ctx, q, jobRow.ID, ExportStageRender)

		progressChan := make(chan ffmpeg.Progress, 100)
		progressDone := make(chan struct{})
		go func() {
			persistStitchProgress(ctx, q, jobRow.ID, totalDur, progressChan)
			close(progressDone)
		}()
		// Lossless intermediates can grow by many GiB after the admission check.
		renderCtx, stopWatching := watchRenderSpace(ctx, 3*time.Second, func() error {
			return checkExportWriteVolumes(ctx, exportsDir)
		})
		encodeErr := ffmpeg.RunStitchExport(renderCtx, segments, transitions, outputPath, globalVideoFilters, globalAudioFilters, outW, outH, outFPS, canonicalJob, func(proc *ffmpeg.Process) error {
			pid := int32(proc.PID())
			setStitchPIDOwned(ctx, q, jobRow.ID, &pid)
			registerStitchKill(ctx, proc)
			return nil
		}, func(progress ffmpeg.Progress) { progressChan <- progress }, codecOpts...)
		stopWatching()
		if cause := context.Cause(renderCtx); errors.Is(cause, storage.ErrDiskLow) {
			encodeErr = cause
		}
		close(progressChan)
		<-progressDone

		if encodeErr != nil {
			if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
				return lost
			}
			_ = os.Remove(outputPath)
			if stop := cancelledStitchResult(ctx, q, jobRow.ID, outputPath, downloadsDir); stop != nil {
				return stop
			}
			return fmt.Errorf("ffmpeg failed: %w", encodeErr)
		}
		if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
			return lost
		}
		if stop := cancelledStitchResult(ctx, q, jobRow.ID, outputPath, downloadsDir); stop != nil {
			return stop
		}
	}

	if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
		return lost
	}
	st, err := os.Stat(outputPath)
	if err != nil {
		return fmt.Errorf("output file missing after encode: %w", err)
	}

	setStitchJobStage(ctx, q, jobRow.ID, "validating_output")
	probe, probeErr := ffmpeg.Probe(ctx, outputPath)
	if probeErr != nil {
		if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
			return lost
		}
		_ = os.Remove(outputPath)
		return fmt.Errorf("output validation failed (ffprobe): %w", probeErr)
	}
	if probe.VideoStreams < 1 {
		if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
			return lost
		}
		_ = os.Remove(outputPath)
		return fmt.Errorf("output validation failed: no video stream")
	}
	if probe.Duration < 0.5 {
		if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
			return lost
		}
		_ = os.Remove(outputPath)
		return fmt.Errorf("output validation failed: duration too short (%.2fs)", probe.Duration)
	}
	// N-104 export QA: audio must start at t=0 and with the video.
	if avErr := ffmpeg.CheckExportAVStart(ctx, outputPath); avErr != nil {
		if lost := lostStitchClaimResult(ctx, q, jobRow.ID); lost != nil {
			return lost
		}
		_ = os.Remove(outputPath)
		return fmt.Errorf("output validation failed (A/V start, N-104): %w", avErr)
	}
	if post != nil {
		setStitchJobStage(ctx, q, jobRow.ID, ExportStageFinalize)
		if err := post(outputPath); err != nil {
			if stop := cancelledStitchResult(ctx, q, jobRow.ID, outputPath, downloadsDir); stop != nil {
				return stop
			}
			return fmt.Errorf("canonical composition failed: %w", err)
		}
		st, err = os.Stat(outputPath)
		if err != nil {
			return fmt.Errorf("output missing after composition: %w", err)
		}
	}
	if !finalize {
		return nil
	}
	setStitchJobStage(ctx, q, jobRow.ID, ExportStageFinalize)

	if jobRow.RenderKind == "export" && censoring != nil && censoring.opt.Enabled {
		var manual []CensorSpan
		for _, m := range mixDoc.CensorMarks {
			start, end := censoring.outputRange(float64(m.StartUS)/1e6, float64(m.EndUS)/1e6)
			if end > start {
				manual = append(manual, CensorSpan{Word: m.Label, Start: start, End: end})
			}
		}
		setStitchJobStage(ctx, q, jobRow.ID, "verifying_audio")
		censoring.verifyOutput(ctx, outputPath, manual)
		if censoring.canRepairAudio() {
			setStitchJobStage(ctx, q, jobRow.ID, "repairing_audio")
			if err := censoring.repairAudio(ctx, outputPath, func() error {
				return lostStitchClaimResult(ctx, q, jobRow.ID)
			}); err != nil {
				// Keep the original and its failing report available for review.
				slog.Warn("censor audio repair failed", "job_id", jobID, "error", err)
			} else if st, err = os.Stat(outputPath); err != nil {
				return fmt.Errorf("stat repaired output: %w", err)
			}
		}
		if visualCheck != nil {
			setStitchJobStage(ctx, q, jobRow.ID, "verifying_visual")
			censoring.result.VisualVerification = visualCheck.wait()
		}
		if err := SaveCensorResult(ctx, q, jobRow.ID, censorResultOf(censoring)); err != nil {
			return err
		}
	}

	durSec := probe.Duration
	var renderedLUFS *float64
	if jobRow.RenderKind == "export" {
		setStitchJobStage(ctx, q, jobRow.ID, "poster")
		if err := extractReadyExportPoster(ctx, q, exportsDir, jobRow, outputPath, durSec); err != nil {
			slog.Warn("could not extract ready export poster", "job_id", jobID, "error", err)
		}
		setStitchJobStage(ctx, q, jobRow.ID, "measuring_audio")
		if lufs, err := ffmpeg.MeasureIntegratedLoudness(ctx, outputPath); err == nil {
			renderedLUFS = &lufs
		} else {
			slog.Warn("could not measure rendered export loudness", "job_id", jobID, "error", err)
		}
	}
	if err := finishStitchReady(ctx, q, &db.FinishStitchJobReadyParams{
		ID:              jobRow.ID,
		FilePath:        outputPath,
		SizeBytes:       st.Size(),
		DurationSeconds: &durSec,
	}, downloadsDir); err != nil {
		return err
	}
	if renderedLUFS != nil {
		if err := q.SetReadyStitchJobLoudness(ctx, jobRow.ID, float32(*renderedLUFS)); err != nil {
			slog.Warn("could not persist rendered export loudness", "job_id", jobID, "error", err)
		}
	}
	noteStitchExport(ctx, q, jobRow.ID, jobRow.RenderKind, true, st.Size(), &durSec, "")
	writeYouTubeSidecar(ctx, q, jobRow.ID, outputPath)

	slog.Info("stitch job complete", "job_id", jobID, "size_bytes", st.Size())
	return nil
}

func recordRenderedExportLoudness(ctx context.Context, q *db.Queries, jobID pgtype.UUID, outputPath string) {
	lufs, err := ffmpeg.MeasureIntegratedLoudness(ctx, outputPath)
	if err != nil {
		slog.Warn("could not measure rendered export loudness", "job_id", uuidString(jobID), "error", err)
		return
	}
	if err := q.SetReadyStitchJobLoudness(ctx, jobID, float32(lufs)); err != nil {
		slog.Warn("could not persist rendered export loudness", "job_id", uuidString(jobID), "lufs", lufs, "error", err)
	}
}

// writeYouTubeSidecar writes the upload package beside a finished render.
// A sidecar failure leaves the finished render in place.
func writeYouTubeSidecar(ctx context.Context, q *db.Queries, jobID pgtype.UUID, outputPath string) {
	projectID, err := q.StitchJobProjectID(ctx, jobID)
	if err != nil {
		slog.Warn("youtube sidecar skipped", "job_id", uuidString(jobID), "err", err)
		return
	}
	pack, err := q.GetStitchYouTubePackaging(ctx, projectID)
	if err != nil {
		slog.Warn("youtube sidecar skipped", "job_id", uuidString(jobID), "err", err)
		return
	}
	var chapters []stitch.YouTubeChapter
	if len(pack.YoutubeChapters) > 0 && string(pack.YoutubeChapters) != "null" {
		if err := json.Unmarshal(pack.YoutubeChapters, &chapters); err != nil {
			slog.Warn("youtube sidecar skipped", "job_id", uuidString(jobID), "err", err)
			return
		}
	}
	body, err := stitch.MarshalYouTubeExport(pack.Title, pack.Description, pack.YoutubePlaylist, pack.Tags, chapters)
	if err != nil {
		slog.Warn("youtube sidecar skipped", "job_id", uuidString(jobID), "err", err)
		return
	}
	sidecar := strings.TrimSuffix(outputPath, filepath.Ext(outputPath)) + ".youtube.json"
	if err := os.WriteFile(sidecar, append(body, '\n'), 0o644); err != nil {
		slog.Warn("youtube sidecar skipped", "job_id", uuidString(jobID), "err", err)
	}
}

// Measure source-linked captions before compiling burned or sidecar subtitles.
func measureExportCaptions(ctx context.Context, q *db.Queries, snap *stitch.RenderSnapshot) error {
	if q == nil || snap.Options.CaptionMode == "none" || len(snap.Document.Captions) == 0 {
		return nil
	}
	job := censorJob{q: q, cues: map[string][]storedCue{}, known: map[string]bool{}}
	seen := map[string]bool{}
	for _, caption := range snap.Document.Captions {
		id := caption.SourceVideoID
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		rows, _, err := job.load(ctx, id)
		if err != nil {
			return err
		}
		media := job.media[id]
		cues := make([]censor.RichCue, len(rows))
		for i, row := range rows {
			cues[i] = row.RichCue
		}
		var opts censor.Options
		if snap.Options.Censor != nil {
			opts = *snap.Options.Censor
		}
		_, err = stitch.ApplySourceTiming(ctx, &snap.Document, id, wordalign.OpenMeasurements(media.path, media.lang), cues, opts, stitch.SourceCuts(snap.Document, id), true)
		if err != nil {
			return err
		}
	}
	return nil
}

func processCanonicalStitch(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow) error {
	return processCanonicalStitchFinalize(ctx, q, exportsDir, downloadsDir, jobRow, true, nil)
}

func processCanonicalStitchFinalize(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, jobRow *db.FindAndLockPendingStitchJobRow, finalize bool, extraPost func(string) error) error {
	var snap stitch.RenderSnapshot
	if err := json.Unmarshal(jobRow.DocumentSnapshot, &snap); err != nil {
		return fmt.Errorf("invalid canonical snapshot: %w", err)
	}

	var err error
	clockStart, clockEnd := int64(0), snap.Timeline.DurationUS
	if snap.Options.Scope == "range" {
		clockStart, clockEnd = snap.Options.StartUS, snap.Options.EndUS
	}
	snap.Document.Overlays = stitch.ClockTextOverlays(snap.Document.Overlays, snap.Timeline.OverlayClocks, clockStart, clockEnd)
	if snap.Options.Scope == "range" {
		_, _, err = sliceCanonicalWindow(&snap, snap.Options.StartUS, snap.Options.EndUS)
		if err != nil {
			return err
		}
	}
	if err := measureExportCaptions(ctx, q, &snap); err != nil {
		return err
	}
	segs, err := canonicalLegacySegments(snap)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(segs)
	jobCopy := *jobRow
	jobCopy.Segments = b
	if snap.Options.Scope == "range" || len(snap.Document.Tracks) > 0 {
		encoded, marshalErr := json.Marshal(snap)
		if marshalErr != nil {
			return fmt.Errorf("stitch document: %w", marshalErr)
		}
		jobCopy.DocumentSnapshot = encoded
	}
	// The project look is applied on each segment chain. A second global pass
	// would repaint an override onto every segment. Captions stay global.
	jobCopy.GlobalFilters, err = stitch.AppendPictureFilters(snap.Document.Settings.Filter, nil)
	if err != nil {
		return err
	}
	if len(jobCopy.GlobalFilters) == 0 || string(jobCopy.GlobalFilters) == "null" {
		jobCopy.GlobalFilters = []byte("[]")
	}
	overlay, cleanup, err := prepareCanonicalVectorOverlay(snap)
	if err != nil {
		return fmt.Errorf("prepare stitch overlays: %w", err)
	}
	defer cleanup()
	var post func(string) error
	if overlay == nil && len(snap.Document.Overlays) != 0 {
		post = func(output string) error { return applyCanonicalOverlays(ctx, output, snap) }
	}
	render := func(after func(string) error) error {
		if overlay != nil {
			// Draw overlays after global filters and burned captions, as in the
			// separate pass, but before the first and only video encode.
			var globals []ffmpeg.FilterSpec
			if err := json.Unmarshal(jobCopy.GlobalFilters, &globals); err != nil {
				return err
			}
			jobCopy.GlobalFilters, err = json.Marshal(append(globals, *overlay))
			if err != nil {
				return err
			}
		}
		return processStitchBodyWithPostFinalize(ctx, q, exportsDir, downloadsDir, &jobCopy, combinePosts(post, after), finalize)
	}
	if snap.Options.CaptionMode == "none" || len(snap.Document.Captions) == 0 {
		return render(extraPost)
	}
	format := snap.Options.CaptionMode
	if format == "burn" {
		format = "ass"
	}
	doc := snap.Document
	wordHighlight := snap.Options.WordHighlight
	doc, wordHighlight = applyCanonicalWordHighlight(doc, snap.Options)
	if snap.Options.Censor != nil {
		doc = maskCaptionDocument(doc, *snap.Options.Censor)
	}
	content, err := CompileCanonicalCaptions(doc, format, wordHighlight)
	if err != nil {
		return err
	}
	if snap.Options.CaptionMode == "burn" {
		f, err := os.CreateTemp("", "rewind-stitch-captions-*.ass")
		if err != nil {
			return err
		}
		name := f.Name()
		defer os.Remove(name)
		if _, err = f.WriteString(content); err != nil {
			f.Close()
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		fontDir, err := writeSnapshotFonts(snap.Fonts)
		if err != nil {
			return err
		}
		defer os.RemoveAll(fontDir)
		var globals []ffmpeg.FilterSpec
		if len(jobCopy.GlobalFilters) > 0 {
			_ = json.Unmarshal(jobCopy.GlobalFilters, &globals)
		}
		assName := strings.ReplaceAll(filepath.ToSlash(name), ":", `\:`)
		assName = strings.ReplaceAll(assName, "'", `\'`)
		fontsPath := strings.ReplaceAll(filepath.ToSlash(fontDir), ":", `\:`)
		fontsPath = strings.ReplaceAll(fontsPath, "'", `\'`)
		globals = append(globals, ffmpeg.FilterSpec{Type: "ass", Params: map[string]any{"filename": assName, "fontsdir": fontsPath}})
		jobCopy.GlobalFilters, _ = json.Marshal(globals)
		return render(extraPost)
	}
	return render(func(output string) error {
		if extraPost != nil {
			if err := extraPost(output); err != nil {
				return err
			}
		}
		ext := "." + snap.Options.CaptionMode
		return os.WriteFile(output+ext, []byte(content), 0o644)
	})
}

func combinePosts(a, b func(string) error) func(string) error {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return func(path string) error {
		if err := a(path); err != nil {
			return err
		}
		return b(path)
	}
}

// errStitchCancelled means the job status flipped to cancelled. The worker
// must not mark that row ready or error.
var errStitchCancelled = errors.New("stitch job cancelled")

type stitchKillKey struct{}

// stitchKiller stops the ffmpeg process this encode started.
type stitchKiller struct {
	mu sync.Mutex
	fn func()
}

func (k *stitchKiller) set(fn func()) {
	if k == nil {
		return
	}
	k.mu.Lock()
	k.fn = fn
	k.mu.Unlock()
}

func (k *stitchKiller) stop() {
	if k == nil {
		return
	}
	k.mu.Lock()
	fn := k.fn
	k.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// stitchClaimAllowed is the worker claim rule. Cancelled is never queued.
func stitchClaimAllowed(status string) bool {
	return status == "queued"
}

// stitchRecoveryRevives reports the only status startup and stale recovery put back on the queue.
func stitchRecoveryRevives(status string) bool {
	return status == "processing"
}

func registerStitchKill(ctx context.Context, proc *ffmpeg.Process) {
	killer, _ := ctx.Value(stitchKillKey{}).(*stitchKiller)
	if killer == nil {
		return
	}
	if proc == nil {
		killer.set(nil)
		return
	}
	killer.set(func() { _ = proc.Kill() })
}

func persistStitchProgress(ctx context.Context, q *db.Queries, jobID pgtype.UUID, totalDur time.Duration, progress <-chan ffmpeg.Progress) {
	expectedUS := totalDur.Microseconds()
	lastWrite := time.Time{}
	for update := range progress {
		now := time.Now()
		tracker, _ := ctx.Value(stitchStageTrackerKey{}).(*stitchStageTracker)
		stageNow := ExportStage("")
		if tracker != nil {
			tracker.mu.Lock()
			if !ProgressWriteDue(tracker.lastWrite, now) {
				tracker.mu.Unlock()
				continue
			}
			tracker.lastWrite = now
			stageNow = tracker.stage
			tracker.mu.Unlock()
		} else if !ProgressWriteDue(lastWrite, now) {
			continue
		} else {
			lastWrite = now
		}
		snapshot := ProgressFromFFmpeg(update, expectedUS, now)
		if stageNow != "" {
			snapshot.Stage = stageNow
		}
		stage := string(snapshot.Stage)
		outUS, pct := snapshot.OutUS, snapshot.Percent
		lastAt := pgtype.Timestamptz{Time: now, Valid: true}
		if err := q.UpdateStitchJobProgress(ctx, &db.UpdateStitchJobProgressParams{ID: jobID, ProgressPct: pct, Stage: &stage, ProgressOutUs: &outUS, ProgressSpeed: snapshot.Speed, LastProgressAt: lastAt}); err != nil {
			slog.Warn("could not persist stitch progress", "job_id", uuidString(jobID), "error", err)
		}
	}
}

func setStitchJobStage(ctx context.Context, q *db.Queries, id pgtype.UUID, stage ExportStage) {
	if q == nil || !id.Valid {
		return
	}
	tracker, tracked := ctx.Value(stitchStageTrackerKey{}).(*stitchStageTracker)
	nowTime := time.Now()
	shouldWrite := true
	if tracked {
		tracker.mu.Lock()
		if tracker.stage == stage {
			tracker.mu.Unlock()
			return
		}
		tracker.stage = stage
		shouldWrite = ProgressWriteDue(tracker.lastWrite, nowTime)
		if shouldWrite {
			tracker.lastWrite = nowTime
		}
		tracker.mu.Unlock()
	}
	value := string(stage)
	if shouldWrite {
		now := pgtype.Timestamptz{Time: nowTime, Valid: true}
		if err := q.UpdateStitchJobProgress(ctx, &db.UpdateStitchJobProgressParams{ID: id, ProgressPct: 0, Stage: &value, LastProgressAt: now}); err != nil {
			slog.Warn("could not persist stitch stage", "job_id", uuidString(id), "stage", stage, "error", err)
		}
	}
	recordStitchJobEvent(ctx, q, id, "stage", value)
}

func recordStitchJobEvent(ctx context.Context, q *db.Queries, id pgtype.UUID, kind, detail string) {
	if q == nil || !id.Valid {
		return
	}
	authorName, authorID := "encoder worker", "worker"
	if err := q.InsertStitchJobEvent(ctx, &db.InsertStitchJobEventParams{JobID: id, Kind: kind, Detail: detail, AuthorKind: "bot", AuthorID: &authorID, AuthorName: &authorName}); err != nil {
		slog.Warn("could not record stitch job event", "job_id", uuidString(id), "kind", kind, "error", err)
	}
}

// watchStitchCancel polls the job status and kills the running ffmpeg when it is
// cancelled or when this worker loses the claim. owner is the locked_by value
// captured after the claim. An empty owner keeps the cancel-only behavior.
func watchStitchCancel(parent context.Context, q *db.Queries, id pgtype.UUID, owner string) (context.Context, context.CancelFunc) {
	killer := &stitchKiller{}
	ctx, cancel := context.WithCancel(parent)
	state := &stitchClaimState{owner: owner, lastTouch: time.Now()}
	ctx = context.WithValue(ctx, stitchClaimStateKey{}, state)
	ctx = context.WithValue(ctx, stitchKillKey{}, killer)
	if q == nil {
		return ctx, cancel
	}
	cancelEvents := registerStitchCancelNotifier(id)
	stop := func() {
		unregisterStitchCancelNotifier(id, cancelEvents)
		killer.stop()
		cancel()
	}
	apply := func(fate stitchLeaseFate) bool {
		switch fate {
		case stitchLeaseCancelled:
			stop()
			return true
		case stitchLeaseLost:
			state.markLost()
			stop()
			return true
		default:
			return false
		}
	}
	if apply(inspectStitchLease(parent, q, id, state)) {
		return ctx, stop
	}
	go func() {
		ticker := time.NewTicker(stitchCancelPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-cancelEvents:
				if apply(inspectStitchLease(parent, q, id, state)) {
					return
				}
			case <-ticker.C:
				if apply(inspectStitchLease(parent, q, id, state)) {
					return
				}
				if apply(touchStitchLease(parent, q, id, state)) {
					return
				}
				if tracker, ok := ctx.Value(stitchStageTrackerKey{}).(*stitchStageTracker); ok {
					now := time.Now()
					tracker.mu.Lock()
					stage := tracker.stage
					due := stage != "" && stage != ExportStageRender && ProgressWriteDue(tracker.lastWrite, now)
					if due {
						tracker.lastWrite = now
					}
					tracker.mu.Unlock()
					if due {
						stageValue := string(stage)
						at := pgtype.Timestamptz{Time: now, Valid: true}
						if err := q.UpdateStitchJobProgress(parent, &db.UpdateStitchJobProgressParams{ID: id, ProgressPct: 0, Stage: &stageValue, LastProgressAt: at}); err != nil {
							slog.Warn("could not persist stitch stage heartbeat", "job_id", uuidString(id), "error", err)
						}
					}
				}
			}
		}
	}()
	return ctx, stop
}

var stitchCancelNotifiers sync.Map // canonical job UUID -> chan struct{}

func registerStitchCancelNotifier(id pgtype.UUID) chan struct{} {
	ch := make(chan struct{}, 1)
	if id.Valid {
		stitchCancelNotifiers.Store(uuidString(id), ch)
	}
	return ch
}

func unregisterStitchCancelNotifier(id pgtype.UUID, ch chan struct{}) {
	if !id.Valid {
		return
	}
	key := uuidString(id)
	if current, ok := stitchCancelNotifiers.Load(key); ok && current == ch {
		stitchCancelNotifiers.Delete(key)
	}
}

func signalStitchCancelNotifier(jobID string) {
	if value, ok := stitchCancelNotifiers.Load(jobID); ok {
		select {
		case value.(chan struct{}) <- struct{}{}:
		default:
		}
	}
}

func stitchJobCancelled(ctx context.Context, q *db.Queries, id pgtype.UUID) bool {
	if q == nil || !id.Valid {
		return false
	}
	row, err := q.GetStitchJobStatus(context.WithoutCancel(ctx), id)
	if err != nil || row == nil {
		return false
	}
	return row.Status == db.ExportStatusCancelled
}

func cancelledStitchResult(ctx context.Context, q *db.Queries, id pgtype.UUID, outputPath, downloadsDir string) error {
	if !stitchJobCancelled(ctx, q, id) {
		return nil
	}
	removeCancelledStitchOutput(ctx, q, id, outputPath, downloadsDir)
	return errStitchCancelled
}

func removeCancelledStitchOutput(ctx context.Context, q *db.Queries, id pgtype.UUID, outputPath, downloadsDir string) {
	removeStitchPartial(outputPath, downloadsDir)
	if q == nil {
		return
	}
	row, err := q.GetStitchJobStatus(context.WithoutCancel(ctx), id)
	if err != nil || row == nil || row.FilePath == "" || row.FilePath == outputPath {
		return
	}
	removeStitchPartial(row.FilePath, downloadsDir)
}

// removeStitchPartial deletes one partial encode. Paths inside the video archive are kept.
func removeStitchPartial(path, downloadsDir string) {
	path = strings.TrimSpace(path)
	if path == "" || stitchPathInArchive(path, downloadsDir) {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	_ = os.Remove(path)
}

func stitchPathInArchive(path, downloadsDir string) bool {
	downloadsDir = strings.TrimSpace(downloadsDir)
	if downloadsDir == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(downloadsDir), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func finishStitchReady(ctx context.Context, q *db.Queries, arg *db.FinishStitchJobReadyParams, downloadsDir string) error {
	if arg == nil {
		return fmt.Errorf("missing stitch finish")
	}
	if st := stitchClaimStateFrom(ctx); st != nil {
		st.markFinishing()
	}
	if lost := lostStitchClaimResult(ctx, q, arg.ID); lost != nil {
		return lost
	}
	if err := cancelledStitchResult(ctx, q, arg.ID, arg.FilePath, downloadsDir); err != nil {
		return err
	}
	if worker, ok := ctx.Value(stitchDatabaseKey{}).(stitchWorkerContext); ok && worker.db != nil {
		if err := finishStitchReadyDeduplicated(ctx, worker.db, arg, worker.exportsDir); err != nil {
			if stop := cancelledStitchResult(ctx, q, arg.ID, arg.FilePath, downloadsDir); stop != nil {
				return stop
			}
			return fmt.Errorf("failed to publish stitch export: %w", err)
		}
		recordStitchJobEvent(ctx, q, arg.ID, "ready", "export completed")
		return cancelledStitchResult(ctx, q, arg.ID, arg.FilePath, downloadsDir)
	}
	owner := stitchOwner(ctx)
	if owner == "" {
		if err := q.FinishStitchJobReady(ctx, arg); err != nil {
			if stop := cancelledStitchResult(ctx, q, arg.ID, arg.FilePath, downloadsDir); stop != nil {
				return stop
			}
			return fmt.Errorf("failed to mark stitch job ready: %w", err)
		}
	} else {
		owned, err := q.FinishStitchJobReadyOwned(ctx, arg, owner)
		if err != nil {
			if stop := cancelledStitchResult(ctx, q, arg.ID, arg.FilePath, downloadsDir); stop != nil {
				return stop
			}
			return fmt.Errorf("failed to mark stitch job ready: %w", err)
		}
		if !owned {
			return errStitchLostClaim
		}
	}
	recordStitchJobEvent(ctx, q, arg.ID, "ready", "export completed")
	return cancelledStitchResult(ctx, q, arg.ID, arg.FilePath, downloadsDir)
}

// finishStitchReadyDeduplicated promotes a finished export and keeps only the
// newest ready export for that project. Older revisions are superseded under
// a per-project lock, then their files are removed when nothing else references them.
func finishStitchReadyDeduplicated(ctx context.Context, dbc *db.DatabaseConnection, arg *db.FinishStitchJobReadyParams, exportsDir string) error {
	var project pgtype.UUID
	var renderKind *string
	if err := func() error {
		v, err := sqlcQueries(dbc).StitchFinishStitchReadyDeduplicatedArgs(ctx, arg.ID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&project, v.ProjectID); err != nil {
			return err
		}
		if err = sqlcAssign(&renderKind, v.RenderKind); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return err
	}
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	exportKind := renderKind == nil || *renderKind == "" || *renderKind == "export"
	if exportKind {
		lockKey := fmt.Sprintf("stitch-export-project:%x", project.Bytes)
		if _, err = sqlcQueries(tx).StitchFinishStitchReadyDeduplicated2Args(ctx, lockKey); err != nil {
			return err
		}
	}
	q := db.New(tx)
	owner := stitchOwner(ctx)
	if owner == "" {
		if err := q.FinishStitchJobReady(ctx, arg); err != nil {
			return err
		}
	} else {
		owned, err := q.FinishStitchJobReadyOwned(ctx, arg, owner)
		if err != nil {
			return err
		}
		if !owned {
			return errStitchLostClaim
		}
	}
	if exportKind {
		winner, err := supersedeOlderExportRevisions(ctx, tx, project)
		if err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		// Supersession is durable before any unlink. Cleanup is idempotent: if
		// the marker write fails after removal, the next maintenance pass sees
		// the missing file and records completion.
		if err := cleanupSupersededExportFiles(ctx, dbc, project, winner, exportsDir); err != nil {
			slog.Warn("superseded stitch cleanup deferred", "project_id", project.String(), "error", err)
		}
		return nil
	}
	return tx.Commit(ctx)
}

// supersedeOlderExportRevisions marks every ready export of the project except
// the newest revision. The caller holds the per-project advisory lock.
func supersedeOlderExportRevisions(ctx context.Context, tx pgx.Tx, project pgtype.UUID) (pgtype.UUID, error) {
	var winner pgtype.UUID
	if err := func() error {
		v, err := sqlcQueries(tx).StitchFinishStitchReadyDeduplicated3Args(ctx, project)
		if err != nil {
			return err
		}
		return sqlcAssign(&winner, v)
	}(); err != nil {
		return pgtype.UUID{}, err
	}
	if err := sqlcQueries(tx).StitchFinishStitchReadyDeduplicated4Args(ctx, project, winner); err != nil {
		return pgtype.UUID{}, err
	}
	return winner, nil
}

func cleanupSupersededExportFiles(ctx context.Context, dbc *db.DatabaseConnection, project, winner pgtype.UUID, exportsDir string) error {
	rows, err := sqlcQueries(dbc).StitchCleanupSupersededExportFilesArgs(ctx, project, winner)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := cleanupOneSupersededExport(ctx, dbc, row.ID, exportsDir); err != nil {
			return err
		}
	}
	return nil
}

// backfillLegacyStitchSettings hashes only legacy rows with complete stored options;
// ambiguous rows receive an explicit reason and stay out of deduplication.
func backfillLegacyStitchSettings(ctx context.Context, dbc *db.DatabaseConnection) {
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		slog.Warn("could not start legacy stitch settings backfill", "error", err)
		return
	}
	defer tx.Rollback(ctx)
	rows, err := sqlcQueries(tx).StitchBackfillLegacyStitchSettings(ctx)
	if err != nil {
		slog.Warn("could not list legacy stitch exports for settings backfill", "error", err)
		return
	}
	type oldExport struct {
		id      pgtype.UUID
		project pgtype.UUID
		options []byte
	}
	var batch []oldExport
	for _, sqlcRow := range rows {
		var item oldExport
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&item.id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.project, sqlcRow.ProjectID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.options, sqlcRow.RenderOptions); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Warn("could not scan legacy stitch settings", "error", err)
			return
		}
		batch = append(batch, item)
	}
	if err != nil {
		slog.Warn("could not read legacy stitch settings", "error", err)
		return
	}
	type settingsGroup struct {
		project pgtype.UUID
		hash    string
	}
	knownHashes := make(map[string]string, len(batch))
	groupSet := make(map[string]settingsGroup)
	for _, item := range batch {
		var fields map[string]json.RawMessage
		var options stitch.RenderOptions
		known := json.Valid(item.options) && json.Unmarshal(item.options, &fields) == nil
		for _, name := range []string{"format", "quality", "caption_mode", "scope", "start_us", "end_us", "frame_time_us", "word_highlight"} {
			if _, ok := fields[name]; !ok {
				known = false
			}
		}
		if known {
			known = json.Unmarshal(item.options, &options) == nil && options.Format != "" && options.Quality != "" && options.Scope != "" && options.CaptionMode != ""
		}
		if !known {
			continue
		}
		hash := stitch.OutputSettingsHash(options)
		knownHashes[item.id.String()] = hash
		key := fmt.Sprintf("%x:%s", item.project.Bytes, hash)
		groupSet[key] = settingsGroup{project: item.project, hash: hash}
	}
	// Match the publisher's lock-before-row ordering so backfill and a newly
	// completed export cannot select competing winners for the same settings.
	groupKeys := make([]string, 0, len(groupSet))
	for key := range groupSet {
		groupKeys = append(groupKeys, key)
	}
	sort.Strings(groupKeys)
	for _, key := range groupKeys {
		if _, err := sqlcQueries(tx).StitchBackfillLegacyStitchSettings2Args(ctx, key); err != nil {
			slog.Warn("could not lock legacy stitch settings group", "error", err)
			return
		}
	}
	orderedIDs := append([]oldExport(nil), batch...)
	sort.Slice(orderedIDs, func(i, j int) bool { return orderedIDs[i].id.String() < orderedIDs[j].id.String() })
	for _, item := range orderedIDs {
		var locked pgtype.UUID
		if err := func() error {
			v, err := sqlcQueries(tx).StitchBackfillLegacyStitchSettings3Args(ctx, item.id)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&locked, v); err != nil {
				return err
			}
			return nil
		}(); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("could not lock legacy stitch export", "id", item.id.String(), "error", err)
			return
		}
	}
	for _, item := range batch {
		hash, known := knownHashes[item.id.String()]
		if !known {
			if err := sqlcQueries(tx).StitchBackfillLegacyStitchSettings4Args(ctx, item.id); err != nil {
				slog.Warn("could not record legacy stitch retention reason", "id", item.id.String(), "error", err)
				return
			}
			continue
		}
		if err := sqlcQueries(tx).StitchBackfillLegacyStitchSettings5Args(ctx, item.id, hash); err != nil {
			slog.Warn("could not backfill legacy stitch settings hash", "id", item.id.String(), "error", err)
			return
		}
	}
	groups := make([]settingsGroup, 0, len(groupKeys))
	for _, key := range groupKeys {
		groups = append(groups, groupSet[key])
	}
	for _, group := range groups {
		if err := sqlcQueries(tx).StitchBackfillLegacyStitchSettings6Args(ctx, group.project, group.hash); err != nil {
			slog.Warn("could not deduplicate backfilled stitch settings", "error", err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Warn("could not commit legacy stitch settings backfill", "error", err)
	}
}

func cleanupOneSupersededExport(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, exportsDir string) error {
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := sqlcQueries(tx).StitchCleanupOneSupersededExportArgs(ctx, id); err != nil {
		return err
	}
	var currentPath, reason, posterPath string
	var eligible bool
	if err := func() error {
		v, err := sqlcQueries(tx).StitchCleanupOneSupersededExport2Args(ctx, id)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&currentPath, v.FilePath); err != nil {
			return err
		}
		if err = sqlcAssign(&reason, v.RetentionReason); err != nil {
			return err
		}
		if err = sqlcAssign(&eligible, v.Column3); err != nil {
			return err
		}
		if err = sqlcAssign(&posterPath, v.PosterPath); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return err
	}
	if !eligible || currentPath == "" || stitch.KeepsFinishedCensorExport(reason) || strings.HasPrefix(reason, "YouTube unavailable;") {
		return tx.Commit(ctx)
	}
	var referenced bool
	if err := func() error {
		v, err := sqlcQueries(tx).StitchCleanupOneSupersededExport3Args(ctx, id, currentPath)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&referenced, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return err
	}
	if referenced {
		err = sqlcQueries(tx).StitchCleanupOneSupersededExport4Args(ctx, id)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if !safeDerivedExportPath(exportsDir, currentPath) {
		err = sqlcQueries(tx).StitchCleanupOneSupersededExport5Args(ctx, id)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if err := os.Remove(currentPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		updateErr := sqlcQueries(tx).StitchCleanupOneSupersededExport6Args(ctx, id, "superseded; cleanup will retry after remove failed: "+err.Error())
		if updateErr != nil {
			return updateErr
		}
		return tx.Commit(ctx)
	}
	removeRetiredExportSidecars(exportsDir, id, currentPath, posterPath)
	if err := sqlcQueries(tx).StitchCleanupOneSupersededExport7Args(ctx, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func removeRetiredExportSidecars(exportsDir string, id pgtype.UUID, mediaPath, posterPath string) {
	paths := []string{posterPath, posterPathForExport(exportsDir, id)}
	if ext := filepath.Ext(mediaPath); ext != "" {
		paths = append(paths, strings.TrimSuffix(mediaPath, ext)+".youtube.json")
	}
	seen := map[string]struct{}{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || path == mediaPath {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		if !safeDerivedExportPath(exportsDir, path) {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("retired export sidecar remove failed", "path", path, "error", err)
		}
	}
}

func retrySupersededExportCleanupLoop(ctx context.Context, dbc *db.DatabaseConnection, exportsDir string) {
	retireAndCleanSupersededExports(ctx, dbc, exportsDir)
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			retireAndCleanSupersededExports(ctx, dbc, exportsDir)
		}
	}
}

func retireAndCleanSupersededExports(ctx context.Context, dbc *db.DatabaseConnection, exportsDir string) {
	backfillLegacyStitchSettings(ctx, dbc)
	// Newly retired projects already clean their own files. Retry older
	// failures once, independently of the number of retirement batches.
	cleanupPendingSupersededExports(ctx, dbc, exportsDir)
	for i := 0; i < 40 && ctx.Err() == nil; i++ {
		if retireOlderExportRevisions(ctx, dbc, exportsDir) == 0 {
			return
		}
	}
}

func retireOlderExportRevisions(ctx context.Context, dbc *db.DatabaseConnection, exportsDir string) int {
	projects, err := sqlcQueries(dbc).StitchListProjectsWithOlderExports(ctx)
	if err != nil {
		slog.Warn("failed to list projects with older export revisions", "error", err)
		return 0
	}
	retired := 0
	for _, project := range projects {
		if ctx.Err() != nil {
			return retired
		}
		// Deleted projects leave ready exports with a null project_id. Those
		// rows group together, and project_id = NULL matches nothing.
		if !project.Valid {
			continue
		}
		n, err := retireOneProjectExportRevisions(ctx, dbc, project, exportsDir)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			slog.Warn("failed to retire older export revisions", "project_id", project.String(), "error", err)
			continue
		}
		retired += n
	}
	return retired
}

func retireOneProjectExportRevisions(ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID, exportsDir string) (int, error) {
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	lockKey := fmt.Sprintf("stitch-export-project:%x", project.Bytes)
	if _, err = sqlcQueries(tx).StitchFinishStitchReadyDeduplicated2Args(ctx, lockKey); err != nil {
		return 0, err
	}
	winner, err := supersedeOlderExportRevisions(ctx, tx, project)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	if err := cleanupSupersededExportFiles(ctx, dbc, project, winner, exportsDir); err != nil {
		return 0, err
	}
	return 1, nil
}

func cleanupPendingSupersededExports(ctx context.Context, dbc *db.DatabaseConnection, exportsDir string) {
	ids, err := sqlcQueries(dbc).StitchRetrySupersededExportCleanupLoop(ctx)
	if err != nil {
		slog.Warn("failed to list superseded exports for cleanup", "error", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if err := cleanupOneSupersededExport(ctx, dbc, id, exportsDir); err != nil {
			slog.Warn("superseded export cleanup retry failed", "export_id", id.String(), "error", err)
		}
	}
}

func safeDerivedExportPath(root, path string) bool {
	root = strings.TrimSpace(root)
	path = strings.TrimSpace(path)
	if root == "" || path == "" {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil || filepath.Clean(resolvedRoot) != filepath.Clean(absRoot) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(absRoot), filepath.Clean(absPath))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	info, err := os.Lstat(absPath)
	if errors.Is(err, os.ErrNotExist) {
		parent, parentErr := filepath.EvalSymlinks(filepath.Dir(absPath))
		return parentErr == nil && filepath.Clean(parent) == filepath.Clean(filepath.Dir(absPath))
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	resolvedPath, err := filepath.EvalSymlinks(absPath)
	return err == nil && filepath.Clean(resolvedPath) == filepath.Clean(absPath)
}

func isStitchCancel(err error) bool {
	return errors.Is(err, errStitchCancelled)
}

// resolveExportFile looks up a completed stitch export job and returns its file path and duration.
func resolveExportFile(ctx context.Context, q *db.Queries, kind string, exportJobID string, rawDuration, startTs, endTs float64) (string, time.Duration, error) {
	if exportJobID == "" {
		return "", 0, fmt.Errorf("%s segment missing export_job_id", kind)
	}

	var u pgtype.UUID
	if err := u.Scan(exportJobID); err != nil {
		return "", 0, fmt.Errorf("invalid export_job_id %q: %w", exportJobID, err)
	}

	var filePath string
	var status db.ExportStatus
	var durSec *float64
	var superseded bool

	switch kind {
	case "stitch":
		job, err := q.GetStitchExportFile(ctx, u)
		if err != nil {
			return "", 0, fmt.Errorf("stitch job %q not found: %w", exportJobID, err)
		}
		filePath, status, durSec, superseded = job.FilePath, job.Status, job.DurationSeconds, job.Superseded
	default:
		return "", 0, fmt.Errorf("unknown export kind %q", kind)
	}

	if status != db.ExportStatusReady {
		return "", 0, fmt.Errorf("%s job %q is not ready (status: %s)", kind, exportJobID, status)
	}
	if superseded && strings.TrimSpace(filePath) == "" {
		return "", 0, fmt.Errorf("stitch export %q was superseded and its file was retired", exportJobID)
	}
	if _, err := os.Stat(filePath); err != nil {
		return "", 0, fmt.Errorf("%s export file missing: %s", kind, filePath)
	}

	dur := time.Duration(rawDuration * float64(time.Second))
	if endTs > startTs {
		dur = time.Duration((endTs - startTs) * float64(time.Second))
	}
	if dur <= 0 && durSec != nil && *durSec > 0 {
		dur = time.Duration(*durSec * float64(time.Second))
	}
	if dur <= 0 {
		info, err := ffmpeg.Probe(ctx, filePath)
		if err != nil {
			return "", 0, fmt.Errorf("failed to probe %s export: %w", kind, err)
		}
		dur = time.Duration(info.Duration * float64(time.Second))
	}

	return filePath, dur, nil
}

// appendExpanded emits one ffmpeg segment per layout keyframe.
// The incoming transition is already recorded. Extra pieces are hard cuts.
// Censor and burned captions use each piece's own start and duration.
func appendExpanded(ctx context.Context, segments []ffmpeg.Segment, transitions []*ffmpeg.Transition, canvasWidth, canvasHeight int, base ffmpeg.Segment, layout *ffmpeg.Layout, censor *censorJob, videoID string, burn bool, font, videoDir string, segmentOutputOffsets ...time.Duration) ([]ffmpeg.Segment, []*ffmpeg.Transition, error) {
	var err error
	layout, err = resolveCamTopPIP(ctx, base.Input, canvasWidth, canvasHeight, layout)
	if err != nil {
		return nil, nil, err
	}
	var mask func(string) string
	if censor != nil {
		mask = censor.maskFn()
	}
	pieces := layoutPieces(base, layout)
	if base.AudioSplit && len(pieces) > 1 {
		for i := 1; i < len(pieces); i++ {
			pieces[i].HasAudio = false
			pieces[i].AudioSplit = false
			pieces[i].AudioStart = 0
			pieces[i].AudioDuration = 0
			pieces[i].AudioAt = 0
			pieces[i].AudioFilters = nil
			pieces[i].ManualSpans = nil
			pieces[i].CensorBed = ""
			pieces[i].CensorControl = ""
			pieces[i].CensorEnable = ""
			pieces[i].CensorGraph = ""
			pieces[i].CensorGraphOutput = ""
		}
	}
	var segmentOutputStart time.Duration
	if len(segmentOutputOffsets) > 0 {
		segmentOutputStart = segmentOutputOffsets[0]
	}
	for i := range pieces {
		pieces[i].VideoFilters = appendBurnCaptions(pieces[i].VideoFilters, burn, font, videoDir, videoID, pieces[i].Start, pieces[i].Duration, mask)
		segments = append(segments, pieces[i])
		if i > 0 {
			transitions = append(transitions, nil)
		}
		if censor == nil {
			continue
		}
		pieceOutputOffset := segmentOutputStart + pieces[i].Start - base.Start
		censorStart, censorDur := pieces[i].Start, pieces[i].Duration
		if pieces[i].AudioSplit && pieces[i].AudioDuration > 0 {
			censorStart = pieces[i].AudioStart
			censorDur = pieces[i].AudioDuration
			pieceOutputOffset = max(0, pieces[i].AudioAt)
		}
		if err := censor.apply(ctx, &segments[len(segments)-1], videoID, censorStart, censorDur, pieceOutputOffset); err != nil {
			return nil, nil, err
		}
	}
	return segments, transitions, nil
}

// segmentOutputStart maps a segment's local time to the concatenated export timeline.
func segmentOutputStart(total time.Duration, incoming *ffmpeg.Transition, timelineStartUS int64) time.Duration {
	if timelineStartUS > 0 {
		return time.Duration(timelineStartUS) * time.Microsecond
	}
	if incoming != nil {
		total -= incoming.Duration
	}
	return total
}

func segmentPlaybackSpeed(raw stitchSegmentJSON) float64 {
	speed := float64(raw.Speed)
	if speed == 0 || speed == 1 {
		return 0
	}
	return speed
}

func applySegmentAudio(dst *ffmpeg.Segment, raw stitchSegmentJSON) {
	if dst == nil {
		return
	}
	if raw.AudioSplit && raw.AudioEndTs > raw.AudioStartTs {
		dst.AudioSplit = true
		dst.AudioStart = time.Duration(float64(raw.AudioStartTs) * float64(time.Second))
		dst.AudioDuration = time.Duration(float64(raw.AudioEndTs-raw.AudioStartTs) * float64(time.Second))
		dst.AudioAt = time.Duration(raw.AudioAtUS) * time.Microsecond
	}
	if len(raw.ManualCensorSpans) > 0 {
		dst.ManualSpans = append([]censor.Span(nil), raw.ManualCensorSpans...)
	}
}

func applyProxyClipCensor(segments []ffmpeg.Segment, first int, sample string, spans []censor.Span, sourceStart float64) error {
	for i := first; i < len(segments); i++ {
		seg := &segments[i]
		if seg.Type != ffmpeg.SegmentClip || seg.Duration <= 0 {
			continue
		}
		if !seg.HasAudio {
			continue
		}
		start, duration := seg.Start, seg.Duration
		if seg.AudioSplit && seg.AudioDuration > 0 {
			start, duration = seg.AudioStart, seg.AudioDuration
		}
		offset := start.Seconds() - sourceStart
		segEnd := offset + duration.Seconds()
		var local []censor.Span
		for _, span := range spans {
			a, b := max(span.Start, offset), min(span.End, segEnd)
			if b > a {
				local = append(local, censor.Span{Start: a - offset, End: b - offset})
			}
		}
		if len(local) == 0 {
			continue
		}
		prefix := fmt.Sprintf("proxyc%d_", i)
		graph, err := censor.BedGraphWithPrefix(sample, local, duration.Seconds(), prefix)
		if err != nil {
			return err
		}
		seg.CensorGraph = graph
		seg.CensorGraphOutput = prefix + "bed"
		seg.CensorEnable = censor.SilenceFilter(local)
	}
	return nil
}

func appendBurnCaptions(videoFilters []string, enabled bool, family, videoDir, videoID string, start, dur time.Duration, mask func(string) string) []string {
	if !enabled || videoID == "" || dur <= 0 {
		return videoFilters
	}
	f, err := ffmpeg.BurnCaptionsFilter(videoDir, videoID, start.Seconds(), dur.Seconds(), family, mask)
	if err != nil {
		slog.Warn("stitch burn captions skipped", "video_id", videoID, "error", err)
		return videoFilters
	}
	if f == "" {
		return videoFilters
	}
	return append(videoFilters, f)
}

func resolveTitleAudio(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if p := audiobeds.File(id); p != "" {
		return p
	}
	return ""
}

// exportFreeMemory reports free bytes. False means the host did not say;
// a configured limit then refuses the claim.
var exportFreeMemory = readExportFreeMemory

type exportClaimGate struct {
	Paused           bool
	Concurrency      int
	Processing       int
	Index            int
	MemoryLimitBytes uint64
	FreeBytes        uint64
	FreeKnown        bool
}

// stitchSlotCount is how many stitch goroutines may leave the park.
// A set export-queue concurrency wins over a lower encoder-worker setting,
// because that concurrency is the Worker limit on the Exports page.
// Zero concurrency is automatic and keeps the encoder cap.
func stitchSlotCount(encoderWorkers, queueConcurrency int) int {
	if encoderWorkers < 1 {
		encoderWorkers = 1
	}
	if queueConcurrency > encoderWorkers {
		return queueConcurrency
	}
	return encoderWorkers
}

func awaitStitchSlot(ctx context.Context, dbc *db.DatabaseConnection, index int) bool {
	for {
		slots := stitchSlotCount(runtimecfg.Int(ctx, "processing.encoder_workers"), exportQueueConcurrency(ctx, dbc))
		if index < slots {
			return ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
}

var exportConcCache struct {
	mu    sync.Mutex
	at    time.Time
	value int
	ok    bool
}

func exportQueueConcurrency(ctx context.Context, dbc *db.DatabaseConnection) int {
	exportConcCache.mu.Lock()
	if exportConcCache.ok && time.Since(exportConcCache.at) < time.Second {
		n := exportConcCache.value
		exportConcCache.mu.Unlock()
		return n
	}
	exportConcCache.mu.Unlock()
	if dbc == nil || dbc.Pool == nil {
		return 0
	}
	concurrency, err := dbc.Queries(ctx).GetExportQueueConcurrency(ctx)
	if err != nil {
		return 0
	}
	exportConcCache.mu.Lock()
	exportConcCache.at = time.Now()
	exportConcCache.value = int(concurrency)
	exportConcCache.ok = true
	exportConcCache.mu.Unlock()
	return int(concurrency)
}

// One memory-gated claim at a time. Idle workers otherwise read the same
// free-memory snapshot and all start, which drives the host into swap.
var exportAdmitTurn struct {
	mu   sync.Mutex
	next time.Time
}

func takeExportAdmitTurn(now time.Time) bool {
	exportAdmitTurn.mu.Lock()
	defer exportAdmitTurn.mu.Unlock()
	if now.Before(exportAdmitTurn.next) {
		return false
	}
	exportAdmitTurn.next = now.Add(3 * time.Second)
	return true
}

// stitchExportClaimAllowed is the pre-claim gate. Cancelled rows are not
// selected here; FindAndLockPendingStitchJob still refuses them.
func stitchExportClaimAllowed(g exportClaimGate) bool {
	if g.Paused {
		return false
	}
	if g.Concurrency > 0 && (g.Index >= g.Concurrency || g.Processing >= g.Concurrency) {
		return false
	}
	if g.MemoryLimitBytes > 0 && (!g.FreeKnown || g.FreeBytes < g.MemoryLimitBytes) {
		return false
	}
	return true
}

func stitchExportMayClaim(ctx context.Context, dbc *db.DatabaseConnection, index int) bool {
	gate := exportClaimGate{Index: index}
	if dbc != nil && dbc.Pool != nil {
		var paused bool
		var concurrency int
		var memoryLimit int64
		var processing int
		err := func() error {
			v, err := sqlcQueries(dbc).ExportQueueGate(ctx)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&paused, v.Paused); err != nil {
				return err
			}
			if err = sqlcAssign(&concurrency, v.Concurrency); err != nil {
				return err
			}
			if err = sqlcAssign(&memoryLimit, v.MemoryLimitBytes); err != nil {
				return err
			}
			if err = sqlcAssign(&processing, v.Column4); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "export_queue_control") {
				return stitchExportClaimAllowed(gate)
			}
			slog.Warn("export queue control unread", "error", err)
			return false
		}
		gate.Paused = paused
		gate.Concurrency = concurrency
		gate.Processing = processing
		if memoryLimit > 0 {
			gate.MemoryLimitBytes = uint64(memoryLimit)
		}
	}
	if gate.MemoryLimitBytes > 0 {
		free, ok := exportFreeMemory()
		gate.FreeBytes = free
		gate.FreeKnown = ok
	}
	if !stitchExportClaimAllowed(gate) {
		return false
	}
	if gate.MemoryLimitBytes > 0 && !takeExportAdmitTurn(time.Now()) {
		return false
	}
	return true
}

// stitchClaimJob is one queued export in claim order.
// Priority 0 is the most urgent. Duration 0 means the render length is unknown.
type stitchClaimJob struct {
	ID       string
	Kind     string
	Priority int
	Created  time.Time
	Width    int
	Height   int
	Aspect   string
	Duration time.Duration
}

// stitchJobIsShort is portrait, 9:16, or a known render under 60s.
func stitchJobIsShort(j stitchClaimJob) bool {
	if j.Width > 0 && j.Height > j.Width {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(j.Aspect)) {
	case "9:16", "9/16":
		return true
	}
	if j.Width > 0 && j.Height > 0 && math.Abs(float64(j.Height)/float64(j.Width)-(16.0/9.0)) <= 0.05 {
		return true
	}
	return j.Duration > 0 && j.Duration < 60*time.Second
}

// orderStitchClaims matches FindAndLockPendingStitchJob: lower priority,
// exports ahead of interactive renders, shorts ahead of long renders, then
// oldest created_at.
func orderStitchClaims(jobs []stitchClaimJob) []stitchClaimJob {
	out := append([]stitchClaimJob(nil), jobs...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		ei, ej := stitchJobIsExport(out[i]), stitchJobIsExport(out[j])
		if ei != ej {
			return ei
		}
		si, sj := stitchJobIsShort(out[i]), stitchJobIsShort(out[j])
		if si != sj {
			return si
		}
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.Before(out[j].Created)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func stitchJobIsExport(j stitchClaimJob) bool {
	return j.Kind == "" || j.Kind == "export"
}

// scalePreviewTitleFonts shrinks title-card type with the preview canvas.
// A zero size uses the 1080p default of 96 before scaling.
func scalePreviewTitleFonts(segments []ffmpeg.Segment, fromH, toH int) []ffmpeg.Segment {
	if fromH <= 0 || toH <= 0 || toH >= fromH {
		return segments
	}
	scale := float64(toH) / float64(fromH)
	for i := range segments {
		if segments[i].Type != ffmpeg.SegmentTitle {
			continue
		}
		size := segments[i].FontSize
		if size <= 0 {
			size = 96
		}
		scaled := int(math.Round(float64(size) * scale))
		if scaled < 12 {
			scaled = 12
		}
		segments[i].FontSize = scaled
	}
	return segments
}

func readExportFreeMemory() (uint64, bool) {
	var available, total uint64
	var haveAvail, haveTotal bool
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			n, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				continue
			}
			switch fields[0] {
			case "MemAvailable:":
				available = n << 10
				haveAvail = true
			case "MemTotal:":
				total = n << 10
				haveTotal = true
			}
		}
	}
	limit, haveLimit := readCgroupNumber("/sys/fs/cgroup/memory.max", false)
	used, haveUsed := readCgroupNumber("/sys/fs/cgroup/memory.current", true)
	if !haveLimit {
		limit, haveLimit = readCgroupNumber("/sys/fs/cgroup/memory/memory.limit_in_bytes", false)
		used, haveUsed = readCgroupNumber("/sys/fs/cgroup/memory/memory.usage_in_bytes", true)
	}
	if haveLimit && haveUsed && (!haveTotal || limit < total) {
		free := uint64(0)
		if used < limit {
			free = limit - used
		}
		if !haveAvail || free < available {
			available = free
			haveAvail = true
		}
	}
	return available, haveAvail
}

func readCgroupNumber(path string, allowZero bool) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	s := strings.TrimSpace(string(b))
	if s == "" || s == "max" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n > 1<<62 || (n == 0 && !allowZero) {
		return 0, false
	}
	return n, true
}
