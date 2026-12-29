package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/showseg"
)

type showSegmentArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID"`
}

type showSegmentResult struct {
	VideoID  string               `json:"video_id"`
	CueCount int                  `json:"cue_count"`
	Labels   []showseg.RangeLabel `json:"labels"`
	showseg.Result
	Coverage string `json:"coverage,omitempty"`
}

// registerShowSegmentTools registers transcript-only show segmentation.
// The server owns registration order; this function does not edit server.go.
func registerShowSegmentTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "suggest_show_segments",
		Description: "Segment a long show from transcript cues and silence when context windows are missing. Excludes one leading intro song package and extends that intro through opening music, capped at 15 minutes. Skips a leading ad read. Labels ranges as talk, music, lyrics, credits, or ad_read. A missing sound-event set is not an error. Does not invent timestamps and does not render.",
	}, suggestShowSegments(dbc))
}

func suggestShowSegments(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *showSegmentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *showSegmentArgs) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("a database is required")
		}
		id, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), id); err != nil {
			return nil, nil, err
		}
		var raw []byte
		err = func() error {
			v, err := sqlcQueries(dbc).ShowSegmentsSuggestShowSegmentsArgs(ctx, id)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&raw, v); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return showSegmentsWithoutCues(uuidString(id))
			}
			return nil, nil, err
		}
		if len(raw) == 0 || string(raw) == "null" {
			return showSegmentsWithoutCues(uuidString(id))
		}
		cues, err := decodeTranscriptCues(raw)
		if err != nil {
			return nil, nil, err
		}
		if len(cues) == 0 {
			return showSegmentsWithoutCues(uuidString(id))
		}
		sounds, err := loadShowSounds(ctx, dbc, id)
		if err != nil {
			return nil, nil, err
		}
		detected := showseg.ApplyLabels(showseg.Detect(cues), cues, sounds)
		if detected.Segments == nil {
			detected.Segments = []showseg.Segment{}
		}
		labels := showseg.LabelRanges(cues, sounds)
		if labels == nil {
			labels = []showseg.RangeLabel{}
		}
		return jsonResult(showSegmentResult{
			VideoID:  uuidString(id),
			CueCount: len(cues),
			Labels:   labels,
			Result:   detected,
		})
	}
}

func showSegmentsWithoutCues(videoID string) (*mcpsdk.CallToolResult, any, error) {
	return jsonResult(showSegmentResult{
		VideoID:  videoID,
		CueCount: 0,
		Labels:   []showseg.RangeLabel{},
		Result:   showseg.Result{Segments: []showseg.Segment{}},
		Coverage: "no transcript cues for this video",
	})
}

func loadShowSounds(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) ([]showseg.SoundSpan, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, nil
	}
	return loadShowSoundsQ(ctx, dbc.Queries(ctx), id)
}

func loadShowSoundsQ(ctx context.Context, q *db.Queries, id pgtype.UUID) ([]showseg.SoundSpan, error) {
	if q == nil {
		return nil, nil
	}
	set, err := q.GetLatestAudioEventSet(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	if set == nil || strings.TrimSpace(set.Status) != "succeeded" {
		return nil, nil
	}
	rows, err := q.ListMediaEventsForSet(ctx, set.ID)
	if err != nil {
		return nil, err
	}
	sounds := make([]showseg.SoundSpan, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.EndTs <= row.StartTs {
			continue
		}
		sounds = append(sounds, showseg.SoundSpan{Start: row.StartTs, End: row.EndTs, Kind: row.Kind})
	}
	return sounds, nil
}

// rangeLabels labels one video from its transcript and sound events.
// A missing transcript returns nil labels and no error.
func rangeLabels(ctx context.Context, q *db.Queries, id pgtype.UUID) ([]showseg.RangeLabel, error) {
	if q == nil {
		return nil, nil
	}
	row, err := q.GetVideoTranscript(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	if row == nil || len(row.Cues) == 0 {
		return nil, nil
	}
	cues, err := decodeTranscriptCues(row.Cues)
	if err != nil {
		return nil, err
	}
	sounds, err := loadShowSoundsQ(ctx, q, id)
	if err != nil {
		return nil, err
	}
	return showseg.LabelRanges(cues, sounds), nil
}
