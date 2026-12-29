package download

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	liveSliceSeconds   = 30
	liveCatchupSeconds = 4 * liveSliceSeconds
	liveSliceInterval  = 5 * time.Second
	liveProbeTimeout   = 5 * time.Second
	// LiveSlicePriority is hotter than a captions click (10) and background ASR (160).
	LiveSlicePriority int32 = 5
)

type liveSliceCursor struct {
	QueuedUntil float64 `json:"queued_until"`
	EdgeStart   float64 `json:"edge_start,omitempty"`
	EdgeEnd     float64 `json:"edge_end,omitempty"`
}

// During a backlog keep two non-overlapping intervals: [0,QueuedUntil)
// and [EdgeStart,EdgeEnd). Give newly complete windows first claim on ASR,
// and use intervening ticks for the gap. Persist only after enqueue.
func (c liveSliceCursor) next(through float64) (start, end float64, priority int32, next liveSliceCursor, ok bool) {
	next = c
	if through <= 0 || math.IsNaN(through) || math.IsInf(through, 0) {
		return
	}
	if c.EdgeEnd == 0 && through-c.QueuedUntil >= 2*liveCatchupSeconds {
		next.EdgeStart = math.Floor(through/liveSliceSeconds)*liveSliceSeconds - liveSliceSeconds
		next.EdgeEnd = next.EdgeStart
	}
	priority = LiveSlicePriority
	if next.EdgeEnd > 0 {
		if through >= next.EdgeEnd+liveSliceSeconds {
			start, end, ok = nextLiveSlice(through, next.EdgeEnd)
			next.EdgeEnd = end
			return
		}
		through = min(through, next.EdgeStart)
		priority++
	}
	start, end, ok = nextLiveSlice(through, next.QueuedUntil)
	if !ok {
		return
	}
	next.QueuedUntil = end
	if end == next.EdgeStart {
		next = liveSliceCursor{QueuedUntil: next.EdgeEnd}
	}
	return
}

// nextLiveSlice keeps a 30s cadence near the edge. After a long DVR
// backfill, group four windows per job to amortize ASR and context work.
// playable_through is already the safe prefix, so the live edge is not subtracted again.
// A prefix that has not grown a full window past the cursor returns ok false.
func nextLiveSlice(playableThrough, queuedUntil float64) (start, end float64, ok bool) {
	if playableThrough <= 0 || queuedUntil < 0 || math.IsNaN(playableThrough) || math.IsInf(playableThrough, 0) {
		return 0, 0, false
	}
	if playableThrough >= queuedUntil+liveCatchupSeconds {
		return queuedUntil, queuedUntil + liveCatchupSeconds, true
	}
	if playableThrough < queuedUntil+liveSliceSeconds {
		return 0, 0, false
	}
	return queuedUntil, queuedUntil + liveSliceSeconds, true
}

func liveSliceRequestKey(start, end float64) string {
	key := "live:" + strconv.FormatFloat(start, 'f', -1, 64)
	// Keep the existing 30s identities. A retry after a cursor write
	// failure must never reuse a shorter job and skip the difference.
	if end-start != liveSliceSeconds {
		key += ":" + strconv.FormatFloat(end, 'f', -1, 64)
	}
	return key
}

func liveSliceTranscribeJob(videoID string, start, end float64) plugin.Job {
	s, e := start, end
	return plugin.Job{
		VideoID:    videoID,
		Kind:       plugin.KindTranscribe,
		Priority:   LiveSlicePriority,
		RequestKey: liveSliceRequestKey(start, end),
		RangeStart: &s,
		RangeEnd:   &e,
	}
}

// liveProbePath is the file to ffprobe. A finished capture wins. A .part file
// is only a probe source and is never used as videos.video_path.
func liveProbePath(cands []captureFile) (string, bool) {
	var best, bestPart *captureFile
	for i := range cands {
		c := &cands[i]
		if c.part {
			if bestPart == nil || c.size > bestPart.size {
				bestPart = c
			}
			continue
		}
		if best == nil || c.size > best.size {
			best = c
		}
	}
	if best != nil {
		return best.path, true
	}
	if bestPart != nil {
		return bestPart.path, true
	}
	return "", false
}

func liveSliceStatePath(dir string) string {
	return filepath.Join(dir, "live-slices.json")
}

func readLiveSliceCursor(dir string) float64 {
	return readLiveState(dir).QueuedUntil
}

func readLiveState(dir string) liveSliceCursor {
	raw, err := os.ReadFile(liveSliceStatePath(dir))
	if err != nil {
		return liveSliceCursor{}
	}
	var cur liveSliceCursor
	if json.Unmarshal(raw, &cur) != nil || cur.QueuedUntil < 0 || cur.EdgeEnd < cur.EdgeStart ||
		(cur.EdgeEnd != 0 && cur.EdgeStart <= cur.QueuedUntil) {
		return liveSliceCursor{}
	}
	return cur
}

func writeLiveSliceCursor(dir string, until float64) error {
	return writeLiveState(dir, liveSliceCursor{QueuedUntil: until})
}

func writeLiveState(dir string, state liveSliceCursor) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := liveSliceStatePath(dir) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, liveSliceStatePath(dir))
}

// watchGrowingDownload publishes playable_through and queues transcription
// windows for any open download ffmpeg can read, live or VOD.
// It stops when ctx is cancelled, which the download path does when yt-dlp returns.
func watchGrowingDownload(ctx context.Context, q *db.Queries, job *db.DownloadJob, destDir, cacheRoot string) {
	if job == nil {
		return
	}
	ticker := time.NewTicker(liveSliceInterval)
	defer ticker.Stop()
	var slot remuxSlot
	var dvr livedvr.Publisher
	var lastPublished float64
	type publishResult struct {
		through float64
		ok      bool
		err     error
		videoID pgtype.UUID
	}
	var completed <-chan publishResult
	var pendingDone <-chan struct{}
	var cancelPending context.CancelFunc
	for {
		select {
		case <-ctx.Done():
			if cancelPending != nil {
				cancelPending()
				<-pendingDone
				select {
				case result := <-completed:
					if result.videoID.Valid {
						job.VideoID = result.videoID
					}
				default:
				}
			}
			return
		case result := <-completed:
			completed = nil
			if cancelPending != nil {
				cancelPending()
				cancelPending = nil
			}
			if result.videoID.Valid {
				job.VideoID = result.videoID
			}
			if result.err != nil && ctx.Err() == nil {
				slog.Warn("playable prefix", "job_id", uuidString(job.ID), "error", result.err)
			}
			if result.ok && result.through > lastPublished {
				lastPublished = result.through
				seconds := int(lastPublished)
				if err := q.InsertYtdlpLog(ctx, &db.InsertYtdlpLogParams{
					JobID: job.ID, Stream: db.LogStreamStdout,
					Message: fmt.Sprintf("[rewind] Playable through %02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60),
				}); err != nil && ctx.Err() == nil {
					slog.Warn("log playable duration", "job_id", uuidString(job.ID), "error", err)
				}
			}
		case <-ticker.C:
			if completed == nil {
				publishCtx, cancel := context.WithCancel(ctx)
				cancelPending = cancel
				ch := make(chan publishResult, 1)
				done := make(chan struct{})
				completed, pendingDone = ch, done
				jobCopy := *job
				previous := lastPublished
				go func() {
					defer close(done)
					through, ok, err := publishLiveMedia(publishCtx, q, &jobCopy, destDir, cacheRoot, &dvr, &slot, previous)
					ch <- publishResult{through: through, ok: ok, err: err, videoID: jobCopy.VideoID}
				}()
			}
			// Queue windows from the last committed prefix independently; remux
			// work and semaphore waits never block this scheduling cadence.
			if lastPublished <= 0 || ctx.Err() != nil {
				continue
			}
			if err := tickLiveSlices(ctx, q, job, destDir, lastPublished); err != nil && ctx.Err() == nil {
				slog.Warn("live slice", "job_id", uuidString(job.ID), "error", err)
			}
		}
	}
}

// A replay writes its final receipt in recording/, but the ASR checkpoint
// and the identity of the published preview belong to the original job.
func publishDVRFinal(ctx context.Context, q *db.Queries, job *db.DownloadJob, dir, cacheRoot string) (err error) {
	id, jid := uuidString(job.VideoID), uuidString(job.ID)
	ctx, end := observability.Start(ctx, "dvr.tail.publish", attribute.String("video.id", id), attribute.String("job.id", jid))
	defer func() { end(err) }()
	base, err := plugin.VideoDir(id)
	if err != nil {
		return err
	}
	path := filepath.Join(base, livedvr.Name(id, jid))
	var publisher livedvr.Publisher
	result, err := publisher.Update(ctx, dir, cacheRoot, path)
	if err != nil || !result.Supported {
		return err
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("dvr.fragments", result.Fragments), attribute.Float64("dvr.through_s", result.Through))
	if err = q.SetVideoPlayable(ctx, &db.SetVideoPlayableParams{ID: job.VideoID, Through: result.Through, Path: path}); err != nil {
		return err
	}
	if filepath.Base(dir) == "recording" {
		dir = filepath.Dir(dir)
	}
	cursor := readLiveState(dir)
	start := max(cursor.QueuedUntil, cursor.EdgeEnd)
	// Longer gaps are reconciled by archive ASR. Do not start a whole-file
	// live transcription when no trustworthy cursor exists.
	if start <= 0 || result.Through <= start || result.Through-start > liveCatchupSeconds || runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Float64("dvr.start_s", start), attribute.Float64("dvr.end_s", result.Through))
	return enqueueLiveSlice(ctx, q, id, start, result.Through, LiveSlicePriority)
}

// A receipt describes a contiguous, verified HLS output. Preserve the
// existing player until its replacement covers at least as much media.
func publishLiveMedia(ctx context.Context, q *db.Queries, job *db.DownloadJob, dir, cacheRoot string, dvr *livedvr.Publisher, slot *remuxSlot, previous float64) (float64, bool, error) {
	if _, err := os.Stat(filepath.Join(dir, "rewind-segment-capture.receipt")); err == nil && cacheRoot != "" {
		id, err := liveSliceVideoID(ctx, q, job, dir)
		if err != nil || id == "" {
			return 0, false, err
		}
		base, err := plugin.VideoDir(id)
		if err != nil {
			return 0, false, err
		}
		path := filepath.Join(base, livedvr.Name(id, uuidString(job.ID)))
		updateCtx, end := observability.Start(ctx, "dvr.publish",
			attribute.String("video.id", id), attribute.String("job.id", uuidString(job.ID)))
		result, err := dvr.Update(updateCtx, dir, cacheRoot, path)
		trace.SpanFromContext(updateCtx).SetAttributes(attribute.Int("dvr.fragments", result.Fragments),
			attribute.Int64("dvr.file_bytes", result.Bytes), attribute.Float64("dvr.through_s", result.Through),
			attribute.Bool("dvr.advanced", result.Through > previous), attribute.Bool("dvr.failed", err != nil))
		// Filesystem errors can contain local paths.
		end(nil)
		if err != nil {
			return 0, false, err
		}
		if result.Supported {
			if result.Through <= previous {
				return 0, false, nil
			}
			if previous == 0 {
				row, err := q.GetVideoByID(ctx, job.VideoID)
				if err != nil {
					return 0, false, err
				}
				if row.PlayableThrough != nil && result.Through < *row.PlayableThrough {
					return 0, false, nil
				}
				if row.VideoPath != nil && *row.VideoPath != "" && *row.VideoPath != path {
					if _, statErr := os.Stat(*row.VideoPath); !os.IsNotExist(statErr) {
						if old, ok := probePlayable(ctx, *row.VideoPath); !ok || old > result.Through {
							return 0, false, nil
						}
					}
				}
				if _, ok := probePlayable(ctx, path); !ok {
					return 0, false, nil
				}
				if !row.IngestOpen {
					if err := q.OpenVideoIngest(ctx, job.VideoID); err != nil {
						return 0, false, err
					}
				}
				slog.Info("serving incremental HLS", "video_id", id, "fragments", result.Fragments, "through", result.Through)
			}
			if err := q.SetVideoPlayable(ctx, &db.SetVideoPlayableParams{ID: job.VideoID, Through: result.Through, Path: path}); err != nil {
				return 0, false, err
			}
			return result.Through, true, nil
		}
	}
	return publishGrowingCapture(ctx, q, job, dir, slot)
}

func tickLiveSlices(ctx context.Context, q *db.Queries, job *db.DownloadJob, destDir string, playableThrough float64) error {
	if ctx.Err() != nil || runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	start, end, priority, next, spanOK := readLiveState(destDir).next(playableThrough)
	if !spanOK || job == nil {
		return nil
	}
	videoID, err := liveSliceVideoID(ctx, q, job, destDir)
	if err != nil {
		return err
	}
	if videoID == "" {
		slog.Info("live slice waiting for video id", "job_id", uuidString(job.ID), "start", start, "end", end)
		return nil
	}
	// The worker promotes siblings to the same priority when it starts a
	// transcription. Keep at most one backfill window waiting behind the
	// running job, so even FIFO claims can serve fresh audio promptly.
	if priority > LiveSlicePriority && q != nil {
		busy, err := q.HasQueuedLiveSlice(ctx, job.VideoID)
		if err != nil || busy {
			return err
		}
	}
	queueCtx, endQueue := observability.Start(ctx, "dvr.transcribe.enqueue",
		attribute.String("video.id", videoID), attribute.String("job.id", uuidString(job.ID)),
		attribute.Float64("dvr.start_s", start), attribute.Float64("dvr.end_s", end),
		attribute.Int("dvr.priority", int(priority)))
	err = enqueueLiveSlice(queueCtx, q, videoID, start, end, priority)
	endQueue(err)
	if err != nil {
		return err
	}
	if err := writeLiveState(destDir, next); err != nil {
		return err
	}
	slog.Info("queued live slice", "video_id", videoID, "start", start, "end", end, "priority", priority)
	return nil
}

// enqueueLiveSlice inserts through plugin.Enqueue. The ranged transcribe SQL
// stores priority 10, so the new row is moved to LiveSlicePriority.
func enqueueLiveSlice(ctx context.Context, q *db.Queries, videoID string, start, end float64, priority int32) error {
	request := liveSliceTranscribeJob(videoID, start, end)
	request.Priority = priority
	id, err := plugin.EnqueueID(ctx, request)
	if id != "" {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("ml.job.id", id))
	}
	if err != nil || q == nil || strings.TrimSpace(id) == "" {
		return err
	}
	var jobID pgtype.UUID
	if err := jobID.Scan(id); err != nil {
		return err
	}
	_, err = q.SetMLJobPriority(ctx, &db.SetMLJobPriorityParams{Priority: priority, ID: jobID})
	return err
}

func liveSliceVideoID(ctx context.Context, q *db.Queries, job *db.DownloadJob, destDir string) (string, error) {
	if job.VideoID.Valid {
		return uuidString(job.VideoID), nil
	}
	id, err := ingest.EnsureLiveCaptureVideo(ctx, q, job.ID, job.URL, job.ArchivedBy, destDir)
	if err != nil || !id.Valid {
		return "", err
	}
	job.VideoID = id
	return uuidString(id), nil
}
