package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

type unlinkSpeakerPersonArgs struct {
	VideoID      string `json:"video_id" jsonschema:"Video UUID. Only this video's mapping is removed."`
	SpeakerLabel string `json:"speaker_label" jsonschema:"Diarized speaker label on this video, such as speaker_2"`
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"Report the mapping that would be removed and do not write"`
}

func registerUnlinkSpeakerTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "unlink_speaker_person",
		Description: "Remove one video's speaker-to-person mapping and any derived identity proposal for that label. Other videos are left unchanged. Writes an audit event. Requires mcp:write. dry_run writes nothing.",
	}, unlinkSpeakerPerson(dbc))
}

func unlinkSpeakerPerson(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *unlinkSpeakerPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return runUnlinkSpeakerPerson(dbc, nil, nil)
}

func runUnlinkSpeakerPerson(dbc *db.DatabaseConnection, unlink func(context.Context, pgtype.UUID, string, bool, pgtype.UUID) (speakeridentity.UnlinkResult, error), speakers func(context.Context, pgtype.UUID) ([]speakeridentity.VideoSpeaker, error)) func(context.Context, *mcpsdk.CallToolRequest, *unlinkSpeakerPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	production := unlink == nil && speakers == nil
	if unlink == nil {
		unlink = func(ctx context.Context, id pgtype.UUID, speaker string, dry bool, actor pgtype.UUID) (speakeridentity.UnlinkResult, error) {
			return speakeridentity.Unlink(ctx, dbc, speakeridentity.UnlinkInput{
				VideoID: id, Speaker: speaker, ActorID: actor, DryRun: dry,
			})
		}
	}
	if speakers == nil {
		speakers = func(ctx context.Context, id pgtype.UUID) ([]speakeridentity.VideoSpeaker, error) {
			return getVideoSpeakers(ctx, dbc, id)
		}
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *unlinkSpeakerPersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.VideoID) == "" || strings.TrimSpace(args.SpeakerLabel) == "" {
			return nil, nil, fmt.Errorf("video_id and speaker_label are required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil || !tok.UserID.Valid {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if production {
			if err = requireSpeakerDB(dbc); err != nil {
				return nil, nil, err
			}
			if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), id); err != nil {
				return nil, nil, err
			}
		}
		result, err := unlink(ctx, id, args.SpeakerLabel, args.DryRun, tok.UserID)
		if err != nil {
			return nil, nil, err
		}
		listed, err := speakers(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		label := result.Speaker
		if strings.TrimSpace(label) == "" {
			label = strings.TrimSpace(args.SpeakerLabel)
		}
		out := map[string]any{
			"video_id":             uuidString(id),
			"speaker_label":        label,
			"assignment":           speakerAssignment(listed, label),
			"person_id":            result.PersonID,
			"person":               result.Person,
			"dry_run":              args.DryRun,
			"wrote":                result.Wrote,
			"mappings_deleted":     result.MappingsDeleted,
			"proposals_deleted":    result.ProposalsDeleted,
			"auto_matches_deleted": result.AutoMatchesDeleted,
			"speakers":             listed,
		}
		if result.Wrote {
			out["audit_event"] = speakeridentity.EventSpeakerUnlinked
		}
		if args.DryRun {
			out["status"] = "would_unlink"
		}
		return jsonResult(out)
	}
}

// getVideoSpeakers lists this video's labels after a link change.
func getVideoSpeakers(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) ([]speakeridentity.VideoSpeaker, error) {
	return speakeridentity.ListVideoSpeakers(ctx, dbc, id)
}

func speakerAssignment(speakers []speakeridentity.VideoSpeaker, label string) string {
	for _, speaker := range speakers {
		if strings.EqualFold(strings.TrimSpace(speaker.Speaker), strings.TrimSpace(label)) {
			if speaker.Assignment != "" {
				return speaker.Assignment
			}
			if speaker.Assigned {
				return "assigned"
			}
			return "unassigned"
		}
	}
	return "unassigned"
}
