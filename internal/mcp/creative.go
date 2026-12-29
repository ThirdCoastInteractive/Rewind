package mcp

import (
	"context"
	"errors"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type productionRead struct {
	ProjectID string `json:"project_id,omitempty"`
	Revision  int64  `json:"revision,omitempty"`
	History   bool   `json:"history,omitempty"`
	ItemID    string `json:"item_id,omitempty"`
}
type productionChange struct {
	ProjectID string          `json:"project_id,omitempty"`
	Change    creative.Change `json:"change"`
}
type productionAction struct {
	ProjectID string         `json:"project_id"`
	Action    string         `json:"action"`
	Params    map[string]any `json:"params,omitempty"`
}

func productionService(ctx context.Context, dbc *db.DatabaseConnection) (creative.Service, error) {
	tok := tokenFrom(ctx)
	if tok == nil || !tok.UserID.Valid {
		return creative.Service{}, errors.New("authentication required")
	}
	tenant, scoped, err := workspaceTenant(ctx)
	if err != nil {
		return creative.Service{}, err
	}
	if !scoped {
		tenant = db.OSSTenant()
	}
	a := ActorFrom(ctx)
	allow := func(id string) bool {
		g := plugin.Guards()
		return g == nil || plugin.Auth() == nil || g.Allow(ctx, &plugin.Actor{TenantID: tenant.String(), UserID: tok.UserID.String()}, plugin.ActionVideoRead, id)
	}
	return creative.Service{DB: dbc, UserID: tok.UserID, TenantID: tenant, AllowVideo: allow, Actor: stitch.Actor{Kind: string(a.Kind), ID: a.ID, Name: a.ClientName}}, nil
}
func registerCreative(srv *sdk.Server, dbc *db.DatabaseConnection) {
	registerBranding(srv, dbc)
	sdk.AddTool(srv, &sdk.Tool{Name: "creative_inspect", Description: "List creative productions, approval counts, prioritized work and the creative_run action catalog. Provide project_id for the complete project, optionally item_id or revision. history=true lists 100 revisions before revision (omit for latest). All media times use microseconds."}, func(ctx context.Context, _ *sdk.CallToolRequest, a *productionRead) (*sdk.CallToolResult, any, error) {
		s, e := productionService(ctx, dbc)
		if e != nil {
			return nil, nil, e
		}
		if a.ProjectID == "" {
			rows, e := s.List(ctx)
			if e != nil {
				return nil, nil, e
			}
			return jsonResult(map[string]any{"projects": rows, "actions": creative.Catalog()})
		}
		if a.History {
			rows, e := s.History(ctx, a.ProjectID, a.Revision)
			if e != nil {
				return nil, nil, e
			}
			return jsonResult(rows)
		}
		p, e := s.Read(ctx, a.ProjectID, a.Revision)
		if e != nil {
			return nil, nil, e
		}
		if a.ItemID != "" {
			i, ok := p.Items[a.ItemID]
			if !ok {
				return nil, nil, errors.New("unknown item")
			}
			return jsonResult(map[string]any{"revision": p.Revision, "item": i})
		}
		return jsonResult(p)
	})
	sdk.AddTool(srv, &sdk.Tool{Name: "creative_apply", Description: "Create or atomically revise a production, including media, characters, shots, writing, music, branding, tasks and comments. For new projects omit project_id, pass change with name, expected_revision=0 and a unique operation_key. Otherwise pass current expected_revision. put replaces whole items with stable id, kind, name, refs, data and status (draft, proposed, approved, locked, rejected, superseded). delete takes IDs. restore copies a historical revision. dry_run previews without saving. Retry identical requests with the same key."}, func(ctx context.Context, _ *sdk.CallToolRequest, a *productionChange) (*sdk.CallToolResult, any, error) {
		if e := requireWrite(ctx); e != nil {
			return nil, nil, e
		}
		s, e := productionService(ctx, dbc)
		if e != nil {
			return nil, nil, e
		}
		p, e := s.Apply(ctx, a.ProjectID, a.Change)
		if e != nil {
			return nil, nil, e
		}
		return jsonResult(p)
	})
	sdk.AddTool(srv, &sdk.Tool{Name: "creative_run", Description: "Run a creative tool, including bounded media previews, sound analysis, reference sheets, generation, animatics and Stitch conversion. Call creative_inspect without project_id for action names, parameters and write requirements. For direct audio use action preview with params {source, start_us, duration_us}. Returned draft items need creative_apply unless the action saves them."}, func(ctx context.Context, _ *sdk.CallToolRequest, a *productionAction) (*sdk.CallToolResult, any, error) {
		s, e := productionService(ctx, dbc)
		if e != nil {
			return nil, nil, e
		}
		r, e := s.Run(ctx, a.ProjectID, a.Action, a.Params, requireWrite(ctx) == nil)
		if e != nil {
			return nil, nil, e
		}
		return productionResult(r)
	})
}
func registerBranding(srv *sdk.Server, dbc *db.DatabaseConnection) {
	sdk.AddTool(srv, &sdk.Tool{Name: "branding_search", Description: "Search all visible Creative productions by name, cue code, tags or show. Optional brand, show, role (end_card, intro, station_id, bumper, bed, logo, package), aspect, vocals, favorite, status and duration bounds in microseconds. Drafts are for audition only."}, func(ctx context.Context, _ *sdk.CallToolRequest, in *creative.BrandingQuery) (*sdk.CallToolResult, any, error) {
		s, e := productionService(ctx, dbc)
		if e != nil {
			return nil, nil, e
		}
		items, e := s.SearchBranding(ctx, *in)
		if e != nil {
			return nil, nil, e
		}
		return jsonResult(items)
	})
	sdk.AddTool(srv, &sdk.Tool{Name: "branding_inspect", Description: "Read the current asset_id and version with its production, approval, artwork, motion, guides, render, audio mode and separate cue. For ingest, use creative_run archive_media with the source project_id, media item id, expected_revision and retry=true to resume a failed job."}, func(ctx context.Context, _ *sdk.CallToolRequest, in *creative.BrandingSelection) (*sdk.CallToolResult, any, error) {
		s, e := productionService(ctx, dbc)
		if e != nil {
			return nil, nil, e
		}
		a, e := s.InspectBranding(ctx, *in)
		if e != nil {
			return nil, nil, e
		}
		return jsonResult(a)
	})
	type preview struct {
		AssetID string `json:"asset_id"`
		Version int64  `json:"version"`
		Part    string `json:"part,omitempty"`
	}
	sdk.AddTool(srv, &sdk.Tool{Name: "branding_preview", Description: "Audition the selected version with sound once (up to 120 seconds), or request part cue, artwork, thumbnail or waveform. No timeline changes."}, func(ctx context.Context, _ *sdk.CallToolRequest, in *preview) (*sdk.CallToolResult, any, error) {
		s, e := productionService(ctx, dbc)
		if e != nil {
			return nil, nil, e
		}
		r, e := s.PreviewBranding(ctx, creative.BrandingSelection{AssetID: in.AssetID, Version: in.Version}, in.Part)
		if e != nil {
			return nil, nil, e
		}
		return productionResult(r)
	})
	sdk.AddTool(srv, &sdk.Tool{Name: "branding_apply", Description: "Append or replace an approved rendered end card on target Stitch project_id. Supply expected_revision, asset_id, version, mode append or replace and a unique operation_key. Replacement requires a marked card or explicit final target_segment. Use dry_run first for the diff, end times in microseconds and blocking warnings. Retry an identical write with the same key. Undo with stitch_undo."}, func(ctx context.Context, _ *sdk.CallToolRequest, in *creative.BrandingApply) (*sdk.CallToolResult, any, error) {
		if e := requireWrite(ctx); e != nil {
			return nil, nil, e
		}
		s, e := productionService(ctx, dbc)
		if e != nil {
			return nil, nil, e
		}
		diff, e := s.ApplyBranding(ctx, *in)
		if e != nil {
			return nil, nil, e
		}
		return jsonResult(diff)
	})
}
func productionResult(r creative.Result) (*sdk.CallToolResult, any, error) {
	out, _, e := jsonResult(r.Value)
	if e != nil {
		return nil, nil, e
	}
	if len(r.Media) > 0 {
		var media sdk.Content
		switch {
		case strings.HasPrefix(r.MIME, "audio/"):
			media = &sdk.AudioContent{Data: r.Media, MIMEType: r.MIME}
		case strings.HasPrefix(r.MIME, "image/"):
			media = &sdk.ImageContent{Data: r.Media, MIMEType: r.MIME}
		default:
			media = &sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "rewind://creative/preview", MIMEType: r.MIME, Blob: r.Media}}
		}
		out.Content = append(out.Content, media)
	}
	return out, nil, nil
}
