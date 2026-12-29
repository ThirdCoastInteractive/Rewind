package mcp

import (
	"context"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
)

const skipProcessingNote = "Transcription, chapters, speakers, sound events, visual search, and faces leave this range alone. The video file stays."

type listSkipSectionsArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID"`
}

type skipSectionArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID"`
	Start   any    `json:"start" jsonschema:"Range start in seconds or HH:MM:SS"`
	End     any    `json:"end" jsonschema:"Range end in seconds or HH:MM:SS"`
	Trim    bool   `json:"trim,omitempty" jsonschema:"Also delete saved captions, chapters, speakers, sound events, visual samples, speech scores, and face samples inside the range"`
	DryRun  bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type removeSkipSectionArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID"`
	ZoneID  string `json:"zone_id" jsonschema:"Skip range id from list_skip_sections"`
	DryRun  bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

func registerSkipSectionTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_skip_sections",
		Description: "List manual skip ranges for one archived video. " + skipProcessingNote + " Read-only.",
	}, listSkipSections(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "skip_section",
		Description: "Save a skip range for one archived video. start and end are seconds or HH:MM:SS. Overlapping ranges merge. " + skipProcessingNote + " A transcribe job reads the skip on its next claim, including one waiting to retry. Saved results stay unless trim is true. trim also deletes captions, chapters, speakers, sound events, visual samples, speech scores, and face samples inside the range. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, skipSection(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "remove_skip_section",
		Description: "Delete one skip range by zone_id from list_skip_sections. Saved captions, speakers, sound events, visual samples, and face samples stay. A partial transcript can fill the range again. A finished transcript is not reopened. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, removeSkipSection(dbc))
}

func listSkipSections(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listSkipSectionsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *listSkipSectionsArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		video, err := loadSkipVideo(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).ListProcessingDeadzones(ctx, video.ID)
		if err != nil {
			return nil, nil, err
		}
		sections := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			if row == nil || !(row.EndSeconds > row.StartSeconds) {
				continue
			}
			sections = append(sections, skipSectionView(row))
		}
		return jsonResult(map[string]any{"video_id": uuidString(video.ID), "sections": sections})
	}
}

func skipSection(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *skipSectionArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *skipSectionArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		start, end, err := skipBounds(in.Start, in.End)
		if err != nil {
			return nil, nil, err
		}
		if err = deadzone.Validate(start, end, 0); err != nil {
			return nil, nil, err
		}
		video, err := loadSkipVideo(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		duration := videoDurationSeconds(video)
		if duration > 0 {
			if err = deadzone.Validate(start, end, duration); err != nil {
				return nil, nil, err
			}
		}
		if in.DryRun {
			status := "would_skip"
			if in.Trim {
				status = "would_trim"
			}
			return jsonResult(dryRunBody(status, map[string]any{
				"video_id": uuidString(video.ID),
				"start":    start,
				"end":      end,
				"trim":     in.Trim,
			}))
		}
		if dbc == nil || dbc.Pool == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		q, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		if in.Trim {
			result, err := deadzone.Trim(ctx, q, video.ID, start, end, duration)
			if err != nil {
				return nil, nil, err
			}
			if err = tx.Commit(ctx); err != nil {
				return nil, nil, err
			}
			return jsonResult(map[string]any{
				"video_id":         uuidString(video.ID),
				"start":            result.Start,
				"end":              result.End,
				"start_clock":      deadzone.Clock(result.Start),
				"end_clock":        deadzone.Clock(result.End),
				"trimmed":          true,
				"captions_removed": result.CuesRemoved,
				"speakers_removed": result.TurnsRemoved,
				"chapters_removed": result.ChaptersRemoved,
				"events_removed":   result.EventsRemoved,
				"visual_removed":   result.VisualRemoved,
				"faces_removed":    result.FacesRemoved,
				"speech_removed":   result.SpeechRemoved,
				"message":          result.Notice(),
			})
		}
		saved, err := deadzone.Save(ctx, q, video.ID, start, end, duration)
		if err != nil {
			return nil, nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		body := skipSectionView(saved)
		body["video_id"] = uuidString(video.ID)
		body["trimmed"] = false
		body["message"] = "Transcription, chapters, speakers, sound events, visual search, and faces will skip " + deadzone.Clock(saved.StartSeconds) + "–" + deadzone.Clock(saved.EndSeconds) + "."
		return jsonResult(body)
	}
}

func removeSkipSection(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *removeSkipSectionArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *removeSkipSectionArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		zoneID, err := parseUUID(in.ZoneID)
		if err != nil || !zoneID.Valid {
			return nil, nil, fmt.Errorf("zone_id is required")
		}
		video, err := loadSkipVideo(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).ListProcessingDeadzones(ctx, video.ID)
		if err != nil {
			return nil, nil, err
		}
		var found *db.VideoProcessingDeadzone
		for _, row := range rows {
			if row != nil && row.ID == zoneID {
				found = row
				break
			}
		}
		if found == nil {
			return nil, nil, fmt.Errorf("that skip could not be found")
		}
		if in.DryRun {
			return jsonResult(dryRunBody("would_remove", map[string]any{
				"video_id": uuidString(video.ID),
				"zone_id":  uuidString(zoneID),
				"start":    found.StartSeconds,
				"end":      found.EndSeconds,
			}))
		}
		q, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		span, err := deadzone.Remove(ctx, q, video.ID, zoneID, videoDurationSeconds(video))
		if err != nil {
			return nil, nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"video_id":    uuidString(video.ID),
			"zone_id":     uuidString(zoneID),
			"start":       span.Start,
			"end":         span.End,
			"start_clock": deadzone.Clock(span.Start),
			"end_clock":   deadzone.Clock(span.End),
			"message":     "Removed the skip from " + deadzone.Clock(span.Start) + " to " + deadzone.Clock(span.End) + ". Saved results stay, including face samples already stored.",
		})
	}
}

func skipBounds(startArg, endArg any) (float64, float64, error) {
	start, err := parseRepairArg(startArg)
	if err != nil {
		return 0, 0, fmt.Errorf("start: %w", err)
	}
	end, err := parseRepairArg(endArg)
	if err != nil {
		return 0, 0, fmt.Errorf("end: %w", err)
	}
	return start, end, nil
}

func loadSkipVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID string) (*db.Video, error) {
	id, err := parseUUID(videoID)
	if err != nil {
		return nil, err
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	video, err := dbc.Queries(ctx).GetVideoByID(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return nil, fmt.Errorf("video not found")
		}
		return nil, err
	}
	if video == nil || !video.ID.Valid || video.Media == "metadata" {
		return nil, fmt.Errorf("video not found")
	}
	return video, nil
}

func videoDurationSeconds(video *db.Video) float64 {
	if video == nil || video.DurationSeconds == nil || *video.DurationSeconds <= 0 {
		return 0
	}
	return float64(*video.DurationSeconds)
}

func skipSectionView(row *db.VideoProcessingDeadzone) map[string]any {
	if row == nil {
		return map[string]any{}
	}
	return map[string]any{
		"id":          uuidString(row.ID),
		"start":       row.StartSeconds,
		"end":         row.EndSeconds,
		"start_clock": deadzone.Clock(row.StartSeconds),
		"end_clock":   deadzone.Clock(row.EndSeconds),
	}
}
