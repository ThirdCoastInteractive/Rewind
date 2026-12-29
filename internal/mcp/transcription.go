package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	xlanguage "golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
	rwlang "thirdcoast.systems/rewind/pkg/utils/language"
)

type transcribeArgs struct {
	VideoID      string   `json:"video_id" jsonschema:"Archived video UUID"`
	Start        *jsnum.F `json:"start,omitempty" jsonschema:"Absolute start seconds; supply both start/end for a range, omit both for the full video"`
	End          *jsnum.F `json:"end,omitempty" jsonschema:"Absolute end seconds; range length at most 1800 seconds"`
	Source       string   `json:"source,omitempty" jsonschema:"whisper forces a Whisper replacement. It skips sidecar import and does not treat caption slivers as done."`
	ForceWhisper bool     `json:"force_whisper,omitempty" jsonschema:"Alias of source whisper"`
	Priority     *int32   `json:"priority,omitempty" jsonschema:"Queue priority from 1 to 1000 when forcing Whisper. Default 160."`
	Restart      bool     `json:"restart,omitempty" jsonschema:"Queue the existing full-file job again. A failed job is queued again without this. Use it when the job is waiting to retry so a new skip applies on the next claim."`
	DryRun       bool     `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

func registerTranscriptionTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "enqueue_transcribe", Description: "Queue full-video or bounded-range speech transcription. Returns a durable job ID. Identical requests reuse the job unless the stored transcript covers under 90% of the duration, which creates a new job. A failed or cancelled full-file job is queued again. restart=true also queues a job that is waiting to retry, so a new skip applies on the next claim. start and end resume one range of at most 1800 seconds. Partial results are stored with absolute timestamps and explicit coverage. source whisper or force_whisper replaces a finished transcript and starts coverage from zero. Optional priority is 1 to 1000 and defaults to 160 for that replacement. Requires mcp:write; never downloads models. dry_run checks the same preconditions and does not write."}, enqueueTranscribe(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_transcription_status", Description: "Read a transcription job's state, failure reason and available transcript coverage. On success use get_transcript; waiting_model requires runtime/model repair."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *retryMLJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, err := parseUUID(a.JobID)
		if err != nil {
			return nil, nil, err
		}
		job, err := dbc.Queries(ctx).GetMLJob(ctx, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				if indexed, indexErr := indexJobJSON(ctx, dbc.Queries(ctx), id); indexErr == nil {
					return nil, nil, fmt.Errorf("job is %s ingest, not transcription; use get_index_status", indexed["kind"])
				}
			}
			return nil, nil, err
		}
		if job.Kind != "transcribe" {
			return nil, nil, fmt.Errorf("not a transcription job")
		}
		coverage, err := dbc.Queries(ctx).ListTranscriptCoverage(ctx, job.VideoID)
		if err != nil {
			return nil, nil, err
		}
		result := map[string]any{"job_id": a.JobID, "video_id": uuidString(job.VideoID), "status": job.Status, "last_error": job.LastError, "start": job.RangeStart, "end": job.RangeEnd, "transcripts": coverageInfo(ctx, dbc.Queries(ctx), job.VideoID, coverage), "next_tool": "get_transcript"}
		if job.RepairTranscript && job.Status == "succeeded" {
			var receipt struct {
				Result string  `json:"repair_result"`
				Count  int     `json:"words_retimed"`
				Reason string  `json:"text_retained_reason"`
				Start  float64 `json:"cue_start"`
				End    float64 `json:"cue_end"`
			}
			if json.Unmarshal(job.Checkpoint, &receipt) == nil {
				switch receipt.Result {
				case "timing_only":
					result["repair_result"] = receipt.Result
					result["words_retimed"] = receipt.Count
					result["text_retained_reason"] = receipt.Reason
				case "confirmed_non_speech":
					result["repair_result"] = receipt.Result
					result["cue_start"] = receipt.Start
					result["cue_end"] = receipt.End
				}
			}
		}
		return jsonResult(result)
	})
}

func enqueueTranscribe(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *transcribeArgs) (*mcpsdk.CallToolResult, any, error) {
	return runEnqueueTranscribe(dbc, nil, nil)
}

func runEnqueueTranscribe(dbc *db.DatabaseConnection, load func(context.Context, pgtype.UUID) (*db.Video, error), enqueue func(context.Context, plugin.Job) (string, error)) func(context.Context, *mcpsdk.CallToolRequest, *transcribeArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *transcribeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || strings.TrimSpace(a.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if (a.Start == nil) != (a.End == nil) {
			return nil, nil, fmt.Errorf("supply both start and end, or neither")
		}
		key := "full"
		var start, end *float64
		if a.Start != nil {
			s, e := float64(*a.Start), float64(*a.End)
			if math.IsNaN(s) || math.IsNaN(e) || math.IsInf(s, 0) || math.IsInf(e, 0) || s < 0 || e <= s || e-s > 1800 {
				return nil, nil, fmt.Errorf("range must be finite, positive and at most 1800 seconds")
			}
			start, end = &s, &e
			key = fmt.Sprintf("range:%g:%g", s, e)
		}
		if load == nil {
			if dbc == nil {
				return nil, nil, fmt.Errorf("database unavailable")
			}
			load = func(ctx context.Context, id pgtype.UUID) (*db.Video, error) {
				return dbc.Queries(ctx).GetVideoByID(ctx, id)
			}
		}
		video, err := load(ctx, id)
		if err != nil {
			if isNoRows(err) {
				return nil, nil, fmt.Errorf("video not found")
			}
			return nil, nil, err
		}
		if video == nil {
			return nil, nil, fmt.Errorf("video not found")
		}
		if video.Media == "metadata" {
			return nil, nil, fmt.Errorf("media is not archived; download it before transcription")
		}
		if end != nil && video.DurationSeconds != nil && *video.DurationSeconds > 0 && *end > float64(*video.DurationSeconds) {
			return nil, nil, fmt.Errorf("range exceeds video duration")
		}
		job, err := buildTranscribeJob(a, key, start, end)
		if err != nil {
			return nil, nil, err
		}
		if a.DryRun {
			if err = requireMLPlugin(false); err != nil {
				return nil, nil, err
			}
			return jsonResult(dryRunBody(wouldEnqueue, map[string]any{
				"video_id":       a.VideoID,
				"kind":           plugin.KindTranscribe,
				"start":          start,
				"end":            end,
				"priority":       job.Priority,
				"prompt_version": job.PromptVersion,
				"restart":        a.Restart,
			}))
		}
		if a.Restart {
			ctx = plugin.WithExplicitEnqueue(ctx)
		}
		if enqueue == nil {
			enqueue = plugin.EnqueueID
		}
		jobID, err := enqueue(ctx, job)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"job_id": jobID, "status": "queued", "video_id": a.VideoID, "start": start, "end": end, "next_tool": "get_transcription_status"})
	}
}

func transcribeForcesWhisper(source string, force bool) bool {
	if force {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(source), "whisper")
}

func buildTranscribeJob(a *transcribeArgs, key string, start, end *float64) (plugin.Job, error) {
	priority := int32(10)
	prompt := "asr-v1"
	if a != nil && transcribeForcesWhisper(a.Source, a.ForceWhisper) {
		priority = 160
		prompt = transcription.ReplacePromptVersion
		if a.Priority != nil {
			if *a.Priority < 1 || *a.Priority > 1000 {
				return plugin.Job{}, fmt.Errorf("priority must be from 1 to 1000")
			}
			priority = *a.Priority
		}
	}
	videoID := ""
	if a != nil {
		videoID = a.VideoID
	}
	return plugin.Job{
		VideoID: videoID, Kind: plugin.KindTranscribe, Priority: priority,
		RequestKey: key, RangeStart: start, RangeEnd: end, PromptVersion: prompt,
	}, nil
}

func coverageInfo(ctx context.Context, q *db.Queries, videoID pgtype.UUID, rows []*db.ListTranscriptCoverageRow) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	duration := videoDuration(ctx, q, videoID)
	for _, r := range rows {
		if r == nil {
			continue
		}
		rep := storedTranscriptCoverage(duration, r.Coverage, cuesForLang(ctx, q, videoID, r.Lang))
		out = append(out, map[string]any{
			"language": xlanguage.Tag(r.Lang).String(),
			"complete": rep.Complete,
			"ranges":   rep.Ranges,
		})
	}
	return out
}

// storedTranscriptCoverage measures the stored transcript against the full
// duration. Callers pass the unfiltered cue JSON so a start/end slice does
// not change complete or coverage_ranges.
func storedTranscriptCoverage(duration float64, coverage, cues []byte) clipready.CoverageReport {
	return clipready.TranscriptCoverage(duration, coverage, cues, nil)
}

func transcriptCoverageFields(ctx context.Context, q *db.Queries, videoID pgtype.UUID, coverage, cues []byte) (bool, []clipready.Span) {
	rep := storedTranscriptCoverage(videoDuration(ctx, q, videoID), coverage, cues)
	return rep.Complete, rep.Ranges
}

func videoDuration(ctx context.Context, q *db.Queries, videoID pgtype.UUID) float64 {
	if q == nil || !videoID.Valid {
		return 0
	}
	secs, err := q.VideoDurationSeconds(ctx, videoID)
	if err != nil || secs <= 0 {
		return 0
	}
	return float64(secs)
}

func cuesForLang(ctx context.Context, q *db.Queries, videoID pgtype.UUID, lang rwlang.Tag) []byte {
	if q == nil || !videoID.Valid {
		return nil
	}
	tr, err := q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: videoID, Lang: lang})
	if err != nil || tr == nil {
		return nil
	}
	return tr.Cues
}
