package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/stitch"
)

// parent wires this into NewServer.
func registerSpeakerSplitTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "split_by_speaker",
		Description: "Who spoke between start and end on one video. speaker is the diarization label. person_id is set when that label's tag has one. overlap is true when another speaker is talking at the same time. Overlaps are kept, not dropped. A range with no turns is an empty list. An unknown video is video not found. Does not create clips. " + speakerReadOnly,
	}, splitBySpeaker(dbc))
}

type speakerSplitArgs struct {
	VideoID string  `json:"video_id" jsonschema:"Video UUID"`
	Start   jsnum.F `json:"start" jsonschema:"Range start in seconds."`
	End     jsnum.F `json:"end" jsonschema:"Range end in seconds. Must be greater than start."`
}

type splitLoaded struct {
	turns  []stitch.SpeakerTurn
	people map[string]string
}

func splitBySpeaker(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *speakerSplitArgs) (*mcpsdk.CallToolResult, any, error) {
	return runSplitBySpeaker(dbc, nil, nil)
}

func runSplitBySpeaker(dbc *db.DatabaseConnection, video func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error), load func(context.Context, *db.Queries, pgtype.UUID) (splitLoaded, error)) func(context.Context, *mcpsdk.CallToolRequest, *speakerSplitArgs) (*mcpsdk.CallToolResult, any, error) {
	real := video == nil || load == nil
	if video == nil {
		video = func(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.Video, error) {
			return q.GetVideoByID(ctx, id)
		}
	}
	if load == nil {
		load = loadSpeakerSplit
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *speakerSplitArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if float64(args.End) <= float64(args.Start) {
			return nil, nil, fmt.Errorf("end must be greater than start")
		}
		var q *db.Queries
		if real {
			if err = requireSpeakerDB(dbc); err != nil {
				return nil, nil, err
			}
			q = dbc.Queries(ctx)
		}
		found, err := video(ctx, q, id)
		if err = requireSpeakerVideo(found, err); err != nil {
			return nil, nil, err
		}
		if real {
			if err = requireWorkspaceVideo(ctx, q, id); err != nil {
				return nil, nil, err
			}
		}
		loaded, err := load(ctx, q, id)
		if err != nil {
			return nil, nil, err
		}
		spans := stitch.SplitBySpeaker(loaded.turns, loaded.people, float64(args.Start), float64(args.End))
		if spans == nil {
			spans = []stitch.SpokenSpan{}
		}
		return jsonResult(map[string]any{
			"video_id": uuidString(id),
			"segments": spans,
		})
	}
}

// loadSpeakerSplit reuses speakeridentity.Load for the saved turns.
// Person ids come from the current tag rows; a tag without one keeps the label.
func loadSpeakerSplit(ctx context.Context, q *db.Queries, id pgtype.UUID) (splitLoaded, error) {
	state, err := speakeridentity.Load(ctx, q, id)
	if err != nil {
		return splitLoaded{}, err
	}
	turns := make([]stitch.SpeakerTurn, 0, len(state.Turns))
	for _, turn := range state.Turns {
		turns = append(turns, stitch.SpeakerTurn{Start: turn.Start, End: turn.End, Speaker: turn.Speaker})
	}
	people := map[string]string{}
	if state.SourceFingerprint == "" || state.TurnHash == "" {
		return splitLoaded{turns: turns, people: people}, nil
	}
	rows, err := q.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{
		VideoID: id, SourceFingerprint: state.SourceFingerprint, TurnHash: state.TurnHash,
	})
	if err != nil {
		return splitLoaded{}, err
	}
	for _, row := range rows {
		if row == nil || !row.PersonID.Valid {
			continue
		}
		label := strings.TrimSpace(row.Speaker)
		if label == "" {
			continue
		}
		people[label] = uuidString(row.PersonID)
	}
	return splitLoaded{turns: turns, people: people}, nil
}
