package mcp

import (
	"context"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

type alternateArgs struct {
	ProjectID      string `json:"project_id"`
	ProposalDigest string `json:"proposal_digest,omitempty"`
	UserApproval   string `json:"user_approval,omitempty"`
}

func registerAlternateCut(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_confirm_overlap", Description: "Inspect a pending alternate cut with project_id alone. Only after the user explicitly approves this overlap, supply the exact proposal_digest and their approval text as user_approval to apply that edit. Logs the agent and approval. Never retries stitch_apply, approves upload, or permits duplicates."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *alternateArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		store := stitch.NewStore(dbc)
		if a.ProposalDigest == "" && a.UserApproval == "" {
			if _, err := store.ResolveOwner(ctx, tok.UserID, id); err != nil {
				return nil, nil, err
			}
			row, err := dbc.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: id, UserID: tok.UserID})
			if err != nil {
				return nil, nil, err
			}
			p, err := stitch.ReadAlternate(row)
			if err != nil {
				return nil, nil, fmt.Errorf("no current pending edit")
			}
			preview, err := store.DryRun(ctx, tok.UserID, id, p.Revision, p.Operations)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(map[string]any{"project_id": a.ProjectID, "title": row.Title, "revision": p.Revision, "note_version": p.NoteVersion, "summary": p.Summary, "proposal_digest": p.Digest, "overlap_project_id": p.Other.String(), "overlap_us": p.OverlapUS, "duration_us": stitch.DocumentEndUS(preview.Document), "segments": preview.Document.Segments, "caption_count": len(preview.Document.Captions)})
		}
		if len(a.ProposalDigest) != 64 || strings.TrimSpace(a.UserApproval) == "" {
			return nil, nil, fmt.Errorf("proposal_digest and user_approval are both required")
		}
		ac := ActorFrom(ctx)
		r, err := store.ConfirmAlternate(ctx, tok.UserID, id, stitch.Actor{Kind: string(ac.Kind), ID: ac.ID, Name: ac.ClientName}, a.ProposalDigest, a.UserApproval)
		if err != nil {
			if result, data, callErr, ok := stitchToolRefusal(err); ok {
				return result, data, callErr
			}
			return nil, nil, err
		}
		return jsonResult(stitchResult(r))
	})
}
