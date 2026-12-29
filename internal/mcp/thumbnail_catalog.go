package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/imagegen"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbs"
)

const describeThumbnailEditorDescription = "Read-only thumbnail editor catalog. yt and long use split and subject_big; short uses stack916. Saved presets come from list_thumb_styles. Masks use cut_thumbnail_background. Bobblehead uses set_thumbnail_bobblehead. Pop uses set_thumbnail_pop. Looks use set_thumbnail_grade, set_thumbnail_border, set_thumbnail_vignette, set_thumbnail_tilt, and set_thumbnail_shadow. Clipart uses search_clipart and add_thumbnail_sticker. SVG drawings stay vector until the cover JPEG is encoded. Worked calls are list_thumbnail_examples."

const listThumbStylesDescription = "Read-only thumbnail styles. Built-ins include kino, kino.jer, and lemonparty. Each item includes inherits when the style has a parent. Omit project_id for built-ins only. Set project_id to include that owner's saved presets."

// listThumbStyleArgs selects built-in presets or one owner's saved presets.
type listThumbStyleArgs struct {
	ProjectID string `json:"project_id,omitempty" jsonschema:"Stitch project UUID. Omit it to list the built-in presets. Set it to include that owner's saved presets."`
}

// registerThumbnailCatalogTools publishes the read-only thumbnail editor catalog.
// A nil service still registers both tools. Saved presets error until a service is set.
func registerThumbnailCatalogTools(srv *mcpsdk.Server, service *thumbs.Service) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "describe_thumbnail_editor", Description: describeThumbnailEditorDescription}, describeThumbnailEditor)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_thumb_styles", Description: listThumbStylesDescription}, listThumbStyles(service))
}

func describeThumbnailEditor(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
	if err := requireThumbnailRead(ctx); err != nil {
		return nil, nil, err
	}
	return jsonResult(map[string]any{
		"sizes": []map[string]any{
			{"size": "yt", "width": 1280, "height": 720, "layouts": []string{"split", "subject_big"}},
			{"size": "long", "width": 1920, "height": 1080, "layouts": []string{"split", "subject_big"}},
			{"size": "short", "width": 1080, "height": 1920, "layouts": []string{"stack916"}},
		},
		"layouts": map[string]any{
			"split":       "2-shot split",
			"subject_big": "subject full-bleed plus a host picture-in-picture box",
			"stack916":    "9:16 stack with a host inset",
			"rules":       "split and subject_big are illegal on short, and stack916 requires short",
		},
		"builtin_styles": []string{"default", "kino", "kino.jer", "lemonparty"},
		"saved_presets":  "Saved presets come from list_thumb_styles.",
		"masks": map[string]any{
			"values":  []string{"face", "subject"},
			"tool":    "cut_thumbnail_background",
			"subject": "subject is refused when no stored subject mask exists",
		},
		"pop": map[string]any{
			"values": []string{"sticker", "shout", "float", "pile"},
			"tool":   "set_thumbnail_pop",
			"shout":  "shout adds one accent bar behind the frame",
			"pile":   "pile uses three frame layers at head scales 1, 1.45, and 1.9",
		},
		"bobblehead": map[string]any{
			"tool":       "set_thumbnail_bobblehead",
			"head_scale": "head_scale omitted defaults to 1.85. 0 or 1 turns it off. Otherwise 1.15 to 2.4.",
			"body_scale": "body_scale is 0 (off) or 0.6 to 1",
			"face_index": "face_index optional, omit for the largest face",
		},
		"anchors":          []string{"left_panel", "right_panel", "face_box", "fill", "center"},
		"place_anchor":     "place.anchor is left_panel, right_panel, face_box, fill, or center",
		"text_colour_keys": []string{"fill", "fill2", "box", "accent"},
		"layer_types":      []string{"frame", "text", "bar", "svg", "plate", "clipart"},
		"image_gen":        imagegen.Readiness(),
		"library": map[string]any{
			"save":    "save_library_asset",
			"plates":  "add_thumbnail_plate",
			"clipart": "add_thumbnail_clipart",
			"note":    "Saving a library asset does not select a thumbnail or publish a video.",
		},
		"clipart": map[string]any{
			"source":  "freesvg",
			"search":  "search_clipart",
			"add":     "add_thumbnail_sticker",
			"rotate":  "degrees from -6 to 8. 0 is upright.",
			"limit":   "at most 8 svg layers",
			"storage": "The drawing stays SVG until the cover JPEG is encoded. The spec stores svg_source and svg_id, not the file.",
		},
		"workflow": "create_thumbnail (size, layout, style key) then set_thumbnail_frame / add_thumbnail_layer / set_thumbnail_text / the effect tools, then render_thumbnail, then set_project_thumbnail. make_thumbnail is the 1280x720 compatibility alias and can place subject_big; short stack916 covers use create_thumbnail.",
		"looks": map[string]any{
			"tools": []string{
				"set_thumbnail_grade",
				"set_thumbnail_border",
				"set_thumbnail_vignette",
				"set_thumbnail_tilt",
				"set_thumbnail_shadow",
			},
			"set_thumbnail_grade":    "sat 0.25-2, contrast 0.5-1.8",
			"set_thumbnail_border":   "border width 0 clears or default 10 max 40",
			"set_thumbnail_vignette": "boolean",
			"set_thumbnail_tilt":     "tilt -6 to 8",
			"set_thumbnail_shadow":   "boolean",
			"ranges":                 "sat 0.25-2, contrast 0.5-1.8, border width 0 clears or default 10 max 40, tilt -6 to 8, vignette and shadow booleans",
		},
		"examples": "Worked calls are list_thumbnail_examples.",
	})
}

func listThumbStyles(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *listThumbStyleArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listThumbStyleArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		projectID := ""
		if args != nil {
			projectID = strings.TrimSpace(args.ProjectID)
		}
		if projectID == "" {
			items, err := builtinThumbStyleItems()
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(map[string]any{"styles": items})
		}
		project, err := parseUUID(projectID)
		if err != nil {
			return nil, nil, err
		}
		if service == nil {
			return nil, nil, errors.New("thumbnail service is unavailable")
		}
		tok := tokenFrom(ctx)
		if tok == nil || !tok.UserID.Valid {
			return nil, nil, errors.New("authenticated actor required")
		}
		actor := thumbs.Actor{UserID: tok.UserID, ActorID: tok.ID, Kind: "bot", Name: tok.Name}
		presets, err := service.ListStyles(ctx, actor, project)
		if err != nil {
			return nil, nil, err
		}
		items := make([]map[string]any, 0, len(presets))
		for _, preset := range presets {
			items = append(items, thumbStyleItem(preset.Key, thumbStyleBuiltin(preset.Key), preset.Inherits, preset.Body))
		}
		return jsonResult(map[string]any{"styles": items})
	}
}

func builtinThumbStyleItems() ([]map[string]any, error) {
	items := make([]map[string]any, 0, 4)
	for _, key := range []string{"", "default", "kino", "kino.jer", "lemonparty"} {
		style, ok := poster.BuiltinStyle(key)
		if key == "" || !ok {
			continue
		}
		raw, err := json.Marshal(style)
		if err != nil {
			return nil, err
		}
		items = append(items, thumbStyleItem(key, true, "", raw))
	}
	return items, nil
}

func thumbStyleBuiltin(key string) bool {
	switch key {
	case "default", "kino", "kino.jer", "lemonparty":
		return true
	default:
		return false
	}
}

func thumbStyleItem(key string, builtin bool, inherits string, body []byte) map[string]any {
	if inherits == "" {
		inherits = styleInherits(body)
	}
	item := map[string]any{
		"key":     key,
		"builtin": builtin,
		"body":    styleBody(body),
	}
	if inherits != "" {
		item["inherits"] = inherits
	}
	return item
}

func styleBody(raw []byte) any {
	if len(raw) > 0 && json.Valid(raw) {
		return json.RawMessage(append([]byte(nil), raw...))
	}
	return nil
}

func styleInherits(raw []byte) string {
	if len(raw) == 0 || !json.Valid(raw) {
		return ""
	}
	var probe struct {
		Inherits string `json:"inherits"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return ""
	}
	return strings.TrimSpace(probe.Inherits)
}
