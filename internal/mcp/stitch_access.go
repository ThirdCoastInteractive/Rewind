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
	"thirdcoast.systems/rewind/internal/stitch"
)

type stitchShareArgs struct {
	ProjectID string `json:"project_id"`
	Username  string `json:"username"`
}

type stitchAccessListArgs struct {
	ProjectID string `json:"project_id"`
}

func registerStitchAccessTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "share_stitch_project", Description: "Grant a user editor access to a stitch project you own. Editors can open, edit, export, and file the project. They cannot delete it or change the owner. Idempotent. Requires mcp:write."}, shareStitchProject(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "unshare_stitch_project", Description: "Revoke editor access to a stitch project you own. Requires mcp:write."}, unshareStitchProject(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_stitch_access", Description: "List the owner and editors for a stitch project you own or can edit."}, listStitchAccess(dbc))
}

func stitchProjectOwner(ctx context.Context, q *db.Queries, projectID, caller pgtype.UUID) (pgtype.UUID, error) {
	createdBy, err := q.StitchProjectCreatedBy(ctx, projectID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, fmt.Errorf("project not found")
		}
		return pgtype.UUID{}, err
	}
	if !createdBy.Valid || createdBy.Bytes != caller.Bytes {
		return pgtype.UUID{}, fmt.Errorf("project not found")
	}
	return createdBy, nil
}

func shareStitchProject(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchShareArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchShareArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if a == nil || strings.TrimSpace(a.Username) == "" {
			return nil, nil, fmt.Errorf("username is required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		createdBy, err := stitchProjectOwner(ctx, q, id, tok.UserID)
		if err != nil {
			return nil, nil, err
		}
		user, err := q.SelectUserByUserName(ctx, strings.TrimSpace(a.Username))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, fmt.Errorf("user not found")
			}
			return nil, nil, err
		}
		if user == nil {
			return nil, nil, fmt.Errorf("user not found")
		}
		if err := stitch.ValidateEditorGrantTarget(tok.UserID, createdBy, user.ID); err != nil {
			return nil, nil, err
		}
		if err := q.InsertStitchEditorGrant(ctx, &db.InsertStitchEditorGrantParams{ProjectID: id, UserID: user.ID}); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"project_id": id.String(), "username": user.UserName, "role": "editor"})
	}
}

func unshareStitchProject(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchShareArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchShareArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if a == nil || strings.TrimSpace(a.Username) == "" {
			return nil, nil, fmt.Errorf("username is required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if _, err := stitchProjectOwner(ctx, q, id, tok.UserID); err != nil {
			return nil, nil, err
		}
		user, err := q.SelectUserByUserName(ctx, strings.TrimSpace(a.Username))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, fmt.Errorf("user not found")
			}
			return nil, nil, err
		}
		if user == nil {
			return nil, nil, fmt.Errorf("user not found")
		}
		if err := q.DeleteStitchEditorGrant(ctx, &db.DeleteStitchEditorGrantParams{ProjectID: id, UserID: user.ID}); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"project_id": id.String(), "username": user.UserName, "role": "editor", "revoked": true})
	}
}

func listStitchAccess(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchAccessListArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchAccessListArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if a == nil {
			return nil, nil, fmt.Errorf("project_id is required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		ownerID, err := stitch.NewStore(dbc).ResolveOwner(ctx, tok.UserID, id)
		if err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		owner, err := q.SelectUserByID(ctx, ownerID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, fmt.Errorf("project not found")
			}
			return nil, nil, err
		}
		if owner == nil {
			return nil, nil, fmt.Errorf("project not found")
		}
		editors, err := q.ListStitchProjectEditors(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if editors == nil {
			editors = []string{}
		}
		return jsonResult(map[string]any{"project_id": id.String(), "owner": owner.UserName, "editors": editors})
	}
}
