package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysisreset"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type redoAnalysisArgs struct {
	VideoID      string `json:"video_id" jsonschema:"Archived video UUID"`
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
	Source       string `json:"source,omitempty" jsonschema:"whisper forces a Whisper replacement and does not delete the saved transcript"`
	ForceWhisper bool   `json:"force_whisper,omitempty" jsonschema:"Alias of source whisper"`
	Priority     *int32 `json:"priority,omitempty" jsonschema:"Queue priority from 1 to 1000 when forcing Whisper. Default 160."`
}

type analysisVideoLoad func(context.Context, *db.DatabaseConnection, string) (*db.Video, error)

type analysisResetFunc func(context.Context, *db.DatabaseConnection, *db.Video) (analysisreset.Result, error)

func registerAnalysisResetTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "redo_transcript",
		Description: "Delete one video's saved transcript and the chapters built from it, remove its caption files, and queue captions from the start. source whisper or force_whisper queues a Whisper replacement instead and does not delete the saved transcript. Optional priority defaults to 160 for that replacement. The video file stays. Context runs again after the new transcript covers the video. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, redoTranscript(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "redo_context",
		Description: "Delete one video's context chapters and queue them again when the transcript already covers the file. The video file stays. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, redoContext(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "redo_audio",
		Description: "Queue replacement sound events, then speaker detection, retaining the last successful results until replacement succeeds. Saved speaker names stay, and they apply only to the turn set they were saved with. The video file stays. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, redoAudio(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "redo_transcript_range",
		Description: "Re-transcribe one range and splice it into the saved transcript. The previous transcript is kept outside the range. Repeated phrases and collapsed transcriptions are rejected. If a replacement drops flagged speech, the saved text is retained unless joint and separate Whisper passes confirm that a duplicate utterance is a sound caption. In that case only the sound caption changes and get_transcription_status reports confirmed_non_speech with its source bounds. Whisper times can still be refreshed for unambiguous matching phrases in the same passage. get_transcription_status reports timing_only and the number of updated words in that case. The previous cues are stored before a replacement that is accepted. Does not delete the transcript, caption files, or context. start and end are seconds or HH:MM:SS. The span must be at most 3600 seconds and end inside the video. Optional instructions are at most 4000 bytes. An unknown video or a metadata-only video is not found. Requires mcp:write. dry_run returns would_repair and does not write. If a transcribe job is already queued or processing, this reports that work is already queued and does not insert another job.",
	}, redoTranscriptRange(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "rollback_transcript_range",
		Description: "Restore a transcript snapshot taken before a range replacement or word alignment. video_id is required. job_id selects that snapshot; omit it to restore the newest one. expected_hash refuses the write when the current transcript fingerprint differs. dry_run defaults to true and does not write. Requires mcp:write when dry_run is false. This does not change stitch cuts, titles, thumbnails, approvals, or calendar pins.",
	}, rollbackTranscriptRange(dbc))
}

func redoTranscript(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
	return runRedoTranscript(dbc, nil, nil)
}

func runRedoTranscript(dbc *db.DatabaseConnection, load func(context.Context, pgtype.UUID) (*db.Video, error), enqueue func(context.Context, plugin.Job) (string, error)) func(context.Context, *mcpsdk.CallToolRequest, *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
	base := runRedoAnalysis(dbc, nil, analysisreset.Transcript, "transcript")
	return func(ctx context.Context, req *mcpsdk.CallToolRequest, in *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
		if in != nil && transcribeForcesWhisper(in.Source, in.ForceWhisper) {
			return runEnqueueTranscribe(dbc, load, enqueue)(ctx, req, &transcribeArgs{
				VideoID:      in.VideoID,
				DryRun:       in.DryRun,
				Source:       "whisper",
				ForceWhisper: true,
				Priority:     in.Priority,
			})
		}
		return base(ctx, req, in)
	}
}

func redoContext(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
	return runRedoAnalysis(dbc, nil, analysisreset.Context, "context")
}

func redoAudio(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
	return runRedoAnalysis(dbc, nil, analysisreset.Audio, "audio")
}

func runRedoAnalysis(dbc *db.DatabaseConnection, load analysisVideoLoad, reset analysisResetFunc, kind string) func(context.Context, *mcpsdk.CallToolRequest, *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
	if load == nil {
		load = analysisVideo
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		video, err := load(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if video == nil || !video.ID.Valid {
			return nil, nil, fmt.Errorf("missing video")
		}
		if in.DryRun {
			return jsonResult(dryRunBody(wouldRedo, map[string]any{
				"video_id": uuidString(video.ID),
				"kind":     kind,
			}))
		}
		res, err := reset(ctx, dbc, video)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(res)
	}
}

func analysisVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID string) (*db.Video, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, err
	}
	id, _, err := archivedMedia(ctx, dbc, videoID)
	if err != nil {
		return nil, err
	}
	return dbc.Queries(ctx).GetVideoByID(ctx, id)
}

type redoTranscriptRangeArgs struct {
	VideoID      string `json:"video_id" jsonschema:"Archived video UUID"`
	Start        any    `json:"start" jsonschema:"Range start in seconds or HH:MM:SS"`
	End          any    `json:"end" jsonschema:"Range end in seconds or HH:MM:SS"`
	Instructions string `json:"instructions,omitempty" jsonschema:"Optional guidance, at most 4000 bytes"`
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type transcriptRangeLoad func(context.Context, *db.DatabaseConnection, pgtype.UUID) (*db.TranscriptRangeStateRow, error)

type transcriptRangeEnqueue func(context.Context, *db.DatabaseConnection, *db.EnqueueGenerationRetryParams) (*db.MlJob, error)

func redoTranscriptRange(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *redoTranscriptRangeArgs) (*mcpsdk.CallToolResult, any, error) {
	return runRedoTranscriptRange(dbc, nil, nil)
}

func runRedoTranscriptRange(dbc *db.DatabaseConnection, load transcriptRangeLoad, enqueue transcriptRangeEnqueue) func(context.Context, *mcpsdk.CallToolRequest, *redoTranscriptRangeArgs) (*mcpsdk.CallToolResult, any, error) {
	if load == nil {
		load = loadTranscriptRangeVideo
	}
	if enqueue == nil {
		enqueue = transcription.QueueRangeRepair
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *redoTranscriptRangeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		start, err := parseRepairArg(in.Start)
		if err != nil {
			return nil, nil, err
		}
		end, err := parseRepairArg(in.End)
		if err != nil {
			return nil, nil, err
		}
		r := transcription.RepairRange{Start: start, End: end, Instructions: in.Instructions}
		if err := r.Validate(); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		state, err := load(ctx, dbc, id)
		if err != nil {
			return nil, nil, err
		}
		plan, err := r.Plan(id, state)
		if err != nil {
			return nil, nil, err
		}
		if in.DryRun {
			return jsonResult(dryRunBody("would_repair", map[string]any{
				"video_id": uuidString(id),
				"start":    start,
				"end":      end,
			}))
		}
		job, err := enqueue(ctx, dbc, plan)
		if err != nil {
			return nil, nil, err
		}
		body := map[string]any{
			"status":            "queued",
			"video_id":          uuidString(id),
			"start":             start,
			"end":               end,
			"kind":              plugin.KindTranscribe,
			"repair_transcript": true,
			"note":              "The previous transcript is kept outside the range.",
		}
		if job != nil && job.ID.Valid {
			body["job_id"] = uuidString(job.ID)
		}
		return jsonResult(body)
	}
}

func loadTranscriptRangeVideo(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (*db.TranscriptRangeStateRow, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	q := dbc.Queries(ctx)
	if err := requireWorkspaceVideo(ctx, q, id); err != nil {
		return nil, err
	}
	return transcription.LoadRangeState(ctx, q, id)
}

type rollbackTranscriptRangeArgs struct {
	VideoID      string `json:"video_id" jsonschema:"Archived video UUID"`
	JobID        string `json:"job_id,omitempty" jsonschema:"Snapshot job. Omit to restore the newest snapshot for the video."`
	ExpectedHash string `json:"expected_hash,omitempty" jsonschema:"Pass expected_hash and job_id from the preview to guard against later edits. Legacy transcript fingerprints are also accepted."`
	DryRun       *bool  `json:"dry_run,omitempty" jsonschema:"Defaults true. False writes the snapshot and requires mcp:write."`
}

func rollbackTranscriptRange(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *rollbackTranscriptRangeArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *rollbackTranscriptRangeArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			in = &rollbackTranscriptRangeArgs{}
		}
		if strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		dry := dryRunOn(in.DryRun)
		if !dry {
			if err := requireWrite(ctx); err != nil {
				return nil, nil, err
			}
		}
		videoID, err := parseUUID(in.VideoID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid video_id")
		}
		var jobID pgtype.UUID
		if strings.TrimSpace(in.JobID) != "" {
			jobID, err = parseUUID(in.JobID)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid job_id")
			}
		}
		if dbc == nil || dbc.Pool == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		if err := requireWorkspaceVideo(ctx, dbc.Queries(ctx), videoID); err != nil {
			return nil, nil, err
		}
		expected := strings.TrimSpace(in.ExpectedHash)
		body := map[string]any{"dry_run": dry, "video_id": uuidString(videoID)}
		if dry {
			plan, err := transcription.PreviewTranscriptRestore(ctx, dbc, videoID, jobID, expected)
			if err != nil {
				return nil, nil, err
			}
			body["status"] = "would_restore"
			body["job_id"] = plan.JobID.String()
			body["expected_hash"] = plan.ExpectedHash
			return jsonResult(body)
		}
		restored, err := transcription.RestoreTranscriptBackup(ctx, dbc, videoID, jobID, expected)
		if err != nil {
			return nil, nil, err
		}
		body["status"] = "restored"
		body["job_id"] = restored
		if expected != "" {
			body["expected_hash"] = expected
		}
		return jsonResult(body)
	}
}
