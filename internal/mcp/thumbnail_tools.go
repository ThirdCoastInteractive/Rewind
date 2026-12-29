package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/feedback"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/thumbs"
)

// thumbnailToolArgs is the shared wire shape for the thumbnail tool family.
// Fields are optional because each named tool consumes only its documented subset.
type thumbnailToolArgs struct {
	ProjectID     string             `json:"project_id,omitempty"`
	Variant       string             `json:"variant,omitempty"`
	ThumbnailID   string             `json:"thumbnail_id,omitempty"`
	ID            string             `json:"id,omitempty"`
	Rev           *int               `json:"rev,omitempty"`
	Size          any                `json:"size,omitempty"`
	Layout        string             `json:"layout,omitempty"`
	Style         string             `json:"style,omitempty"`
	Key           string             `json:"key,omitempty"`
	Name          string             `json:"name,omitempty"`
	Spec          any                `json:"spec,omitempty"`
	ConvertLegacy bool               `json:"convert_legacy,omitempty"`
	Sources       map[string]string  `json:"sources,omitempty"`
	Layer         any                `json:"layer,omitempty"`
	Index         int                `json:"index,omitempty"`
	To            int                `json:"to,omitempty"`
	Box           []float64          `json:"box,omitempty"`
	XY            []float64          `json:"xy,omitempty"`
	Delta         []float64          `json:"delta,omitempty"`
	Place         *poster.Placement  `json:"place,omitempty"`
	Snap          bool               `json:"snap,omitempty"`
	Crop          []float64          `json:"crop,omitempty"`
	CropFocus     any                `json:"crop_focus,omitempty"`
	Pan           []float64          `json:"pan,omitempty"`
	Zoom          float64            `json:"zoom,omitempty"`
	Words         any                `json:"words,omitempty"`
	Text          string             `json:"text,omitempty"`
	FontSize      *float64           `json:"font_size,omitempty"`
	MaxWidth      *float64           `json:"maxw,omitempty"`
	ColorKey      string             `json:"color_key,omitempty"`
	ColourKey     string             `json:"colour_key,omitempty"`
	VideoID       string             `json:"video_id,omitempty"`
	Time          float64            `json:"t,omitempty"`
	Override      map[string]any     `json:"override,omitempty"`
	Inherits      string             `json:"inherits,omitempty"`
	Body          any                `json:"body,omitempty"`
	Force         bool               `json:"force,omitempty"`
	Kind          string             `json:"kind,omitempty"`
	TargetID      string             `json:"target_id,omitempty"`
	Video         string             `json:"video,omitempty"`
	Note          string             `json:"note,omitempty"`
	Status        string             `json:"status,omitempty"`
	Limit         int                `json:"limit,omitempty"`
	N             int                `json:"n,omitempty"`
	AuthorBotMe   bool               `json:"author_bot_me,omitempty"`
	AuthorBot     string             `json:"author_bot,omitempty"`
	Resolution    string             `json:"resolution,omitempty"`
	NewTargetID   string             `json:"new_target_id,omitempty"`
	Comment       string             `json:"comment,omitempty"`
	Inline        bool               `json:"inline,omitempty"`
	Mask          string             `json:"mask,omitempty"`
	Request       *subjectRequestArg `json:"request,omitempty"`
	HeadScale     *float64           `json:"head_scale,omitempty"`
	BodyScale     *float64           `json:"body_scale,omitempty"`
	Pop           string             `json:"pop,omitempty"`
	FaceIndex     *int               `json:"face_index,omitempty"`
	Target        *struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"target,omitempty"`
}

type legacyThumbnailAliasArgs struct {
	ProjectID string       `json:"project_id"`
	Frames    []thumbFrame `json:"frames,omitempty"`
	Words     []string     `json:"words,omitempty"`
	Style     poster.Style `json:"style,omitempty"`
	Layout    string       `json:"layout,omitempty" jsonschema:"split or subject_big. subject_big puts frame 0 on the subject and frame 1 in the host picture-in-picture box. stack916 is a short cover: use create_thumbnail with size short. Default split."`
	StyleKey  string       `json:"style_key,omitempty" jsonschema:"Built-in or saved preset key: default, kino, kino.jer, lemonparty, or a key from list_thumb_styles."`
	DryRun    bool         `json:"dry_run,omitempty"`
	Template  string       `json:"template,omitempty" jsonschema:"Template key or auto. Empty keeps the legacy frames alias."`
	Hook      string       `json:"hook,omitempty" jsonschema:"Required hook line when template is set."`
	Hook2     string       `json:"hook2,omitempty" jsonschema:"Optional second hook line when template is set."`
	Aspect    string       `json:"aspect,omitempty" jsonschema:"16:9, 9:16, 1:1, or 4:5. Default 16:9 when template is set."`
	Width     int          `json:"width,omitempty" jsonschema:"Canvas width in pixels. 0 uses the aspect default."`
	Show      string       `json:"show,omitempty" jsonschema:"Show theme key."`
}

type createThumbnailArgs struct {
	ProjectID     string            `json:"project_id,omitempty" jsonschema:"Stitch project UUID."`
	Name          string            `json:"name,omitempty" jsonschema:"Draft name."`
	Size          any               `json:"size,omitempty" jsonschema:"yt, long, or short."`
	Layout        string            `json:"layout,omitempty" jsonschema:"split, subject_big (host picture-in-picture box), stack916 (short only)."`
	Style         string            `json:"style,omitempty" jsonschema:"Preset key such as default, kino, kino.jer, lemonparty, or a saved key from list_thumb_styles."`
	Spec          any               `json:"spec,omitempty" jsonschema:"Optional portable spec. Importing it requires explicit source mappings."`
	ConvertLegacy bool              `json:"convert_legacy,omitempty" jsonschema:"Opt in to converting a legacy spec."`
	Sources       map[string]string `json:"sources,omitempty" jsonschema:"Explicit mappings from spec video ids to accessible archive video ids."`
}

type getThumbnailArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
}

type listThumbnailsArgs struct {
	ProjectID string `json:"project_id,omitempty" jsonschema:"Stitch project UUID."`
	Status    string `json:"status,omitempty" jsonschema:"Optional status filter, such as draft or rendered."`
}

type addThumbnailLayerArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Layer       any    `json:"layer,omitempty" jsonschema:"Layer object. layer.type is frame, text, or bar. Frame fields are video, t, box [x,y,w,h], crop [x0,y0,x1,y1], fit, role, mask (face or subject), head_scale, and pop. Text fields are words as [text,color] pairs or text, plus xy, size, maxw, and anchor. Bar fields are box and color. place.anchor may be left_panel, right_panel, face_box, fill, or center."`
}

type moveThumbnailLayerArgs struct {
	ThumbnailID string            `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string            `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int              `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int               `json:"index,omitempty" jsonschema:"Zero-based layer index. Omitted means 0."`
	Box         []float64         `json:"box,omitempty" jsonschema:"Output box [x,y,w,h] in pixels."`
	XY          []float64         `json:"xy,omitempty" jsonschema:"Output position [x,y] in pixels."`
	Delta       []float64         `json:"delta,omitempty" jsonschema:"Pixel delta [dx,dy] added to the current box."`
	Place       *poster.Placement `json:"place,omitempty" jsonschema:"Semantic placement. place.anchor may be left_panel, right_panel, face_box, fill, or center."`
	Snap        bool              `json:"snap,omitempty" jsonschema:"Snap the box to layout guides."`
}

type cropThumbnailLayerArgs struct {
	ThumbnailID string    `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string    `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int      `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int       `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	Crop        []float64 `json:"crop,omitempty" jsonschema:"Source crop [x0,y0,x1,y1]."`
	CropFocus   any       `json:"crop_focus,omitempty" jsonschema:"Focus used when deriving the crop."`
	Pan         []float64 `json:"pan,omitempty" jsonschema:"Pan offset [dx,dy] in source pixels."`
	Zoom        float64   `json:"zoom,omitempty" jsonschema:"Zoom factor. 0 leaves zoom unchanged."`
}

type setThumbnailTextArgs struct {
	ThumbnailID string   `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string   `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int     `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int      `json:"index,omitempty" jsonschema:"Zero-based text layer index. Omitted means 0."`
	Words       any      `json:"words,omitempty" jsonschema:"Words as [text,color] pairs, or a plain string."`
	Text        string   `json:"text,omitempty" jsonschema:"Plain text used when words is omitted."`
	FontSize    *float64 `json:"font_size,omitempty" jsonschema:"Font size in pixels when size is omitted."`
	MaxWidth    *float64 `json:"maxw,omitempty" jsonschema:"Maximum text width in output pixels."`
	Size        any      `json:"size,omitempty" jsonschema:"Font size in pixels. Preferred over font_size."`
	ColorKey    string   `json:"color_key,omitempty" jsonschema:"Colour key: fill, fill2, box, or accent."`
	ColourKey   string   `json:"colour_key,omitempty" jsonschema:"Alias of color_key. Colour keys are fill, fill2, box, and accent."`
}

type setThumbnailFrameArgs struct {
	ThumbnailID string  `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string  `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int    `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int     `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	Video       string  `json:"video,omitempty" jsonschema:"Archive video id."`
	VideoID     string  `json:"video_id,omitempty" jsonschema:"Archive video id when video is omitted."`
	Time        float64 `json:"t,omitempty" jsonschema:"Timestamp in seconds."`
}

type cutThumbnailBackgroundArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int    `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	Mask        string `json:"mask,omitempty" jsonschema:"face stores the cutout. subject requires a stored subject mask."`
}

type setThumbnailBobbleheadArgs struct {
	ThumbnailID string   `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string   `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int     `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int      `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	HeadScale   *float64 `json:"head_scale,omitempty" jsonschema:"Omitted head_scale defaults to 1.85. 0 or 1 turns the bobble off; otherwise the range is 1.15 to 2.4."`
	BodyScale   *float64 `json:"body_scale,omitempty" jsonschema:"0 turns body scale off. Otherwise 0.6 to 1."`
	FaceIndex   *int     `json:"face_index,omitempty" jsonschema:"Face to scale. Omit it to use the largest face."`
}

type setThumbnailPopArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int    `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	Pop         string `json:"pop,omitempty" jsonschema:"sticker, shout, float, or pile."`
}

type reorderThumbnailLayerArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int    `json:"index,omitempty" jsonschema:"Zero-based index of the layer to move. Omitted means 0."`
	To          int    `json:"to,omitempty" jsonschema:"Destination stack index."`
}

type deleteThumbnailLayerArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int    `json:"index,omitempty" jsonschema:"Zero-based index of the layer to delete. Omitted means 0."`
}

type setThumbnailStyleArgs struct {
	ThumbnailID string         `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string         `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int           `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Style       string         `json:"style,omitempty" jsonschema:"Built-in or saved preset key such as kino or lemonparty, or a key from list_thumb_styles."`
	Override    map[string]any `json:"override,omitempty" jsonschema:"Explicit style fields applied on top of the preset."`
}

type saveThumbStyleArgs struct {
	ProjectID string `json:"project_id,omitempty" jsonschema:"Stitch project UUID. Omit to save a style for the actor."`
	Key       string `json:"key,omitempty" jsonschema:"Saved preset key. style is used when key is empty."`
	Style     string `json:"style,omitempty" jsonschema:"Preset key used when key is empty."`
	Inherits  string `json:"inherits,omitempty" jsonschema:"inherits is a built-in or saved preset key."`
	Body      any    `json:"body,omitempty" jsonschema:"Style body to validate and save."`
}

type suggestThumbnailFramesArgs struct {
	ProjectID string             `json:"project_id,omitempty" jsonschema:"Stitch project UUID."`
	N         int                `json:"n,omitempty" jsonschema:"Number of candidate timestamps to return."`
	Limit     int                `json:"limit,omitempty" jsonschema:"Candidate count used when n is omitted or 0."`
	Request   *subjectRequestArg `json:"request,omitempty" jsonschema:"Optional picker request with kind, speaker, person_id, and emotion."`
}

type renderThumbnailArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Revision to render. A stale rev is a revision conflict."`
	Force       bool   `json:"force,omitempty" jsonschema:"Render again even when this revision already has a JPEG."`
	Inline      bool   `json:"inline,omitempty" jsonschema:"Include base64 JPEG bytes when the file is under 2 MB."`
}

type setProjectThumbnailArgs struct {
	ProjectID   string `json:"project_id,omitempty" jsonschema:"Stitch project UUID."`
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Rendered thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Rendered thumbnail UUID when thumbnail_id is omitted."`
	Variant     string `json:"variant,omitempty" jsonschema:"A, B, or C. Omitted means A, which also updates the live project thumbnail. B or C store thumbnail_asset_id on that variant only."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
}

type requestRetryTarget struct {
	Kind string `json:"kind,omitempty" jsonschema:"thumbnail or overlay."`
	ID   string `json:"id,omitempty" jsonschema:"UUID of the thumbnail or overlay."`
}

type requestRetryArgs struct {
	ProjectID string              `json:"project_id,omitempty" jsonschema:"Stitch project UUID. Inferred from a thumbnail target when omitted."`
	Kind      string              `json:"kind,omitempty" jsonschema:"thumbnail or overlay, unless target.kind is set."`
	TargetID  string              `json:"target_id,omitempty" jsonschema:"Target UUID, unless target.id is set."`
	Note      string              `json:"note,omitempty" jsonschema:"Why the thumbnail or overlay should be retried."`
	Target    *requestRetryTarget `json:"target,omitempty" jsonschema:"Authoritative thumbnail or overlay. kind and id override the top-level fields."`
}

type listRetryRequestsArgs struct {
	ProjectID   string `json:"project_id,omitempty" jsonschema:"Stitch project UUID. Omit to list every visible request."`
	Kind        string `json:"kind,omitempty" jsonschema:"Optional target kind filter, such as thumbnail or overlay."`
	Status      string `json:"status,omitempty" jsonschema:"Optional request status filter."`
	Limit       int    `json:"limit,omitempty" jsonschema:"Maximum number of requests to return."`
	AuthorBot   string `json:"author_bot,omitempty" jsonschema:"Set to me to keep only requests from the caller."`
	AuthorBotMe bool   `json:"author_bot_me,omitempty" jsonschema:"Keep only requests authored by the caller."`
}

type getProjectFeedbackArgs struct {
	ProjectID string `json:"project_id,omitempty" jsonschema:"Stitch project UUID."`
}

type resolveRetryRequestArgs struct {
	ID          string `json:"id,omitempty" jsonschema:"Retry request UUID."`
	Resolution  string `json:"resolution,omitempty" jsonschema:"redone or declined."`
	NewTargetID string `json:"new_target_id,omitempty" jsonschema:"Replacement target UUID when the request is redone."`
	Comment     string `json:"comment,omitempty" jsonschema:"Resolution note."`
}

type thumbnailHistoryArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Limit       int    `json:"limit,omitempty" jsonschema:"Maximum number of history rows."`
}

type undoThumbnailArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. Required. A stale rev is a revision conflict."`
}

type redoThumbnailArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. Required. A stale rev is a revision conflict."`
}

type setThumbnailLayoutArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Layout      string `json:"layout,omitempty" jsonschema:"split, subject_big (host picture-in-picture box), or stack916 (short only)."`
}

type repairSafeZoneArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
}

type importThumbnailSpecArgs struct {
	ProjectID     string            `json:"project_id,omitempty" jsonschema:"Stitch project UUID."`
	Name          string            `json:"name,omitempty" jsonschema:"Draft name."`
	Size          any               `json:"size,omitempty" jsonschema:"yt, long, or short."`
	Layout        string            `json:"layout,omitempty" jsonschema:"split, subject_big (host picture-in-picture box), stack916 (short only)."`
	Style         string            `json:"style,omitempty" jsonschema:"Preset key such as default, kino, kino.jer, lemonparty, or a saved key from list_thumb_styles."`
	Spec          any               `json:"spec,omitempty" jsonschema:"Portable thumbnail spec to import."`
	ConvertLegacy bool              `json:"convert_legacy,omitempty" jsonschema:"Explicit opt-in for legacy spec conversion."`
	Sources       map[string]string `json:"sources,omitempty" jsonschema:"Explicit mappings from spec video ids to accessible archive video ids."`
}

func addThumbnailTool[In any](srv *mcpsdk.Server, name, description string, write bool, fill func(*In) thumbnailToolArgs, fn func(context.Context, *thumbnailToolArgs) (any, error)) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: name, Description: description}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *In) (*mcpsdk.CallToolResult, any, error) {
		var err error
		if write {
			err = requireWrite(ctx)
		} else {
			err = requireThumbnailRead(ctx)
		}
		if err != nil {
			return nil, nil, err
		}
		args := thumbnailToolArgs{}
		if in != nil {
			args = fill(in)
		}
		out, err := fn(ctx, &args)
		if err != nil {
			if result, data, callErr, ok := coverHoldResult(err); ok {
				return result, data, callErr
			}
			var stub *thumbs.EditorStubError
			if errors.As(err, &stub) {
				return &mcpsdk.CallToolResult{IsError: true}, map[string]any{"error": stub.Error(), "code": "editor_stub", "current_rev": stub.CurrentRev}, nil
			}
			var conflict *thumbs.ConflictError
			if errors.As(err, &conflict) {
				return &mcpsdk.CallToolResult{IsError: true}, map[string]any{"error": "revision_conflict", "code": "revision_conflict", "current_rev": conflict.CurrentRev, "last_editor": map[string]any{"kind": conflict.LastEditor.Kind, "name": conflict.LastEditor.Name}}, nil
			}
			return nil, nil, err
		}
		return jsonResult(out)
	})
}

func thumbnailJSONInput(value any) ([]byte, error) {
	if value == nil {
		return nil, nil
	}
	if raw, ok := value.(json.RawMessage); ok {
		return append([]byte(nil), raw...), nil
	}
	if raw, ok := value.([]byte); ok {
		return append([]byte(nil), raw...), nil
	}
	if text, ok := value.(string); ok {
		if json.Valid([]byte(text)) {
			return []byte(text), nil
		}
	}
	return json.Marshal(value)
}

// registerThumbnailTools registers the shared MCP surface backed by thumbs.Service.
func registerThumbnailTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection, exportsDir string) {
	runtime := thumbs.NewRuntime(dbc, exportsDir)
	service := runtime.Service
	registerThumbnailCatalogTools(srv, service)
	registerThumbnailExampleTools(srv)
	registerThumbnailLookTools(srv, service)
	registerThumbnailStickerTools(srv, service, runtime.Clipart)
	registerThumbnailTemplateTools(srv, dbc, service)
	registerLibraryTools(srv, dbc, exportsDir, service)
	feedbackService := feedback.NewService(dbc)
	actor := func(ctx context.Context) (thumbs.Actor, error) {
		t := tokenFrom(ctx)
		if t == nil || !t.UserID.Valid {
			return thumbs.Actor{}, errors.New("authenticated actor required")
		}
		return thumbs.Actor{UserID: t.UserID, ActorID: t.ID, Kind: "bot", Name: t.Name}, nil
	}
	feedbackActor := func(ctx context.Context) (feedback.Actor, error) {
		a, e := actor(ctx)
		if e != nil {
			return feedback.Actor{}, e
		}
		return feedback.Actor{UserID: a.UserID, ActorID: a.ActorID, Kind: a.Kind, Name: a.Name}, nil
	}
	parse := func(raw, label string) (pgtype.UUID, error) {
		u, e := uuid.Parse(strings.TrimSpace(raw))
		if e != nil {
			return pgtype.UUID{}, fmt.Errorf("invalid %s", label)
		}
		return pgtype.UUID{Bytes: u, Valid: true}, nil
	}
	thumbID := func(a *thumbnailToolArgs) (pgtype.UUID, error) {
		if a == nil {
			return pgtype.UUID{}, errors.New("arguments are required")
		}
		raw := a.ThumbnailID
		if raw == "" {
			raw = a.ID
		}
		return parse(raw, "thumbnail_id")
	}
	projectID := func(a *thumbnailToolArgs) (pgtype.UUID, error) {
		if a == nil {
			return pgtype.UUID{}, errors.New("arguments are required")
		}
		return parse(a.ProjectID, "project_id")
	}
	addThumbnailTool(srv, "create_thumbnail", "Create a durable draft from an accessible Stitch project using yt, long, or short size and a built-in layout; optional spec import requires explicit source mappings. Layouts include subject_big and stack916. Style keys come from list_thumb_styles.", true, func(in *createThumbnailArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID, Name: in.Name, Size: in.Size, Layout: in.Layout, Style: in.Style, Spec: in.Spec, ConvertLegacy: in.ConvertLegacy, Sources: in.Sources}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		p, e := projectID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		size, e := thumbnailSize(a.Size)
		if e != nil {
			return nil, e
		}
		spec, e := thumbnailJSONInput(a.Spec)
		if e != nil {
			return nil, e
		}
		in := thumbs.CreateInput{Name: a.Name, Size: size, Layout: a.Layout, Style: a.Style, Spec: spec, ConvertLegacy: a.ConvertLegacy}
		var t thumbs.Thumbnail
		if len(a.Sources) > 0 {
			t, e = service.ImportSpecSources(ctx, ac, p, in, a.Sources)
		} else if len(spec) > 0 && a.ConvertLegacy {
			t, e = service.ImportSpec(ctx, ac, p, in, nil)
		} else {
			t, e = service.Create(ctx, ac, p, in)
		}
		if e != nil {
			return nil, e
		}
		return map[string]any{"thumbnail_id": uuidString(t.ID), "rev": t.Rev, "spec": t.Spec, "editor_url": editorURL(p, t.ID)}, nil
	})
	addThumbnailTool(srv, "get_thumbnail", "Get an authorized thumbnail and its current revision.", false, func(in *getThumbnailArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.Get(ctx, ac, id)
		if e != nil {
			return nil, e
		}
		renders, e := service.RenderHistory(ctx, ac, id)
		if e != nil {
			return nil, e
		}
		safeZone := inspectThumbnailSafeZone(ctx, runtime, ac, id)
		preview := previewURL(t.ID)
		if t.AssetID.Valid {
			if u, x := SignThumbnailAssetURL(uuidString(t.ID), uuidString(t.AssetID), time.Now()); x == nil {
				preview = u
			}
		}
		return map[string]any{"thumbnail_id": uuidString(t.ID), "rev": t.Rev, "spec": t.Spec, "status": t.Status, "last_editor": map[string]any{"kind": t.LastEditor.Kind, "name": t.LastEditor.Name}, "safe_zone": safeZone, "preview_url": preview, "renders": signedRenderRecords(t.ID, renders)}, nil
	})
	addThumbnailTool(srv, "list_thumbnails", "List thumbnails in an accessible Stitch project.", false, func(in *listThumbnailsArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID, Status: in.Status}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		p, e := projectID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		rows, e := service.List(ctx, ac, p, a.Status)
		if e != nil {
			return nil, e
		}
		selected, e := dbc.Queries(ctx).GetProjectSelectedThumbnail(ctx, p)
		if e != nil {
			return nil, e
		}
		out := make([]map[string]any, 0, len(rows))
		for _, t := range rows {
			assetURL := thumbnailAssetURL(t.ID)
			if t.AssetID.Valid {
				if u, x := SignThumbnailAssetURL(uuidString(t.ID), uuidString(t.AssetID), time.Now()); x == nil {
					assetURL = u
				}
			}
			out = append(out, map[string]any{"thumbnail_id": uuidString(t.ID), "name": t.Name, "size": t.Size, "rev": t.Rev, "status": t.Status, "author": t.Author, "url": assetURL, "is_project_thumbnail": selected.Valid && selected.Bytes == t.ID.Bytes})
		}
		return out, nil
	})
	addThumbnailTool(srv, "add_thumbnail_layer", "Append a validated frame, bar, or text layer. Text layers may provide words as [text,color] pairs or plain text; omitted text position uses a safe default for the thumbnail size. Frame sources must be accessible. layer.type is frame, text, or bar. Frame fields are video, t, box [x,y,w,h], crop [x0,y0,x1,y1], fit, role, mask (face or subject), head_scale, and pop. Text fields are words as [text,color] pairs or text, plus xy, size, maxw, and anchor. Bar fields are box and color. place.anchor may be left_panel, right_panel, face_box, fill, or center.", true, func(in *addThumbnailLayerArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Layer: in.Layer}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		var layer map[string]any
		layerJSON, jsonErr := thumbnailJSONInput(a.Layer)
		if jsonErr != nil {
			return nil, jsonErr
		}
		if e = json.Unmarshal(layerJSON, &layer); e != nil {
			return nil, errors.New("layer must be a JSON object")
		}
		if strings.EqualFold(fmt.Sprint(layer["type"]), "text") {
			current, getErr := service.Get(ctx, ac, id)
			if getErr != nil {
				return nil, getErr
			}
			var spec poster.Spec
			if getErr = json.Unmarshal(current.Spec, &spec); getErr != nil || len(spec.Size) != 2 {
				return nil, errors.New("thumbnail size is unavailable")
			}
			if getErr = normalizeMCPTextLayer(layer, spec.Size[0], spec.Size[1]); getErr != nil {
				return nil, getErr
			}
		}
		t, index, e := service.AddLayer(ctx, ac, id, a.Rev, thumbs.LayerInput(layer))
		if e != nil {
			return nil, e
		}
		var spec poster.Spec
		if e = json.Unmarshal(t.Spec, &spec); e != nil || index < 0 || index >= len(spec.Layers) {
			return nil, errors.New("updated layer is unavailable")
		}
		return map[string]any{"rev": t.Rev, "index": index, "layer": spec.Layers[index]}, nil
	})
	addThumbnailTool(srv, "move_thumbnail_layer", "Move, resize, snap, or semantically place a layer using output-pixel geometry. place.anchor may be left_panel, right_panel, face_box, fill, or center.", true, func(in *moveThumbnailLayerArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, Box: in.Box, XY: in.XY, Delta: in.Delta, Place: in.Place, Snap: in.Snap}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.MoveLayer(ctx, ac, id, a.Rev, a.Index, thumbs.MoveInput{Box: a.Box, XY: a.XY, Delta: a.Delta, Place: a.Place, Snap: a.Snap})
		if e != nil {
			return nil, e
		}
		b, e := thumbnailLayerGeometry(t.Spec, a.Index, "box")
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "box": b, "snapped_to": t.SnappedTo}, nil
	})
	addThumbnailTool(srv, "crop_thumbnail_layer", "Crop or pan/zoom a real video frame layer in source reference coordinates.", true, func(in *cropThumbnailLayerArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, Crop: in.Crop, CropFocus: in.CropFocus, Pan: in.Pan, Zoom: in.Zoom}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.CropLayer(ctx, ac, id, a.Rev, a.Index, thumbs.CropInput{Crop: a.Crop, CropFocus: a.CropFocus, Pan: a.Pan, Zoom: a.Zoom})
		if e != nil {
			return nil, e
		}
		b, e := thumbnailLayerGeometry(t.Spec, a.Index, "crop")
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "crop": b}, nil
	})
	addThumbnailTool(srv, "set_thumbnail_text", "Set text words, font size (size or font_size), and maximum width (maxw) on a text layer. Colour keys are fill, fill2, box, and accent.", true, func(in *setThumbnailTextArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, Words: in.Words, Text: in.Text, FontSize: in.FontSize, MaxWidth: in.MaxWidth, Size: in.Size, ColorKey: in.ColorKey, ColourKey: in.ColourKey}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		words := a.Words
		if words == nil {
			words = a.Text
		}
		colorKey := a.ColorKey
		if colorKey == "" {
			colorKey = a.ColourKey
		}
		size, e := thumbnailFontSize(thumbnailTextSize(a.Size, a.FontSize))
		if e != nil {
			return nil, e
		}
		t, e := service.SetText(ctx, ac, id, a.Rev, a.Index, words, size, a.MaxWidth, colorKey)
		if e != nil {
			return nil, e
		}
		fitted, e := service.FittedTextSize(ctx, ac, t.ID, a.Index)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "fitted_size": fitted}, nil
	})
	addThumbnailTool(srv, "set_thumbnail_frame", "Change the source video and timestamp for a frame layer after authorization.", true, func(in *setThumbnailFrameArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, Video: in.Video, VideoID: in.VideoID, Time: in.Time}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		v := a.Video
		if v == "" {
			v = a.VideoID
		}
		t, e := service.SetFrame(ctx, ac, id, a.Rev, a.Index, v, a.Time)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "frame_url": frameURL(v, a.Time)}, nil
	})
	addThumbnailTool(srv, "cut_thumbnail_background", "Cut the frame layer selected by index. Use mask subject for a person cutout. The installed person-segmentation model captures a matte and stores it with the layer for rendering. Use mask face for an oval crop around a detected face. If subject capture fails, resolve the reported model or frame issue before rendering a cover that requires cutouts.", true, func(in *cutThumbnailBackgroundArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, Mask: in.Mask}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		mask := strings.ToLower(strings.TrimSpace(a.Mask))
		if mask != "face" && mask != "subject" {
			return nil, errors.New("mask must be face or subject")
		}
		t, e := service.CutBackground(ctx, ac, id, a.Rev, a.Index, mask)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "index": a.Index, "mask": mask}, nil
	})
	addThumbnailTool(srv, "set_thumbnail_bobblehead", "Set head_scale on the frame layer selected by index. Omitted head_scale defaults to 1.85. 0 or 1 turns the bobble off; otherwise the range is 1.15 to 2.4. Optional body_scale is 0 (off) or 0.6 to 1. Optional face_index selects a face; omit it to use the largest face.", true, func(in *setThumbnailBobbleheadArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, HeadScale: in.HeadScale, BodyScale: in.BodyScale, FaceIndex: in.FaceIndex}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		head := thumbs.DefaultBobbleHeadScale
		if a.HeadScale != nil {
			head = *a.HeadScale
		}
		t, e := service.SetBobblehead(ctx, ac, id, a.Rev, a.Index, head, a.BodyScale, a.FaceIndex)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "index": a.Index, "head_scale": head, "body_scale": a.BodyScale, "face_index": a.FaceIndex}, nil
	})
	addThumbnailTool(srv, "set_thumbnail_pop", "Apply sticker, shout, float, or pile to the frame layer selected by index. shout inserts or recolors one accent bar (type bar, color accent) immediately behind that frame without exceeding the layer rules. pile uses the same face as three frame layers at head scales 1, 1.45, and 1.9 and errors instead of adding a fourth frame.", true, func(in *setThumbnailPopArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, Pop: in.Pop}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		pop := strings.ToLower(strings.TrimSpace(a.Pop))
		if pop != "sticker" && pop != "shout" && pop != "float" && pop != "pile" {
			return nil, errors.New("pop must be sticker, shout, float, or pile")
		}
		t, e := service.SetPop(ctx, ac, id, a.Rev, a.Index, pop)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "index": a.Index, "pop": pop}, nil
	})
	addThumbnailTool(srv, "reorder_thumbnail_layer", "Move a layer to another stack index.", true, func(in *reorderThumbnailLayerArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index, To: in.To}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.ReorderLayer(ctx, ac, id, a.Rev, a.Index, a.To)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev}, nil
	})
	addThumbnailTool(srv, "delete_thumbnail_layer", "Delete one layer from the editable thumbnail spec.", true, func(in *deleteThumbnailLayerArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Index: in.Index}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.DeleteLayer(ctx, ac, id, a.Rev, a.Index)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev}, nil
	})
	addThumbnailTool(srv, "set_thumbnail_style", "Select a built-in or saved style and apply explicit style overrides. Built-in keys include kino and lemonparty; other keys come from list_thumb_styles.", true, func(in *setThumbnailStyleArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Style: in.Style, Override: in.Override}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.SetStyle(ctx, ac, id, a.Rev, a.Style, a.Override)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev, "thumbnail_id": uuidString(t.ID)}, nil
	})
	addThumbnailTool(srv, "save_thumb_style", "Save a validated project style preset. inherits is a built-in or saved preset key.", true, func(in *saveThumbStyleArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID, Key: in.Key, Style: in.Style, Inherits: in.Inherits, Body: in.Body}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		var p pgtype.UUID
		var e error
		if a.ProjectID != "" {
			p, e = projectID(a)
			if e != nil {
				return nil, e
			}
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		keyName := a.Key
		if keyName == "" {
			keyName = a.Style
		}
		var key string
		body, jsonErr := thumbnailJSONInput(a.Body)
		if jsonErr != nil {
			return nil, jsonErr
		}
		if a.ProjectID == "" {
			key, e = service.SaveStyleForActor(ctx, ac, keyName, a.Inherits, body)
		} else {
			key, e = service.SaveStyle(ctx, ac, p, keyName, a.Inherits, body)
		}
		return map[string]any{"key": key}, e
	})
	addThumbnailTool(srv, "suggest_thumbnail_frames", "Suggest candidate source timestamps when the cover moment is unknown. If the beat is known, use get_video_frames there. Use the first candidate that shows the expression or action, even in soft footage. Returns within 10s. A partial result can be used immediately. Returns an error when the face model is down. n or limit is the candidate count. Creates no render or export job.", false, func(in *suggestThumbnailFramesArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID, N: in.N, Limit: in.Limit, Request: in.Request}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		p, e := projectID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		snap, e := stitch.NewStore(dbc).ReadSnapshot(ctx, ac.UserID, p)
		if e != nil {
			return nil, e
		}
		segments := make([]thumbs.ProjectSegment, 0, len(snap.Document.Segments))
		for _, seg := range snap.Document.Segments {
			if seg.VideoID == "" {
				continue
			}
			segments = append(segments, thumbs.ProjectSegment{VideoID: seg.VideoID, ProjectStartUS: seg.StartUS, SourceInUS: seg.SourceInUS, DurationUS: seg.DurationUS})
		}
		assets := thumbnailSuggestionAssets{runtime: runtime, actor: ac, project: p}
		var faceSource thumbs.SuggestionFaceSource
		if f, ok := runtime.Frames.(thumbs.SuggestionFaceSource); ok {
			faceSource = f
		}
		limit := a.N
		if limit == 0 {
			limit = a.Limit
		}
		out, err := suggestThumbnailFrames(ctx, segments, limit, assets, faceSource)
		if err != nil {
			return nil, err
		}
		return decorateSuggestedFrames(out, a.Request), nil
	})
	addThumbnailTool(srv, "render_thumbnail", "Render JPEG output through the shared server renderer and attach it as an immutable Stitch asset. A short draft is nudged into the safe zone and that revision is what gets rendered. The same project revision, cover revision, and input returns unchanged and stop. A deterministic defect returns cover_rejected and change_cover. retryable false is final. A missing face observation does not render the cutout again.", true, func(in *renderThumbnailArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Force: in.Force, Inline: in.Inline}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, r, e := service.Render(ctx, ac, id, a.Rev, a.Force)
		if e != nil {
			return nil, e
		}
		u, e := SignThumbnailAssetURL(uuidString(t.ID), uuidString(t.AssetID), time.Now())
		if e != nil {
			return nil, e
		}
		out := map[string]any{"thumbnail_id": uuidString(t.ID), "rev": t.Rev, "asset_id": uuidString(t.AssetID), "url": u, "width": r.Width, "height": r.Height, "bytes": len(r.JPEG), "quality": r.Quality, "safe_zone": map[string]any{"ok": len(r.Problems) == 0, "problems": r.Problems}}
		if a.Inline && len(r.JPEG) < 2_000_000 {
			out["inline"] = base64.StdEncoding.EncodeToString(r.JPEG)
		}
		return out, nil
	})
	addThumbnailTool(srv, "set_project_thumbnail", "Set the rendered thumbnail selected by this Stitch project. variant is A, B, or C; omitted means A, which updates the live project thumbnail and stores thumbnail_asset_id on variant A. B or C store thumbnail_asset_id on that variant only. This does not mark the project ready for upload.", true, func(in *setProjectThumbnailArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID, ThumbnailID: in.ThumbnailID, ID: in.ID, Variant: in.Variant, Rev: in.Rev}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		p, e := projectID(a)
		if e != nil {
			return nil, e
		}
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		variant, e := stitch.NormalizeVariant(a.Variant)
		if e != nil {
			return nil, e
		}
		var selected pgtype.UUID
		if variant == stitch.VariantA {
			if a.Rev != nil {
				selected, e = service.SetProjectThumbnail(ctx, ac, p, id, *a.Rev)
			} else {
				selected, e = service.SetProjectThumbnail(ctx, ac, p, id)
			}
			if e != nil {
				return nil, e
			}
		} else {
			if _, e = stitch.NewStore(dbc).ResolveOwner(ctx, ac.UserID, p); e != nil {
				return nil, e
			}
			row, err := dbc.Queries(ctx).GetStitchThumbnail(ctx, id)
			if err != nil || !row.ProjectID.Valid || row.ProjectID.Bytes != p.Bytes {
				return nil, thumbs.ErrNotFound
			}
			if row.Status != "rendered" {
				return nil, errors.New("thumbnail must be rendered before selection")
			}
			if a.Rev != nil && int(row.Rev) != *a.Rev {
				return nil, &thumbs.ConflictError{CurrentRev: int(row.Rev)}
			}
			selected = id
		}
		asset := projectThumbnailAssetID(ctx, dbc, selected)
		if asset == "" {
			return nil, errors.New("rendered thumbnail has no asset")
		}
		if _, e = stitch.NewStore(dbc).SaveProjectVariant(ctx, ac.UserID, p, variant, nil, &asset); e != nil {
			return nil, e
		}
		out := map[string]any{"project_id": uuidString(p), "thumbnail_id": uuidString(selected), "variant": variant}
		AttachProjectVariants(ctx, dbc, p, out)
		return out, nil
	})
	addThumbnailTool(srv, "request_retry", "Create a retry request for an authoritative thumbnail or overlay target. kind is thumbnail or overlay and target.id is that object's UUID.", true, func(in *requestRetryArgs) thumbnailToolArgs {
		args := thumbnailToolArgs{ProjectID: in.ProjectID, Kind: in.Kind, TargetID: in.TargetID, Note: in.Note}
		if in.Target != nil {
			args.Target = &struct {
				Kind string `json:"kind"`
				ID   string `json:"id"`
			}{Kind: in.Target.Kind, ID: in.Target.ID}
		}
		return args
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		ac, e := feedbackActor(ctx)
		if e != nil {
			return nil, e
		}
		if a.Target != nil {
			a.Kind = a.Target.Kind
			a.TargetID = a.Target.ID
		}
		target, e := parse(a.TargetID, "target.id")
		if e != nil {
			return nil, e
		}
		var p pgtype.UUID
		if a.ProjectID != "" {
			p, e = projectID(a)
			if e != nil {
				return nil, e
			}
		} else if a.Kind == "thumbnail" {
			row, x := dbc.Queries(ctx).GetStitchThumbnail(ctx, target)
			if x != nil {
				return nil, feedback.ErrNotFound
			}
			p = row.ProjectID
		}
		r, e := feedbackService.RequestRetry(ctx, ac, a.Kind, target, p, a.Note)
		return map[string]any{"retry_request_id": uuidString(r.ID), "status": r.Status, "request": r}, e
	})
	addThumbnailTool(srv, "list_retry_requests", "List retry requests visible in an accessible project, optionally filtered with author_bot=me.", false, func(in *listRetryRequestsArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID, Kind: in.Kind, Status: in.Status, Limit: in.Limit, AuthorBot: in.AuthorBot, AuthorBotMe: in.AuthorBotMe}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		ac, e := feedbackActor(ctx)
		if e != nil {
			return nil, e
		}
		var p pgtype.UUID
		if a.ProjectID != "" {
			p, e = projectID(a)
			if e != nil {
				return nil, e
			}
		}
		authorMe := a.AuthorBotMe || strings.EqualFold(a.AuthorBot, "me")
		var author *pgtype.UUID
		if authorMe {
			x := ac.ActorID
			author = &x
		}
		return feedbackService.List(ctx, ac, feedback.ListFilter{ProjectID: p, Kind: a.Kind, Status: a.Status, AuthorID: author, AuthorBotMe: authorMe, Limit: a.Limit})
	})
	addThumbnailTool(srv, "get_project_feedback", "Get accessible project retry requests and recent thumbnail history for project_id.", false, func(in *getProjectFeedbackArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		ac, e := feedbackActor(ctx)
		if e != nil {
			return nil, e
		}
		p, e := projectID(a)
		if e != nil {
			return nil, e
		}
		return feedbackService.GetProjectFeedback(ctx, ac, p)
	})
	addThumbnailTool(srv, "resolve_retry_request", "Resolve an accessible retry request as redone or declined. id is the request UUID.", true, func(in *resolveRetryRequestArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ID: in.ID, Resolution: in.Resolution, NewTargetID: in.NewTargetID, Comment: in.Comment}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		ac, e := feedbackActor(ctx)
		if e != nil {
			return nil, e
		}
		id, e := parse(a.ID, "request_id")
		if e != nil {
			return nil, e
		}
		var target pgtype.UUID
		if a.NewTargetID != "" {
			target, e = parse(a.NewTargetID, "new_target_id")
			if e != nil {
				return nil, e
			}
		}
		return feedbackService.Resolve(ctx, ac, id, a.Resolution, target, a.Comment)
	})
	addThumbnailTool(srv, "thumbnail_history", "List immutable edit and render history for an authorized thumbnail. Pass thumbnail_id or id, and an optional limit.", false, func(in *thumbnailHistoryArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Limit: in.Limit}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		h, e := service.History(ctx, ac, id, a.Limit)
		if e != nil {
			return nil, e
		}
		renders, e := service.RenderHistory(ctx, ac, id)
		if e != nil {
			return nil, e
		}
		_ = renders
		return h, nil
	})
	addThumbnailTool(srv, "undo_thumbnail", "Undo the active history action if the supplied revision is current.", true, func(in *undoThumbnailArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		if a.Rev == nil {
			return nil, errors.New("rev is required")
		}
		t, e := service.Undo(ctx, ac, id, *a.Rev)
		if e != nil {
			return nil, e
		}
		return map[string]any{"thumbnail_id": uuidString(t.ID), "rev": t.Rev}, nil
	})
	addThumbnailTool(srv, "redo_thumbnail", "Redo the most recently undone history action if the supplied revision is current.", true, func(in *redoThumbnailArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		if a.Rev == nil {
			return nil, errors.New("rev is required")
		}
		t, e := service.Redo(ctx, ac, id, *a.Rev)
		if e != nil {
			return nil, e
		}
		return map[string]any{"thumbnail_id": uuidString(t.ID), "rev": t.Rev}, nil
	})
	addThumbnailTool(srv, "set_thumbnail_layout", "Change the layout preset and resolve semantic placements. layout is split, subject_big, or stack916.", true, func(in *setThumbnailLayoutArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev, Layout: in.Layout}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.SetLayout(ctx, ac, id, a.Rev, a.Layout)
		if e != nil {
			return nil, e
		}
		return map[string]any{"rev": t.Rev}, nil
	})
	addThumbnailTool(srv, "repair_safe_zone", "Move short-format text, bordered panels, and photo frames so face centers land in the safe zone. Uses current face-index data; unavailable face data is an error. An already safe spec keeps its revision.", true, func(in *repairSafeZoneArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ThumbnailID: in.ThumbnailID, ID: in.ID, Rev: in.Rev}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		id, e := thumbID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		t, e := service.RepairSafeZone(ctx, ac, id, a.Rev)
		if e != nil {
			return nil, e
		}
		return map[string]any{"thumbnail_id": uuidString(t.ID), "rev": t.Rev, "spec": t.Spec}, nil
	})
	addThumbnailTool(srv, "import_thumbnail_spec", "Import an existing portable thumbnail spec with explicit source mappings and explicit legacy conversion opt-in. size is yt, long, or short.", true, func(in *importThumbnailSpecArgs) thumbnailToolArgs {
		return thumbnailToolArgs{ProjectID: in.ProjectID, Name: in.Name, Size: in.Size, Layout: in.Layout, Style: in.Style, Spec: in.Spec, ConvertLegacy: in.ConvertLegacy, Sources: in.Sources}
	}, func(ctx context.Context, a *thumbnailToolArgs) (any, error) {
		p, e := projectID(a)
		if e != nil {
			return nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, e
		}
		size, e := thumbnailSize(a.Size)
		if e != nil {
			return nil, e
		}
		spec, e := thumbnailJSONInput(a.Spec)
		if e != nil {
			return nil, e
		}
		return service.ImportSpecSources(ctx, ac, p, thumbs.CreateInput{Name: a.Name, Size: size, Layout: a.Layout, Style: a.Style, Spec: spec, ConvertLegacy: a.ConvertLegacy}, a.Sources)
	})
	// Compatibility alias: old fixed-size arguments are converted to an explicit
	// layered yt spec and follow the same service authorization/render path.
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "make_thumbnail", Description: "Compatibility alias using real frames and the shared server-side JPEG thumbnail renderer; dry_run performs no writes. subject_big is a landscape layout. Preset keys come from list_thumb_styles. See describe_thumbnail_editor for the editor model. Pass template, hook, and aspect to render a saved composition; an empty template keeps this alias."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *legacyThumbnailAliasArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, errors.New("arguments are required")
		}
		p, e := parse(a.ProjectID, "project_id")
		if e != nil {
			return nil, nil, e
		}
		ac, e := actor(ctx)
		if e != nil {
			return nil, nil, e
		}
		if strings.TrimSpace(a.Template) != "" {
			return makeThumbnailFromTemplate(ctx, dbc, service, ac, p, a)
		}
		if len(a.Frames) == 0 || len(a.Frames) > 3 {
			return nil, nil, errors.New("frames must contain between one and three source frames")
		}
		snap, e := stitch.NewStore(dbc).ReadSnapshot(ctx, ac.UserID, p)
		if e != nil {
			return nil, nil, e
		}
		if len(snap.Document.Segments) == 0 {
			return nil, nil, errors.New("project has no accessible source video")
		}
		layout := strings.TrimSpace(a.Layout)
		styleKey := strings.TrimSpace(a.StyleKey)
		spec, e := legacyAliasSpec(a.Frames, a.Words, a.Style, layout, styleKey)
		if e != nil {
			return nil, nil, e
		}
		raw, e := json.Marshal(spec)
		if e != nil {
			return nil, nil, e
		}
		if a.DryRun {
			artifact, x := runtime.RenderDraft(ctx, ac, p, raw, false)
			if x != nil {
				return nil, nil, x
			}
			return jsonResult(map[string]any{"dry_run": true, "status": "would_write", "project_id": uuidString(p), "width": artifact.Width, "height": artifact.Height, "size": "1280x720", "bytes": len(artifact.JPEG), "thumbnail_path": ""})
		}
		createLayout := layout
		if createLayout == "" {
			createLayout = "split"
		}
		t, e := service.Create(ctx, ac, p, thumbs.CreateInput{Name: "MCP thumbnail", Size: "yt", Layout: createLayout, Style: styleKey, Spec: raw})
		if e != nil {
			return nil, nil, e
		}
		rendered, result, e := service.Render(ctx, ac, t.ID, &t.Rev, false)
		if e != nil {
			if refusal, data, callErr, ok := coverHoldResult(e); ok {
				return refusal, data, callErr
			}
			return nil, nil, e
		}
		thumbURL, e := SignThumbnailAssetURL(uuidString(rendered.ID), uuidString(rendered.AssetID), time.Now())
		if e != nil {
			return nil, nil, e
		}
		return jsonResult(map[string]any{"project_id": uuidString(p), "thumbnail_id": uuidString(rendered.ID), "asset_id": uuidString(rendered.AssetID), "thumbnail_path": thumbURL, "width": result.Width, "height": result.Height, "size": "1280x720", "bytes": len(result.JPEG)})
	})
}

// normalizeMCPTextLayer keeps bot-created text layers usable with concise text
// inputs and gives them the same safe initial placement as the web editor.
func normalizeMCPTextLayer(layer map[string]any, width, height int) error {
	if layer == nil || width <= 0 || height <= 0 {
		return errors.New("text layer and thumbnail dimensions are required")
	}
	words, hasWords := layer["words"]
	if !hasWords || words == nil || words == "" {
		words = layer["text"]
	}
	if words != nil {
		switch value := words.(type) {
		case string:
			if strings.TrimSpace(value) != "" {
				layer["words"] = [][]any{{value, nil}}
			}
		case []string:
			pairs := make([][]any, 0, len(value))
			for _, word := range value {
				pairs = append(pairs, []any{word, nil})
			}
			layer["words"] = pairs
		case []any:
			if len(value) > 0 {
				if _, isText := value[0].(string); isText {
					pairs := make([][]any, 0, len(value))
					for _, word := range value {
						if text, ok := word.(string); ok {
							pairs = append(pairs, []any{text, nil})
						} else {
							return errors.New("text words must be strings or [text,color] pairs")
						}
					}
					layer["words"] = pairs
				}
			}
		default:
			layer["words"] = words
		}
	}
	if layer["words"] == nil {
		return errors.New("text layer requires words or text")
	}
	w := float64(width)
	y := 80.0
	maxWidth := math.Min(900, w-80)
	if width == 1080 && height == 1920 {
		y = 200
		maxWidth = math.Min(830, w-80)
	}
	if layer["xy"] == nil && layer["place"] == nil {
		layer["xy"] = []float64{w / 2, y}
	}
	if layer["anchor"] == nil {
		layer["anchor"] = "center"
	}
	if layer["size"] == nil && layer["font_size"] == nil {
		layer["size"] = 120.0
	} else if layer["size"] == nil {
		layer["size"] = layer["font_size"]
	}
	if layer["maxw"] == nil {
		layer["maxw"] = maxWidth
	}
	return nil
}

func revValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

type thumbnailSuggestionAssets struct {
	runtime thumbs.Runtime
	actor   thumbs.Actor
	project pgtype.UUID
}

func (s thumbnailSuggestionAssets) Asset(ctx context.Context, videoID string) (frames.Asset, error) {
	return s.runtime.ResolveFrameAsset(ctx, s.actor, s.project, videoID)
}

func requireThumbnailRead(ctx context.Context) error {
	t := tokenFrom(ctx)
	if t == nil {
		return errors.New("mcp:read scope required")
	}
	for _, s := range t.Scopes {
		if s == "mcp:read" || s == "mcp:write" {
			return nil
		}
	}
	return errors.New("mcp:read scope required")
}
func thumbnailSize(value any) (string, error) {
	s, ok := value.(string)
	if !ok || s != "yt" && s != "long" && s != "short" {
		return "", errors.New("size must be yt, long, or short")
	}
	return s, nil
}

// thumbnailTextSize prefers size. font_size is used when size is omitted.
func thumbnailTextSize(size any, fontSize *float64) any {
	if size != nil {
		return size
	}
	if fontSize != nil {
		return *fontSize
	}
	return nil
}

func thumbnailFontSize(value any) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	var n float64
	switch v := value.(type) {
	case float64:
		n = v
	case int:
		n = float64(v)
	case json.Number:
		x, e := v.Float64()
		if e != nil {
			return nil, errors.New("size must be a finite number")
		}
		n = x
	default:
		return nil, errors.New("size must be a finite number")
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return nil, errors.New("size must be a finite number")
	}
	return &n, nil
}
func thumbnailAssetURL(id pgtype.UUID) string { return "/stitch/thumbnails/" + uuidString(id) + ".jpg" }
func frameURL(video string, t float64) string {
	if signed, err := SignFrameURL(video, t, 320, time.Now()); err == nil {
		return signed
	}
	return fmt.Sprintf("/frames/%s?t=%.3f&w=320&fmt=jpg", video, t)
}
func previewURL(id pgtype.UUID) string {
	raw := uuidString(id)
	if signed, err := SignThumbnailPreviewURL(raw, "", 0, 0, time.Now()); err == nil {
		return signed
	}
	return "/stitch/thumbnails/" + raw + "/preview.jpg"
}
func editorURL(project, id pgtype.UUID) string {
	return "/stitch/projects/" + uuidString(project) + "/thumbnail?thumbnail_id=" + uuidString(id)
}
func thumbnailLayerGeometry(raw json.RawMessage, index int, key string) ([]float64, error) {
	var spec poster.Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, err
	}
	if index < 0 || index >= len(spec.Layers) {
		return nil, errors.New("layer index out of range")
	}
	layer := spec.Layers[index]
	if key == "box" {
		return layer.Box, nil
	}
	if key == "crop" {
		return layer.Crop, nil
	}
	return nil, errors.New("unknown geometry")
}
func signedRenderRecords(id pgtype.UUID, records []thumbs.RenderRecord) []map[string]any {
	out := make([]map[string]any, 0, len(records))
	for _, r := range records {
		u, e := SignThumbnailAssetURL(uuidString(id), uuidString(r.AssetID), time.Now())
		if e != nil {
			u = thumbnailRenderPath(uuidString(id), uuidString(r.AssetID))
		}
		out = append(out, map[string]any{"id": r.ID, "rev": r.Revision, "asset_id": uuidString(r.AssetID), "created_at": r.CreatedAt, "quality": r.Quality, "width": r.Width, "height": r.Height, "bytes": r.Bytes, "url": u})
	}
	return out
}

func inspectThumbnailSafeZone(ctx context.Context, runtime thumbs.Runtime, actor thumbs.Actor, id pgtype.UUID) map[string]any {
	inspection, err := runtime.Inspect(ctx, actor, id)
	if err != nil {
		return map[string]any{"ok": false, "available": inspection.Available, "problems": inspection.Problems}
	}
	return map[string]any{"ok": inspection.OK, "available": inspection.Available, "problems": inspection.Problems}
}

func legacyAliasSpec(frames []thumbFrame, words []string, style poster.Style, layout, styleKey string) (poster.Spec, error) {
	if len(frames) == 0 || len(frames) > 3 {
		return poster.Spec{}, errors.New("frames must contain between one and three source frames")
	}
	layout = strings.TrimSpace(layout)
	switch layout {
	case "", "split":
	case "subject_big":
		if len(frames) > 2 {
			return poster.Spec{}, errors.New("subject_big accepts one frame or two frames")
		}
	case "stack916":
		return poster.Spec{}, errors.New("stack916 is a short cover: use create_thumbnail with size short and layout stack916")
	default:
		return poster.Spec{}, fmt.Errorf("unknown layout %q", layout)
	}
	spec := poster.Spec{Size: []int{1280, 720}, Quality: 90, Layers: []poster.Layer{}}
	if layout != "" {
		spec.Layout = layout
	}
	if key := strings.TrimSpace(styleKey); key != "" {
		spec.Style = key
	}
	subjectBigPair := layout == "subject_big" && len(frames) == 2
	var subjectBox, hostBox poster.Box
	if subjectBigPair {
		g := poster.GeometryForLayout("subject_big", 1280, 720)
		subjectBox = g.LeftPanel
		hostBox = g.HostBox
	}
	for i, f := range frames {
		box := []float64{0, 0, 1280, 720}
		role := ""
		if subjectBigPair {
			chosen := subjectBox
			role = "subject"
			if i == 1 {
				chosen = hostBox
				role = "host"
			}
			box = []float64{chosen.X, chosen.Y, chosen.W, chosen.H}
		} else if len(frames) == 2 {
			if i == 0 {
				box = []float64{0, 0, 640, 720}
			} else {
				box = []float64{640, 0, 640, 720}
			}
		} else if len(frames) == 3 {
			box = []float64{float64(i) * 1280 / 3, 0, 1280.0 / 3, 720}
		}
		l := poster.Layer{Type: "frame", Video: f.VideoID, T: f.T, Box: box, Fit: "cover", Role: role}
		if f.Crop != nil {
			l.Crop = []float64{f.Crop.X, f.Crop.Y, f.Crop.X + f.Crop.W, f.Crop.Y + f.Crop.H}
		}
		spec.Layers = append(spec.Layers, l)
	}
	if len(words) > 0 {
		spec.Override = style
		lines := make([]poster.Word, 0, len(words))
		for _, w := range words {
			v := w
			lines = append(lines, poster.Word{&v, nil})
		}
		spec.Layers = append(spec.Layers, poster.Layer{Type: "text", Words: lines, XY: []float64{640, 40}, Size: 150, Anchor: "center", MaxW: 1180})
	}
	return spec, poster.ValidateSpec(spec)
}
