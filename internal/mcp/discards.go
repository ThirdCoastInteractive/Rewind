package mcp

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/discarditem"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/stitch"
)

type discardArgs struct {
	SourceVideoID string   `json:"source_video_id,omitempty"`
	Type          string   `json:"type"`
	ItemIdentity  string   `json:"item_identity"`
	Start         *jsnum.F `json:"start,omitempty"`
	End           *jsnum.F `json:"end,omitempty"`
	Reason        string   `json:"reason"`
}

type listDiscardsArgs struct {
	SourceVideoID string `json:"source_video_id"`
	ProjectID     string `json:"project_id,omitempty"`
}
type restoreDiscardArgs struct {
	ID string `json:"id"`
}

// registerDiscardTools exposes durable discard records to authenticated MCP clients.
func registerDiscardTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "discard", Description: "Record a required-reason discard. For clip use its clip UUID; for segment or layout use projectUUID#segmentID; for a whole project use its project UUID. Rewind resolves the stored source range and layout identity. For a moment provide source_video_id, start, and end. The authenticated caller is recorded as the author."}, discardMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_discards", Description: "List durable discarded items for a source video, including reason, author, and time. For a shared project, provide project_id to list records in that project's owner scope."}, listDiscardsMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "undiscard", Description: "Restore a discarded item. Human identity is derived from trusted authentication; bot callers are refused."}, undiscardMCP(dbc))
}

func discardMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *discardArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *discardArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			return nil, nil, fmt.Errorf("discard input is required")
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		typ, identity, reason := strings.TrimSpace(a.Type), strings.TrimSpace(a.ItemIdentity), strings.TrimSpace(a.Reason)
		if identity == "" {
			return nil, nil, fmt.Errorf("item_identity is required")
		}
		if reason == "" {
			return nil, nil, fmt.Errorf("reason is required")
		}
		resolvedItems := []discarditem.Resolved{}
		var source pgtype.UUID
		if typ == "moment" {
			var err error
			source, err = parseUUID(a.SourceVideoID)
			if err != nil {
				return nil, nil, err
			}
			if a.Start == nil || a.End == nil {
				return nil, nil, fmt.Errorf("moment discards require start and end")
			}
			start, end := float64(*a.Start), float64(*a.End)
			if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) || start < 0 || end <= start || end > float64(math.MaxInt64)/1e6 {
				return nil, nil, fmt.Errorf("invalid time range")
			}
			resolved := discarditem.Resolved{ItemIdentity: identity, SourceVideoID: uuid.UUID(source.Bytes), StartUS: int64(start * 1e6), EndUS: int64(end * 1e6)}
			if resolved.StartUS < 0 || resolved.EndUS <= resolved.StartUS {
				return nil, nil, fmt.Errorf("invalid time range")
			}
			resolvedItems = append(resolvedItems, resolved)
		} else if typ == "project" {
			if _, err := uuid.Parse(identity); err != nil {
				return nil, nil, fmt.Errorf("project item_identity must be a project UUID")
			}
		}
		_, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		if typ != "moment" {
			resolvedItems, err = discarditem.ResolveStoredTx(ctx, tx, dbc, tok.UserID, typ, identity)
			if err != nil {
				return nil, nil, err
			}
		}
		if len(resolvedItems) == 0 {
			return nil, nil, fmt.Errorf("discard item has no source ranges")
		}
		sources := make([]uuid.UUID, 0, len(resolvedItems))
		for _, resolved := range resolvedItems {
			video := pgtype.UUID{Bytes: resolved.SourceVideoID, Valid: true}
			if a.SourceVideoID != "" && !strings.EqualFold(a.SourceVideoID, resolved.SourceVideoID.String()) {
				return nil, nil, fmt.Errorf("source_video_id does not match the stored item")
			}
			if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), video); err != nil {
				return nil, nil, err
			}
			sources = append(sources, resolved.SourceVideoID)
		}
		svc := discard.New(dbc.Pool)
		if err = svc.LockSources(ctx, tx, sources); err != nil {
			return nil, nil, err
		}
		actor := ActorFrom(ctx)
		created := make([]string, 0, len(resolvedItems))
		for _, resolved := range resolvedItems {
			ownerID := resolved.OwnerID
			if ownerID == "" {
				ownerID = tok.UserID.String()
			}
			id, createErr := svc.Create(ctx, tx, discard.Item{Type: typ, ItemIdentity: resolved.ItemIdentity, SourceVideoID: resolved.SourceVideoID, StartUS: resolved.StartUS, EndUS: resolved.EndUS, LayoutIdentity: resolved.LayoutIdentity, Reason: reason, OwnerID: ownerID, AuthorID: actor.ID, AuthorName: actor.ClientName, AuthorKind: discard.Bot})
			if createErr != nil {
				return nil, nil, createErr
			}
			created = append(created, id.String())
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"ids": created, "type": typ, "item_identity": identity, "reason": reason, "author": actor.ID})
	}
}

func listDiscardsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listDiscardsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *listDiscardsArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			return nil, nil, fmt.Errorf("source_video_id is required")
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		source, err := parseUUID(a.SourceVideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), source); err != nil {
			return nil, nil, err
		}
		ownerID := tok.UserID
		if strings.TrimSpace(a.ProjectID) != "" {
			projectID, parseErr := parseUUID(a.ProjectID)
			if parseErr != nil {
				return nil, nil, parseErr
			}
			ownerID, err = stitch.NewStore(dbc).ResolveOwner(ctx, tok.UserID, projectID)
			if err != nil {
				return nil, nil, err
			}
		}
		rows, err := discard.New(dbc.Pool).List(ctx, ownerID.String(), uuid.UUID(source.Bytes))
		if err != nil {
			return nil, nil, err
		}
		items := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			items = append(items, map[string]any{"id": row.ID.String(), "type": row.Type, "item_identity": row.ItemIdentity, "source_video_id": row.SourceVideoID.String(), "start_us": row.StartUS, "end_us": row.EndUS, "layout_identity": row.LayoutIdentity, "reason": row.Reason, "author_id": row.AuthorID, "author_name": row.AuthorName, "author_kind": row.AuthorKind, "created_at": row.CreatedAt, "restored_at": row.RestoredAt, "restored_by": row.RestoredBy})
		}
		return jsonResult(map[string]any{"source_video_id": a.SourceVideoID, "discards": items})
	}
}

func undiscardMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *restoreDiscardArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *restoreDiscardArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			return nil, nil, fmt.Errorf("discard id is required")
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		actor := ActorFrom(ctx)
		if actor.Kind != ActorUser {
			return nil, nil, fmt.Errorf("undiscard requires a trusted human identity")
		}
		id, err := parseUUID(a.ID)
		if err != nil {
			return nil, nil, err
		}
		_, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		err = discard.New(dbc.Pool).Restore(ctx, tx, uuid.UUID(id.Bytes), tok.UserID.String(), discard.Author{ID: actor.ID, Name: actor.ClientName, Kind: discard.Human})
		if err != nil {
			return nil, nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"id": a.ID, "restored": true})
	}
}
