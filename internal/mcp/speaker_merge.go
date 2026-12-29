package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

// The parent wires this into NewServer.
func registerMergeSpeakerTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "merge_speakers",
		Description: "Merge two speaker labels on one video. from and into are speaker ids on that video, such as speaker_3 and speaker_4. into stays the surviving label. When into has no person and from has one, that person moves to into. The from label is cleared so cues no longer show both names. Turns are not deleted. An unknown video is not found. Requires mcp:write. dry_run returns would_merge and writes nothing. A stored name is not proof of identity.",
	}, mergeSpeakers(dbc))
}

type mergeSpeakerArgs struct {
	VideoID string `json:"video_id" jsonschema:"Video UUID"`
	From    string `json:"from" jsonschema:"Speaker id to clear, such as speaker_3"`
	Into    string `json:"into" jsonschema:"Speaker id that survives, such as speaker_4"`
	DryRun  bool   `json:"dry_run,omitempty" jsonschema:"Return would_merge and do not write"`
}

type speakerMergeTag struct {
	DisplayName string
	PersonID    pgtype.UUID
	CreatorID   pgtype.UUID
	WikiTree    string
	WikiSlug    string
}

type speakerMergeLoaded struct {
	SourceFingerprint string
	TurnHash          string
	Turns             []analysistimeline.Turn
	Tags              map[string]speakerMergeTag
}

type speakerMergePlan struct {
	From        string
	Into        string
	PersonMoved bool
	Saves       []speakeridentity.SaveInput
}

func mergeSpeakers(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *mergeSpeakerArgs) (*mcpsdk.CallToolResult, any, error) {
	return runMergeSpeakers(dbc, nil, nil, nil)
}

func runMergeSpeakers(dbc *db.DatabaseConnection, video func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error), load func(context.Context, *db.Queries, pgtype.UUID) (speakerMergeLoaded, error), save func(context.Context, speakeridentity.SaveInput) (speakeridentity.State, error)) func(context.Context, *mcpsdk.CallToolRequest, *mergeSpeakerArgs) (*mcpsdk.CallToolResult, any, error) {
	real := video == nil || load == nil || save == nil
	if video == nil {
		video = func(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.Video, error) {
			return q.GetVideoByID(ctx, id)
		}
	}
	if load == nil {
		load = loadSpeakerMerge
	}
	if save == nil {
		save = func(ctx context.Context, in speakeridentity.SaveInput) (speakeridentity.State, error) {
			return speakeridentity.Save(ctx, dbc, in)
		}
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *mergeSpeakerArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		fromRaw := strings.TrimSpace(args.From)
		intoRaw := strings.TrimSpace(args.Into)
		if fromRaw == "" || intoRaw == "" {
			return nil, nil, fmt.Errorf("from and into are required")
		}
		if strings.EqualFold(fromRaw, intoRaw) {
			return nil, nil, fmt.Errorf("from and into are the same speaker")
		}
		var q *db.Queries
		if real {
			if err = requireSpeakerDB(dbc); err != nil {
				return nil, nil, err
			}
			q = dbc.Queries(ctx)
			if err = requireWorkspaceVideo(ctx, q, id); err != nil {
				return nil, nil, err
			}
		}
		found, err := video(ctx, q, id)
		if isNoRows(err) || (err == nil && found == nil) {
			return nil, nil, fmt.Errorf("not found")
		}
		if err != nil {
			return nil, nil, err
		}
		loaded, err := load(ctx, q, id)
		if err != nil {
			return nil, nil, err
		}
		fromLabel, fromOK := canonicalSpeakerLabel(loaded.Turns, fromRaw)
		intoLabel, intoOK := canonicalSpeakerLabel(loaded.Turns, intoRaw)
		if !fromOK || !intoOK {
			return nil, nil, fmt.Errorf("unknown speaker")
		}
		if strings.EqualFold(fromLabel, intoLabel) {
			return nil, nil, fmt.Errorf("from and into are the same speaker")
		}
		if loaded.SourceFingerprint == "" || loaded.TurnHash == "" {
			return nil, nil, fmt.Errorf("no speaker turns are saved for this video")
		}
		plan := planSpeakerMerge(fromLabel, intoLabel, loaded.Tags)
		fields := map[string]any{
			"video_id":     uuidString(id),
			"from":         plan.From,
			"into":         plan.Into,
			"person_moved": plan.PersonMoved,
		}
		if args.DryRun {
			return jsonResult(dryRunBody(wouldMerge, fields))
		}
		tok := tokenFrom(ctx)
		if tok == nil || !tok.UserID.Valid {
			return nil, nil, fmt.Errorf("authentication required")
		}
		// Save updates identity rows only. Speaker turns stay.
		for _, in := range plan.Saves {
			in.VideoID = id
			in.SourceFingerprint = loaded.SourceFingerprint
			in.TurnHash = loaded.TurnHash
			in.ActorID = tok.UserID
			if _, err = save(ctx, in); err != nil {
				return nil, nil, err
			}
		}
		return jsonResult(fields)
	}
}

func canonicalSpeakerLabel(turns []analysistimeline.Turn, speaker string) (string, bool) {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" {
		return "", false
	}
	for _, turn := range turns {
		label := strings.TrimSpace(turn.Speaker)
		if label != "" && strings.EqualFold(label, speaker) {
			return label, true
		}
	}
	return "", false
}

func speakerMergeTagFor(tags map[string]speakerMergeTag, label string) speakerMergeTag {
	if tags == nil {
		return speakerMergeTag{}
	}
	if tag, ok := tags[label]; ok {
		return tag
	}
	for key, tag := range tags {
		if strings.EqualFold(strings.TrimSpace(key), label) {
			return tag
		}
	}
	return speakerMergeTag{}
}

// planSpeakerMerge keeps into. A person moves only when into has none and from has one.
// The from label is cleared by an empty identity save. Turns are not part of the plan.
func planSpeakerMerge(fromLabel, intoLabel string, tags map[string]speakerMergeTag) speakerMergePlan {
	fromTag := speakerMergeTagFor(tags, fromLabel)
	intoTag := speakerMergeTagFor(tags, intoLabel)
	plan := speakerMergePlan{From: fromLabel, Into: intoLabel}
	if !intoTag.PersonID.Valid && fromTag.PersonID.Valid {
		display := strings.TrimSpace(intoTag.DisplayName)
		if display == "" {
			display = strings.TrimSpace(fromTag.DisplayName)
		}
		plan.PersonMoved = true
		plan.Saves = append(plan.Saves, speakeridentity.SaveInput{
			Speaker:     intoLabel,
			DisplayName: display,
			CreatorID:   intoTag.CreatorID,
			PersonID:    fromTag.PersonID,
			WikiTree:    intoTag.WikiTree,
			WikiSlug:    intoTag.WikiSlug,
		})
	}
	plan.Saves = append(plan.Saves, speakeridentity.SaveInput{Speaker: fromLabel})
	return plan
}

func loadSpeakerMerge(ctx context.Context, q *db.Queries, id pgtype.UUID) (speakerMergeLoaded, error) {
	state, err := speakeridentity.Load(ctx, q, id)
	if err != nil {
		return speakerMergeLoaded{}, err
	}
	loaded := speakerMergeLoaded{
		SourceFingerprint: state.SourceFingerprint,
		TurnHash:          state.TurnHash,
		Turns:             state.Turns,
		Tags:              map[string]speakerMergeTag{},
	}
	if state.SourceFingerprint == "" || state.TurnHash == "" {
		return loaded, nil
	}
	rows, err := q.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{
		VideoID: id, SourceFingerprint: state.SourceFingerprint, TurnHash: state.TurnHash,
	})
	if err != nil {
		return speakerMergeLoaded{}, err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		label := strings.TrimSpace(row.Speaker)
		if label == "" {
			continue
		}
		tag := speakerMergeTag{
			DisplayName: strings.TrimSpace(row.DisplayName),
			PersonID:    row.PersonID,
			CreatorID:   row.CreatorID,
		}
		if row.WikiTree != nil {
			tag.WikiTree = strings.TrimSpace(*row.WikiTree)
		}
		if row.WikiSlug != nil {
			tag.WikiSlug = strings.TrimSpace(*row.WikiSlug)
		}
		if tag.DisplayName == "" && row.PersonName != nil {
			tag.DisplayName = strings.TrimSpace(*row.PersonName)
		}
		loaded.Tags[label] = tag
	}
	return loaded, nil
}
