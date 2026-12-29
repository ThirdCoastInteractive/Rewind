package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type enqueueContextArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID"`
}

type enqueueVideoArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID"`
	DryRun  bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type retryMLJobArgs struct {
	JobID string `json:"job_id" jsonschema:"ML job UUID"`
}

type listMLJobsArgs struct {
	Kind   string `json:"kind,omitempty" jsonschema:"Optional stored workflow kind. See the tool description for supported kinds."`
	Status string `json:"status,omitempty" jsonschema:"Optional exact stored job status, for example processing or waiting_assets"`
	Limit  int32  `json:"limit,omitempty" jsonschema:"Max rows, default 50, max 200"`
}

type setMLJobPriorityArgs struct {
	JobID    string `json:"job_id" jsonschema:"ML job UUID"`
	Priority int32  `json:"priority" jsonschema:"Lower runs first. Explicit/agent context is 100; demand backfill is 120-160; archive dump was 200."`
}

type clearMLQueueArgs struct {
	Kind           string `json:"kind,omitempty" jsonschema:"Optional kind to pause. Empty = every kind."`
	BackgroundOnly *bool  `json:"background_only,omitempty" jsonschema:"Default true: pause archive-wide jobs (priority 200+) and leave agent/demand work. False pauses every claimable job of the kind."`
}

type releaseParkedArgs struct {
	Kind   string `json:"kind,omitempty" jsonschema:"Optional kind. Empty or all releases every kind. Only claimable rows at priority 200 or higher move to 160."`
	DryRun bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

func mlJobKindDescription() string {
	var claimed, disabled []string
	for _, workflow := range plugin.MLWorkflows {
		if workflow.NoWorker {
			disabled = append(disabled, workflow.Label+" is off and is not claimed ("+workflow.Kind+").")
		} else {
			claimed = append(claimed, workflow.Kind)
		}
	}
	description := "Worker kinds: " + strings.Join(claimed, ", ") + "."
	if len(disabled) != 0 {
		description += " " + strings.Join(disabled, " ")
	}
	return description
}

func registerMLTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	registerTranscriptionTools(srv, dbc)
	registerAnalysisResetTools(srv, dbc)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "enqueue_context_windows", Description: "Queue context-window generation for the current transcript of a video and put it ahead of background demand work. Returns job_id and priority so the agent can reorder. Requires mcp:write. dry_run checks the same preconditions and does not write."}, enqueueContextWindows(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_ml_jobs", Description: "Show the ML queue. " + mlJobKindDescription() + " Started transcription jobs are claimed first, then lower priority numbers, then shorter videos within the same priority. Parked sweep work is priority 200 or higher. Use this before set_ml_job_priority, release_parked_ml_jobs, or clear_ml_queue."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *listMLJobsArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}
		rows, err := dbc.Queries(ctx).ListMLQueue(ctx, &db.ListMLQueueParams{Kind: in.Kind, Status: in.Status, RowLimit: limit})
		if err != nil {
			return nil, nil, err
		}
		counts, err := dbc.Queries(ctx).CountMLJobs(ctx)
		if err != nil {
			return nil, nil, err
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			if row == nil {
				continue
			}
			out = append(out, mlQueueRowView(row, runtimecfg.Int(ctx, "ml.max_attempts")))
		}
		return jsonResult(map[string]any{"counts": counts, "jobs": out})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_ml_job_priority", Description: "Reorder one claimable ML job. Lower numbers run first. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *setMLJobPriorityArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(in.JobID)
		if err != nil {
			return nil, nil, err
		}
		if in.Priority < 1 || in.Priority > 1000 {
			return nil, nil, fmt.Errorf("priority must be between 1 and 1000")
		}
		n, err := dbc.Queries(ctx).SetMLJobPriority(ctx, &db.SetMLJobPriorityParams{ID: id, Priority: in.Priority})
		if err != nil {
			return nil, nil, err
		}
		if n == 0 {
			return nil, nil, fmt.Errorf("job is not reorderable (processing or terminal)")
		}
		job, err := dbc.Queries(ctx).GetMLJob(ctx, id)
		if err != nil {
			return jsonResult(map[string]any{"status": "queued", "priority": in.Priority})
		}
		return jsonResult(mlJobView(job, ""))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "cancel_ml_job", Description: "Cancel one ML job, including an in-flight run. Retry or enqueue_context_windows puts it back. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *retryMLJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(in.JobID)
		if err != nil {
			return nil, nil, err
		}
		n, err := dbc.Queries(ctx).CancelMLJob(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if n == 0 {
			return nil, nil, fmt.Errorf("job is not cancellable")
		}
		return jsonResult(map[string]string{"status": "cancelled", "job_id": in.JobID})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "clear_ml_queue", Description: "Cancel queued, waiting, and in-flight ML jobs. Default cancels the whole claimable queue. background_only=true limits to archive-wide priority 200+ work. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *clearMLQueueArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		minPriority := int32(0)
		if in.BackgroundOnly != nil && *in.BackgroundOnly {
			minPriority = 200
		}
		n, err := dbc.Queries(ctx).CancelClaimableMLJobs(ctx, &db.CancelClaimableMLJobsParams{Kind: in.Kind, MinPriority: minPriority})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"status": "cancelled", "cancelled": n, "kind": in.Kind, "min_priority": minPriority})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "retry_ml_job", Description: "Requeue one failed, waiting, cancelled, or superseded ML job. Requires mcp:write."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *retryMLJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(in.JobID)
		if err != nil {
			return nil, nil, err
		}
		n, err := dbc.Queries(ctx).RetryMLJob(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if n == 0 {
			return nil, nil, fmt.Errorf("job is not retryable")
		}
		return jsonResult(map[string]string{"status": "queued", "job_id": in.JobID})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_ml_job", Description: "Read one ML job by id. status is the stored row. status_text is lost when a processing lease is stale or has no worker, and requeued when that job was put back on the queue after its worker died."}, getMLJob(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "ml_runtime_health", Description: "Show per-kind inference cooldown, failure count, and last error."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		rows, err := dbc.Queries(ctx).ListMLRuntimeHealth(ctx)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(rows)
	})
	registerCaptionImportTools(srv, dbc)
	registerTranscriptQualityTools(srv, dbc)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "enqueue_speakers", Description: "Queue speaker detection for one archived video, even when turns are already saved. Requires mcp:write. dry_run checks the same preconditions and does not write."}, enqueueSpeakers(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "enqueue_audio_events", Description: "Queue sound-event detection for one archived video, even when a set already covers the file. Requires mcp:write. dry_run checks the same preconditions and does not write."}, enqueueAudioEvents(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "enqueue_missing", Description: "Queue the workflows this archived video is still missing: captions, sound events (when enabled), speakers (when enabled), and context windows. A context-window job is created when windows are missing or cover under 95% of the transcript. That job is new; a succeeded context job is not reused. A transcribe job under 90% coverage is coverage_low, and enqueue_missing creates a new transcribe job instead of reusing it. queued_jobs lists the context-window job queued by this call. Jobs that already match the file stay put. Visual index stays off. Requires mcp:write. dry_run checks the same preconditions and does not write."}, enqueueMissing(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "release_parked_ml_jobs", Description: "Move claimable sweep rows at priority 200 or higher (queued, retry_wait, waiting_model, waiting_assets) to priority 160. Kind empty or all releases every kind. Leaves processing, paused, succeeded, failed, and cancelled rows alone, and leaves archive catchup off. Requires mcp:write. dry_run checks the same preconditions and does not write."}, releaseParkedMLJobs(dbc))
	registerSkipSectionTools(srv, dbc)
}

func getMLJob(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *retryMLJobArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *retryMLJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if in == nil || strings.TrimSpace(in.JobID) == "" {
			return nil, nil, fmt.Errorf("job_id is required")
		}
		id, err := parseUUID(in.JobID)
		if err != nil {
			return nil, nil, err
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		job, err := dbc.Queries(ctx).GetMLJob(ctx, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, fmt.Errorf("ml job not found")
			}
			return nil, nil, err
		}
		view := mlJobView(job, "")
		view["locked_by"] = job.LockedBy
		view["status_text"] = mlJobStatusText(job.Status, job.LastError, job.LockedBy, job.LockedAt, time.Now())
		return jsonResult(view)
	}
}

// mlJobStatusText is the operator-facing state of a lost or recovered claim.
// The stored status stays queued or processing.
func mlJobStatusText(status, lastError, lockedBy string, lockedAt pgtype.Timestamptz, now time.Time) string {
	stale := !lockedAt.Valid || lockedAt.Time.IsZero() || now.Sub(lockedAt.Time) >= db.MLLeaseTTL
	if status == "processing" && (strings.HasPrefix(lastError, "lost:") || strings.TrimSpace(lockedBy) == "" || stale) {
		return "lost"
	}
	if status == "queued" && strings.HasPrefix(lastError, "requeued:") {
		return "requeued"
	}
	return status
}

func enqueueContextWindows(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	return runEnqueueContext(dbc, contextEnqueueReady, contextwindow.Enqueue)
}

func runEnqueueContext(dbc *db.DatabaseConnection, ready func(context.Context, *db.DatabaseConnection, pgtype.UUID) error, write func(context.Context, *db.DatabaseConnection, pgtype.UUID) error) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	if ready == nil {
		ready = contextEnqueueReady
	}
	if write == nil {
		write = contextwindow.Enqueue
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if in.DryRun {
			if err = ready(ctx, dbc, id); err != nil {
				return nil, nil, err
			}
			return jsonResult(dryRunBody(wouldEnqueue, map[string]any{
				"video_id": uuidString(id),
				"kind":     plugin.KindContext,
			}))
		}
		if err = write(ctx, dbc, id); err != nil {
			return nil, nil, err
		}
		job, err := contextwindow.Job(ctx, dbc, id)
		if err != nil {
			return jsonResult(map[string]string{"status": "queued", "video_id": in.VideoID})
		}
		return jsonResult(mlJobView(job, ""))
	}
}

// contextEnqueueReady repeats the reads contextwindow.Enqueue does before it requeues.
func contextEnqueueReady(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	if dbc == nil {
		return fmt.Errorf("database unavailable")
	}
	q := dbc.Queries(ctx)
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("generate captions first: this video has no transcript")
	}
	if err != nil {
		return err
	}
	if !captions.TranscriptHasSpeech(transcript.Text, transcript.Cues) {
		return fmt.Errorf("generate captions first: this video's transcript is empty")
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var duration *int32
	if err == nil && video != nil {
		duration = video.DurationSeconds
	}
	if duration == nil || !transcription.TranscriptFinished(float64(*duration), transcript.Coverage, transcript.Cues) {
		return errors.New("transcript is still being written")
	}
	if _, err = q.GetTranscriptFingerprint(ctx, videoID); err != nil {
		return err
	}
	return requireMLPlugin(true)
}

type archivedLoader func(context.Context, *db.DatabaseConnection, string) (pgtype.UUID, string, error)

func enqueueSpeakers(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	return runEnqueueSpeakers(dbc, nil, nil)
}

func runEnqueueSpeakers(dbc *db.DatabaseConnection, load archivedLoader, write func(context.Context, *db.Queries, pgtype.UUID, string) error) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	if load == nil {
		load = archivedMedia
	}
	if write == nil {
		write = diarize.EnqueueAgain
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, path, err := load(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if in.DryRun {
			if err = speakersEnqueueReady(ctx, dbc, id, path); err != nil {
				return nil, nil, err
			}
			return jsonResult(dryRunBody(wouldEnqueue, map[string]any{
				"video_id": uuidString(id),
				"kind":     plugin.KindDiarize,
			}))
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		q := dbc.Queries(ctx)
		if err = write(ctx, q, id, path); err != nil {
			return nil, nil, err
		}
		view, err := queuedKindView(ctx, q, id, plugin.KindDiarize)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(view)
	}
}

func speakersEnqueueReady(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, path string) error {
	if !diarize.Enabled(ctx) {
		return errors.New("speaker detection is turned off")
	}
	var video *db.Video
	if dbc != nil {
		loaded, err := dbc.Queries(ctx).GetVideoByID(ctx, id)
		if err != nil && !isNoRows(err) {
			return err
		}
		if err == nil {
			video = loaded
		}
	}
	if speakerMediaFingerprint(video, path) == "" {
		return errors.New("no video file to scan for speakers")
	}
	return requireMLPlugin(true)
}

func enqueueAudioEvents(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	return runEnqueueAudioEvents(dbc, nil, nil)
}

func runEnqueueAudioEvents(dbc *db.DatabaseConnection, load archivedLoader, write func(context.Context, *db.Queries, pgtype.UUID, string) error) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	if load == nil {
		load = archivedMedia
	}
	if write == nil {
		write = audioevents.EnqueueAgain
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, path, err := load(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = audioEnqueueReady(ctx, path); err != nil {
			return nil, nil, err
		}
		if in.DryRun {
			return jsonResult(dryRunBody(wouldEnqueue, map[string]any{
				"video_id": uuidString(id),
				"kind":     plugin.KindAudioEvents,
			}))
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		q := dbc.Queries(ctx)
		if err = write(ctx, q, id, path); err != nil {
			return nil, nil, err
		}
		view, err := queuedKindView(ctx, q, id, plugin.KindAudioEvents)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(view)
	}
}

func audioEnqueueReady(ctx context.Context, path string) error {
	if !audioevents.Enabled(ctx) {
		return fmt.Errorf("sound event detection is turned off")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("no video file for sound events")
	}
	if _, err := audioevents.FingerprintFile(path); err != nil {
		return fmt.Errorf("media source fingerprint: %w", err)
	}
	if strings.TrimSpace(audioevents.Digest(ctx)) == "" {
		return fmt.Errorf("sound event model is not available")
	}
	if err := audioevents.CheckReady(ctx); err != nil {
		return err
	}
	return requireMLPlugin(true)
}

func enqueueMissing(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	return runEnqueueMissing(dbc, nil, nil)
}

func runEnqueueMissing(dbc *db.DatabaseConnection, load archivedLoader, write func(context.Context, pgtype.UUID, string)) func(context.Context, *mcpsdk.CallToolRequest, *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	if load == nil {
		load = archivedMedia
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *enqueueVideoArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, path, err := load(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		body := map[string]any{
			"video_id":     uuidString(id),
			"queued":       "captions, sound events (when enabled), speakers (when enabled), and context windows that are still missing",
			"visual_index": "off",
		}
		if in.DryRun {
			body["dry_run"] = true
			body["status"] = wouldEnqueue
			return jsonResult(body)
		}
		if write != nil {
			write(ctx, id, path)
		} else {
			if dbc == nil {
				return nil, nil, fmt.Errorf("database unavailable")
			}
			ingest.EnqueueOpenedVideo(ctx, dbc.Queries(ctx), id, path)
			job, created, qerr := contextwindow.EnqueueFreshIfShort(ctx, dbc.Queries(ctx), id)
			if qerr != nil {
				return nil, nil, qerr
			}
			queuedJobs := []map[string]any{}
			if job != nil {
				view := mlJobView(job, "")
				view["created"] = created
				queuedJobs = append(queuedJobs, view)
			}
			body["queued_jobs"] = queuedJobs
		}
		body["status"] = "queued"
		return jsonResult(body)
	}
}

func releaseParkedMLJobs(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *releaseParkedArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *releaseParkedArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, fmt.Errorf("arguments are required")
		}
		kind, err := releaseParkedKind(in.Kind)
		if err != nil {
			return nil, nil, err
		}
		if in.DryRun {
			return jsonResult(dryRunBody(wouldRelease, map[string]any{
				"kind":     kind,
				"priority": plugin.PriorityReleased,
			}))
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		n, err := dbc.Queries(ctx).ReleaseParkedMLJobs(ctx, &db.ReleaseParkedMLJobsParams{
			Priority: plugin.PriorityReleased,
			Kind:     kind,
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"released": n, "kind": kind, "priority": plugin.PriorityReleased})
	}
}

// archivedMedia loads one archived video and its file path. Metadata-only rows
// and rows with no stored file are refused.
func archivedMedia(ctx context.Context, dbc *db.DatabaseConnection, videoID string) (pgtype.UUID, string, error) {
	id, err := parseUUID(videoID)
	if err != nil {
		return pgtype.UUID{}, "", err
	}
	if dbc == nil {
		return pgtype.UUID{}, "", fmt.Errorf("database unavailable")
	}
	video, err := dbc.Queries(ctx).GetVideoByID(ctx, id)
	if err != nil {
		return pgtype.UUID{}, "", err
	}
	if video.Media == "metadata" {
		return pgtype.UUID{}, "", fmt.Errorf("media is not archived; download it before analysis")
	}
	path := ""
	if video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	}
	if path == "" {
		return pgtype.UUID{}, "", fmt.Errorf("no video file to analyze")
	}
	return id, path, nil
}

func queuedKindView(ctx context.Context, q *db.Queries, videoID pgtype.UUID, kind string) (map[string]any, error) {
	video := uuidString(videoID)
	if q == nil {
		return nil, fmt.Errorf("video %s: database unavailable", video)
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return nil, fmt.Errorf("list ml jobs for video %s: %w", video, err)
	}
	for _, job := range jobs {
		if job != nil && job.Kind == kind {
			return mlJobView(job, ""), nil
		}
	}
	return map[string]any{"status": "queued", "video_id": video, "kind": kind}, nil
}

func releaseParkedKind(kind string) (string, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" || kind == "all" {
		return "", nil
	}
	for _, r := range kind {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return "", fmt.Errorf("unknown kind")
		}
	}
	return kind, nil
}

// mlJobDetail is the progress and timing already on an ML job row.
// Duration is set only when the row struct has one. ListMLQueue does not.
type mlJobDetail struct {
	lastError    string
	title        string
	checkpoint   []byte
	createdAt    pgtype.Timestamptz
	updatedAt    pgtype.Timestamptz
	lockedAt     pgtype.Timestamptz
	retryAt      pgtype.Timestamptz
	failureCount int32
	waitReason   string
	parkedBy     string
	capCount     int32
	transport    int32
	maxAttempts  int
	duration     *int32
}

func mlJobView(job *db.MlJob, title string) map[string]any {
	if job == nil {
		return map[string]any{}
	}
	return mlJobFields(job.ID, job.VideoID, job.Kind, job.Status, job.Priority, job.Attempts, mlJobDetail{
		lastError:    job.LastError,
		title:        title,
		checkpoint:   job.Checkpoint,
		createdAt:    job.CreatedAt,
		updatedAt:    job.UpdatedAt,
		lockedAt:     job.LockedAt,
		retryAt:      job.RetryAt,
		failureCount: job.FailureCount,
		waitReason:   job.WaitReason,
		parkedBy:     job.ParkedByRuntime,
		capCount:     job.AttemptCapCount,
		transport:    job.TransportFailures,
	})
}

func mlQueueRowView(row *db.ListMLQueueRow, maxAttempts int) map[string]any {
	if row == nil {
		return map[string]any{}
	}
	fields := mlJobFields(row.ID, row.VideoID, row.Kind, row.Status, row.Priority, row.Attempts, mlJobDetail{
		lastError:    row.LastError,
		title:        row.VideoTitle,
		checkpoint:   row.Checkpoint,
		createdAt:    row.CreatedAt,
		updatedAt:    row.UpdatedAt,
		lockedAt:     row.LockedAt,
		retryAt:      row.RetryAt,
		failureCount: row.FailureCount,
		waitReason:   row.WaitReason,
		parkedBy:     row.ParkedByRuntime,
		capCount:     row.AttemptCapCount,
		transport:    row.TransportFailures,
		maxAttempts:  maxAttempts,
	})
	fields["allowed_actions"] = row.AllowedActions
	return fields
}

func mlRecentJobView(row *db.ListRecentMLJobsRow) map[string]any {
	if row == nil {
		return map[string]any{}
	}
	fields := mlJobFields(row.ID, row.VideoID, row.Kind, row.Status, row.Priority, row.Attempts, mlJobDetail{
		lastError:    row.LastError,
		title:        row.VideoTitle,
		checkpoint:   row.Checkpoint,
		createdAt:    row.CreatedAt,
		updatedAt:    row.UpdatedAt,
		lockedAt:     row.LockedAt,
		retryAt:      row.RetryAt,
		failureCount: row.FailureCount,
		waitReason:   row.WaitReason,
		parkedBy:     row.ParkedByRuntime,
		capCount:     row.AttemptCapCount,
		transport:    row.TransportFailures,
		duration:     row.DurationSeconds,
	})
	fields["allowed_actions"] = row.AllowedActions
	return fields
}

func mlWaitRecovery(kind, reason string) string {
	switch {
	case strings.HasPrefix(reason, "cancelled:"):
		return "Queue that step again on purpose to continue. A cancelled job stays cancelled."
	case strings.HasPrefix(reason, "missing_file:"):
		return "Restore the file to continue. A deleted video stays deleted."
	case strings.HasPrefix(reason, "coverage_low:"):
		return "Store a fuller transcript to continue."
	case reason == "dependency:transcribe":
		return "A caption gap-fill is queued only when the file is present and no full-file caption job is already active."
	case reason == "dependency:diarize":
		return "A speaker job that failed on one unusable cue is queued again. A cancelled speaker job stays cancelled."
	case reason == "dependency:audio_events":
		return "A sound-event job that failed on one unusable cue is queued again. A cancelled sound-event job stays cancelled."
	case reason == "dependency:voice_match" && kind == "context_windows":
		return "Voice match is not stored yet. Context does not wait on voice match. This wait belongs to a later step."
	default:
		return ""
	}
}

func mlJobFields(id, videoID pgtype.UUID, kind, status string, priority, attempts int32, row mlJobDetail) map[string]any {
	out := map[string]any{
		"job_id":             uuidString(id),
		"video_id":           uuidString(videoID),
		"kind":               kind,
		"status":             status,
		"priority":           priority,
		"attempts":           attempts,
		"failure_count":      int(row.failureCount),
		"wait_reason":        row.waitReason,
		"parked_by_runtime":  row.parkedBy,
		"attempt_cap_count":  int(row.capCount),
		"transport_failures": int(row.transport),
	}
	if recovery := mlWaitRecovery(kind, row.waitReason); recovery != "" {
		out["recovery"] = recovery
	}
	if row.maxAttempts > 0 {
		out["max_attempts"] = row.maxAttempts
	}
	if row.title != "" {
		out["title"] = row.title
	}
	if row.lastError != "" {
		out["last_error"] = row.lastError
	}
	if created, ok := mlRFC3339(row.createdAt); ok {
		out["created_at"] = created
		age := int(time.Since(row.createdAt.Time).Seconds())
		if age < 0 {
			age = 0
		}
		out["age_s"] = age
	}
	if updated, ok := mlRFC3339(row.updatedAt); ok {
		out["updated_at"] = updated
	}
	if locked, ok := mlRFC3339(row.lockedAt); ok {
		out["locked_at"] = locked
	}
	if retry, ok := mlRFC3339(row.retryAt); ok {
		out["retry_at"] = retry
		out["next_retry_at"] = retry
	}
	message, sliceEnd := mlCheckpointProgress(row.checkpoint)
	if message != "" {
		out["message"] = message
	}
	if metrics, ok := mlTranscribeMetrics(row.checkpoint); ok && kind == "transcribe" {
		out["slices_done"] = metrics.SlicesDone
		out["slices_total"] = metrics.SlicesTotal
		if metrics.PercentPresent {
			out["percent"] = metrics.Percent
		}
		out["device"] = metrics.Device
		out["rtf"] = metrics.RTF
	}
	// Percent needs slice_end and a positive duration on this row. Do not invent one.
	if _, ok := out["percent"]; !ok && sliceEnd != nil && row.duration != nil && *row.duration > 0 {
		out["percent"] = mlJobPercent(*sliceEnd, *row.duration)
	}
	return out
}

type mlTranscribeMetricFields struct {
	SlicesDone     int     `json:"slices_done"`
	SlicesTotal    int     `json:"slices_total"`
	Percent        float64 `json:"percent"`
	Device         string  `json:"device"`
	RTF            float64 `json:"rtf"`
	PercentPresent bool    `json:"-"`
}

func mlTranscribeMetrics(raw []byte) (mlTranscribeMetricFields, bool) {
	var fields mlTranscribeMetricFields
	if len(raw) == 0 {
		return fields, false
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil {
		return fields, false
	}
	present := false
	_, fields.PercentPresent = keys["percent"]
	for _, key := range []string{"slices_done", "slices_total", "percent", "device", "rtf"} {
		if _, ok := keys[key]; ok {
			present = true
			break
		}
	}
	if !present || json.Unmarshal(raw, &fields) != nil {
		return fields, false
	}
	if math.IsNaN(fields.Percent) || fields.Percent < 0 {
		fields.Percent = 0
	} else if fields.Percent > 100 {
		fields.Percent = 100
	}
	return fields, true
}

func mlRFC3339(ts pgtype.Timestamptz) (string, bool) {
	if !ts.Valid || ts.Time.IsZero() {
		return "", false
	}
	return ts.Time.UTC().Format(time.RFC3339), true
}

func mlCheckpointProgress(raw []byte) (string, *float64) {
	if len(raw) == 0 {
		return "", nil
	}
	var body struct {
		Message  string   `json:"message"`
		SliceEnd *float64 `json:"slice_end"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return "", nil
	}
	return strings.TrimSpace(body.Message), body.SliceEnd
}

func mlJobPercent(sliceEnd float64, duration int32) int {
	pct := int(math.Round(100 * sliceEnd / float64(duration)))
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}
