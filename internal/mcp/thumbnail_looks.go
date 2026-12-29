package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/thumbs"
)

const setThumbnailGradeDescription = "Set saturation and contrast on the frame layer at index. sat is from 0.25 to 2. contrast is from 0.5 to 1.8. At least one of sat or contrast is required. An omitted value leaves that setting unchanged. shout replaces this grade with saturation 1.35 and contrast 1.15."

const setThumbnailBorderDescription = "Set the border on the frame layer at index. Empty color means accent. Omitted width means 10 pixels. Width 0 clears the border. Width is a pixel width from 0 to 40."

const setThumbnailVignetteDescription = "Turn the vignette on or off for the frame layer at index. On darkens the corners."

const setThumbnailShadowDescription = "Turn the card shadow on or off for the frame layer at index."

const setThumbnailTiltDescription = "Tilt the frame layer at index. degrees is from -6 to 8. 0 leaves a plain frame upright. A sticker whose degrees are 0 still uses the renderer's built-in sticker tilt."

type setThumbnailGradeArgs struct {
	ThumbnailID string   `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string   `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int     `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int      `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	Sat         *float64 `json:"sat,omitempty" jsonschema:"Saturation from 0.25 to 2. Omit it to leave saturation unchanged."`
	Contrast    *float64 `json:"contrast,omitempty" jsonschema:"Contrast from 0.5 to 1.8. Omit it to leave contrast unchanged."`
}

type setThumbnailBorderArgs struct {
	ThumbnailID string   `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string   `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int     `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int      `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	Color       string   `json:"color,omitempty" jsonschema:"Border colour. Empty means accent. Otherwise accent or a #RGB or #RRGGBB hex colour."`
	Width       *float64 `json:"width,omitempty" jsonschema:"Border width in pixels from 0 to 40. Omitted means 10. 0 clears the border."`
}

type setThumbnailVignetteArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int    `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	On          bool   `json:"on" jsonschema:"True darkens the corners. False turns the vignette off."`
}

type setThumbnailShadowArgs struct {
	ThumbnailID string `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int   `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int    `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	On          bool   `json:"on" jsonschema:"True draws the card shadow. False turns it off."`
}

type setThumbnailTiltArgs struct {
	ThumbnailID string  `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string  `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int    `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	Index       int     `json:"index,omitempty" jsonschema:"Zero-based frame layer index. Omitted means 0."`
	Degrees     float64 `json:"degrees" jsonschema:"Tilt in degrees from -6 to 8. 0 leaves a plain frame upright. A sticker with 0 still uses the built-in sticker tilt."`
}

// registerThumbnailLookTools publishes thumbnail grade, border, vignette, shadow, and tilt tools.
// A nil service still registers every tool. Handlers report that the service is unavailable until one is set.
func registerThumbnailLookTools(srv *mcpsdk.Server, service *thumbs.Service) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_grade", Description: setThumbnailGradeDescription}, setThumbnailGrade(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_border", Description: setThumbnailBorderDescription}, setThumbnailBorder(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_vignette", Description: setThumbnailVignetteDescription}, setThumbnailVignette(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_shadow", Description: setThumbnailShadowDescription}, setThumbnailShadow(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_tilt", Description: setThumbnailTiltDescription}, setThumbnailTilt(service))
}

func setThumbnailGrade(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *setThumbnailGradeArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setThumbnailGradeArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &setThumbnailGradeArgs{}
		}
		ac, id, err := beginThumbnailLook(ctx, service, args.ThumbnailID, args.ID)
		if err != nil {
			return nil, nil, err
		}
		if err = rejectGrade(args.Sat, args.Contrast); err != nil {
			return nil, nil, err
		}
		thumb, err := service.SetGrade(ctx, ac, id, args.Rev, args.Index, args.Sat, args.Contrast)
		if err != nil {
			return finishThumbnailLook(err, nil)
		}
		return jsonResult(map[string]any{"rev": thumb.Rev, "index": args.Index, "sat": args.Sat, "contrast": args.Contrast})
	}
}

func setThumbnailBorder(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *setThumbnailBorderArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setThumbnailBorderArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &setThumbnailBorderArgs{}
		}
		ac, id, err := beginThumbnailLook(ctx, service, args.ThumbnailID, args.ID)
		if err != nil {
			return nil, nil, err
		}
		if args.Width != nil && !lookInRange(*args.Width, 0, 40) {
			return nil, nil, errors.New("border width must be from 0 to 40")
		}
		thumb, err := service.SetBorder(ctx, ac, id, args.Rev, args.Index, args.Color, args.Width)
		if err != nil {
			return finishThumbnailLook(err, nil)
		}
		return jsonResult(map[string]any{"rev": thumb.Rev, "index": args.Index, "color": args.Color, "width": args.Width})
	}
}

func setThumbnailVignette(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *setThumbnailVignetteArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setThumbnailVignetteArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &setThumbnailVignetteArgs{}
		}
		ac, id, err := beginThumbnailLook(ctx, service, args.ThumbnailID, args.ID)
		if err != nil {
			return nil, nil, err
		}
		thumb, err := service.SetVignette(ctx, ac, id, args.Rev, args.Index, args.On)
		if err != nil {
			return finishThumbnailLook(err, nil)
		}
		return jsonResult(map[string]any{"rev": thumb.Rev, "index": args.Index, "on": args.On})
	}
}

func setThumbnailShadow(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *setThumbnailShadowArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setThumbnailShadowArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &setThumbnailShadowArgs{}
		}
		ac, id, err := beginThumbnailLook(ctx, service, args.ThumbnailID, args.ID)
		if err != nil {
			return nil, nil, err
		}
		thumb, err := service.SetShadow(ctx, ac, id, args.Rev, args.Index, args.On)
		if err != nil {
			return finishThumbnailLook(err, nil)
		}
		return jsonResult(map[string]any{"rev": thumb.Rev, "index": args.Index, "on": args.On})
	}
}

func setThumbnailTilt(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *setThumbnailTiltArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setThumbnailTiltArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &setThumbnailTiltArgs{}
		}
		ac, id, err := beginThumbnailLook(ctx, service, args.ThumbnailID, args.ID)
		if err != nil {
			return nil, nil, err
		}
		if !lookInRange(args.Degrees, -6, 8) {
			return nil, nil, errors.New("degrees must be from -6 to 8")
		}
		thumb, err := service.SetTilt(ctx, ac, id, args.Rev, args.Index, args.Degrees)
		if err != nil {
			return finishThumbnailLook(err, nil)
		}
		return jsonResult(map[string]any{"rev": thumb.Rev, "index": args.Index, "degrees": args.Degrees})
	}
}

func beginThumbnailLook(ctx context.Context, service *thumbs.Service, thumbnailID, id string) (thumbs.Actor, pgtype.UUID, error) {
	if err := requireWrite(ctx); err != nil {
		return thumbs.Actor{}, pgtype.UUID{}, err
	}
	if service == nil {
		return thumbs.Actor{}, pgtype.UUID{}, errors.New("thumbnail service is unavailable")
	}
	parsed, err := thumbID(&thumbnailToolArgs{ThumbnailID: thumbnailID, ID: id})
	if err != nil {
		return thumbs.Actor{}, pgtype.UUID{}, err
	}
	ac, err := actor(ctx)
	if err != nil {
		return thumbs.Actor{}, pgtype.UUID{}, err
	}
	return ac, parsed, nil
}

func finishThumbnailLook(err error, out map[string]any) (*mcpsdk.CallToolResult, any, error) {
	if err == nil {
		return jsonResult(out)
	}
	var conflict *thumbs.ConflictError
	if errors.As(err, &conflict) {
		return &mcpsdk.CallToolResult{IsError: true}, map[string]any{
			"error":       "revision_conflict",
			"code":        "revision_conflict",
			"current_rev": conflict.CurrentRev,
			"last_editor": map[string]any{"kind": conflict.LastEditor.Kind, "name": conflict.LastEditor.Name},
		}, nil
	}
	return nil, nil, err
}

func rejectGrade(sat, contrast *float64) error {
	if sat == nil && contrast == nil {
		return errors.New("sat or contrast is required")
	}
	if sat != nil && !lookInRange(*sat, 0.25, 2) {
		return errors.New("sat must be from 0.25 to 2")
	}
	if contrast != nil && !lookInRange(*contrast, 0.5, 1.8) {
		return errors.New("contrast must be from 0.5 to 1.8")
	}
	return nil
}

func lookInRange(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}

func actor(ctx context.Context) (thumbs.Actor, error) {
	tok := tokenFrom(ctx)
	if tok == nil || !tok.UserID.Valid {
		return thumbs.Actor{}, errors.New("authenticated actor required")
	}
	return thumbs.Actor{UserID: tok.UserID, ActorID: tok.ID, Kind: "bot", Name: tok.Name}, nil
}

func thumbID(a *thumbnailToolArgs) (pgtype.UUID, error) {
	if a == nil {
		return pgtype.UUID{}, errors.New("arguments are required")
	}
	raw := a.ThumbnailID
	if raw == "" {
		raw = a.ID
	}
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("invalid thumbnail_id")
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}
