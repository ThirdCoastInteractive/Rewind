package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

type captionPreset struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	ShowCreatorID string              `json:"show_creator_id,omitempty"`
	Style         stitch.CaptionStyle `json:"style"`
	UpdatedAt     string              `json:"updated_at"`
}

type captionPresetListArgs struct {
	ShowCreatorID string `json:"show_creator_id,omitempty"`
}
type captionPresetArgs struct {
	ID                string              `json:"id,omitempty"`
	Name              string              `json:"name,omitempty"`
	ShowCreatorID     string              `json:"show_creator_id,omitempty"`
	ExpectedUpdatedAt string              `json:"expected_updated_at,omitempty"`
	Style             stitch.CaptionStyle `json:"style,omitempty"`
	DryRun            bool                `json:"dry_run,omitempty"`
}

func registerCaptionPresetTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_caption_presets", Description: "List your global and show-specific caption presets. Optionally filter to one show."}, listCaptionPresets(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "save_caption_preset", Description: "Create or update one of your caption presets, optionally scoped to a show. Update with id and expected_updated_at from list_caption_presets; dry_run validates without writing. Requires mcp:write."}, saveCaptionPreset(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_caption_preset", Description: "Delete one of your caption presets using expected_updated_at from list_caption_presets. dry_run previews without writing. Requires mcp:write."}, deleteCaptionPreset(dbc))
}

func listCaptionPresets(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *captionPresetListArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *captionPresetListArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		var scope any
		if a != nil && strings.TrimSpace(a.ShowCreatorID) != "" {
			id, err := parseUUID(a.ShowCreatorID)
			if err != nil {
				return nil, nil, err
			}
			scope = id
		}
		rows, err := sqlcQueries(dbc).TeaserCaptionPresetsListCaptionPresetsArgs(ctx, tok.UserID, scope)
		if err != nil {
			return nil, nil, err
		}
		out := make([]captionPreset, 0)
		for _, sqlcRow := range rows {
			var p captionPreset
			var scopeID *string
			var raw []byte
			if err := func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&p.ID, sqlcRow.ID); err != nil {
					return err
				}
				if err := sqlcAssign(&p.Name, sqlcRow.Name); err != nil {
					return err
				}
				if err := sqlcAssign(&scopeID, sqlcRow.ShowCreatorID); err != nil {
					return err
				}
				if err := sqlcAssign(&raw, sqlcRow.Style); err != nil {
					return err
				}
				if err := sqlcAssign(&p.UpdatedAt, sqlcRow.UpdatedAt); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				return nil, nil, err
			}
			if scopeID != nil {
				p.ShowCreatorID = *scopeID
			}
			if err := json.Unmarshal(raw, &p.Style); err != nil {
				return nil, nil, err
			}
			out = append(out, p)
		}
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"presets": out})
	}
}

func saveCaptionPreset(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *captionPresetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *captionPresetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if a == nil {
			return nil, nil, fmt.Errorf("name and style are required")
		}
		name := strings.TrimSpace(a.Name)
		if len(name) < 1 || len(name) > 80 {
			return nil, nil, fmt.Errorf("name must be 1-80 characters")
		}
		style := a.Style
		if err := stitch.ValidateCaptionStyle(style); err != nil {
			return nil, nil, err
		}
		if style.Font != "" {
			if !stitch.CaptionFontKnown(style.Font) {
				return nil, nil, stitch.UnknownCaptionFontError(style.Font)
			}
			style.Font = stitch.CanonicalCaptionFont(style.Font)
		}
		var scope any
		if strings.TrimSpace(a.ShowCreatorID) != "" {
			id, err := parseUUID(a.ShowCreatorID)
			if err != nil {
				return nil, nil, err
			}
			scope = id
			valid, err := stitch.ValidateCaptionPresetShow(ctx, dbc, id)
			if err != nil {
				return nil, nil, err
			}
			if !valid {
				return nil, nil, fmt.Errorf("show not found or cannot be used as a show")
			}
		}
		raw, err := json.Marshal(style)
		if err != nil {
			return nil, nil, err
		}
		var id, updatedAt string
		if a.ID != "" {
			presetID, err := parseUUID(a.ID)
			if err != nil {
				return nil, nil, err
			}
			err = func() error {
				v, err := sqlcQueries(dbc).TeaserCaptionPresetsSaveCaptionPresetArgs(ctx, presetID, tok.UserID)
				if err != nil {
					return err
				}
				if v == nil {
					return err
				}
				if err = sqlcAssign(&id, v.ID); err != nil {
					return err
				}
				if err = sqlcAssign(&updatedAt, v.UpdatedAt); err != nil {
					return err
				}
				return nil
			}()
		} else {
			err = func() error {
				v, err := sqlcQueries(dbc).TeaserCaptionPresetsSaveCaptionPreset2Args(ctx, tok.UserID, scope, name)
				if err != nil {
					return err
				}
				if v == nil {
					return err
				}
				if err = sqlcAssign(&id, v.ID); err != nil {
					return err
				}
				if err = sqlcAssign(&updatedAt, v.UpdatedAt); err != nil {
					return err
				}
				return nil
			}()
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, err
		}
		exists := err == nil
		if exists && a.ExpectedUpdatedAt == "" {
			return nil, nil, fmt.Errorf("expected_updated_at is required to update a caption preset")
		}
		if exists && updatedAt != a.ExpectedUpdatedAt {
			return nil, nil, fmt.Errorf("caption preset changed; reload it before saving")
		}
		if !exists && a.ID != "" {
			return nil, nil, fmt.Errorf("caption preset not found")
		}
		if !exists && a.ExpectedUpdatedAt != "" {
			return nil, nil, fmt.Errorf("caption preset changed; reload it before saving")
		}
		var collision bool
		if err := func() error {
			v, err := sqlcQueries(dbc).TeaserCaptionPresetsSaveCaptionPreset3Args(ctx, tok.UserID, scope, name, nullablePresetID(id, exists))
			if err != nil {
				return err
			}
			if err = sqlcAssign(&collision, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, nil, err
		}
		if collision {
			return nil, nil, fmt.Errorf("another caption preset already uses that name in this scope")
		}
		if a.DryRun {
			return jsonResult(map[string]any{"dry_run": true, "id": id, "name": name, "show_creator_id": a.ShowCreatorID, "style": style, "expected_updated_at": updatedAt, "will_create": !exists})
		}
		if exists {
			err = func() error {
				v, err := sqlcQueries(dbc).TeaserCaptionPresetsSaveCaptionPreset4Args(ctx, id, tok.UserID, scope, name, raw, a.ExpectedUpdatedAt)
				if err != nil {
					return err
				}
				if v == nil {
					return err
				}
				if err = sqlcAssign(&id, v.ID); err != nil {
					return err
				}
				if err = sqlcAssign(&updatedAt, v.UpdatedAt); err != nil {
					return err
				}
				return nil
			}()
		} else {
			err = func() error {
				v, err := sqlcQueries(dbc).TeaserCaptionPresetsSaveCaptionPreset5Args(ctx, tok.UserID, scope, name, raw)
				if err != nil {
					return err
				}
				if v == nil {
					return err
				}
				if err = sqlcAssign(&id, v.ID); err != nil {
					return err
				}
				if err = sqlcAssign(&updatedAt, v.UpdatedAt); err != nil {
					return err
				}
				return nil
			}()
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, fmt.Errorf("caption preset changed or name already exists; reload the preset list")
		}
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"dry_run": false, "id": id, "name": name, "show_creator_id": a.ShowCreatorID, "style": style, "updated_at": updatedAt})
	}
}

func nullablePresetID(id string, exists bool) any {
	if !exists {
		return nil
	}
	return id
}

func deleteCaptionPreset(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *captionPresetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *captionPresetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if a == nil || strings.TrimSpace(a.ID) == "" {
			return nil, nil, fmt.Errorf("id is required")
		}
		id, err := parseUUID(a.ID)
		if err != nil {
			return nil, nil, err
		}
		var name, updatedAt string
		if err := func() error {
			v, err := sqlcQueries(dbc).TeaserCaptionPresetsDeleteCaptionPresetArgs(ctx, id, tok.UserID)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&name, v.Name); err != nil {
				return err
			}
			if err = sqlcAssign(&updatedAt, v.UpdatedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, nil, fmt.Errorf("caption preset not found")
		}
		if a.ExpectedUpdatedAt == "" {
			return nil, nil, fmt.Errorf("expected_updated_at is required to delete a caption preset")
		}
		if updatedAt != a.ExpectedUpdatedAt {
			return nil, nil, fmt.Errorf("caption preset changed; reload it before deleting")
		}
		if a.DryRun {
			return jsonResult(map[string]any{"dry_run": true, "id": a.ID, "name": name, "deleted": false, "expected_updated_at": updatedAt})
		}
		tag, err := sqlcQueries(dbc).TeaserCaptionPresetsDeleteCaptionPreset2Args(ctx, id, tok.UserID, a.ExpectedUpdatedAt)
		if err != nil {
			return nil, nil, err
		}
		if tag != 1 {
			return nil, nil, fmt.Errorf("caption preset not found")
		}
		return jsonResult(map[string]any{"dry_run": false, "id": a.ID, "name": name, "deleted": true})
	}
}
