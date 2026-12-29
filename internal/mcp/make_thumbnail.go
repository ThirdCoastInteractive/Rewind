// The parent wires registerMakeThumbnailTools into NewServer.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
)

// Querier check: DatabaseConnection's pool methods satisfy poster.Querier.
var _ poster.Querier = (*db.DatabaseConnection)(nil)

const makeThumbnailDescription = "Compose one 1280x720 PNG from real ffmpeg frames and rendered words. Each frame is extracted at t from that video file. crop is optional source pixels and is clipped before scaling. Styles merge the show, then the subject, then the project. An unknown project id, a missing video, or a missing file is not found. Requires mcp:write. dry_run writes nothing and returns would_write and the output size 1280x720. An empty template keeps this 1280x720 alias. The same examined cover returns unchanged and stop. A deterministic defect returns cover_rejected and change_cover. retryable false is final. Does not synthesize a face or a scene. thumbnail_path is the file publish_stitch_youtube uploads when that argument is set. This tool does not upload."

type thumbCropArg struct {
	X float64 `json:"x" jsonschema:"Crop x in source pixels"`
	Y float64 `json:"y" jsonschema:"Crop y in source pixels"`
	W float64 `json:"w" jsonschema:"Crop width in source pixels"`
	H float64 `json:"h" jsonschema:"Crop height in source pixels"`
}

type thumbFrame struct {
	VideoID string        `json:"video_id" jsonschema:"Archive video UUID. A missing video or file is not found."`
	T       float64       `json:"t" jsonschema:"Timestamp in seconds"`
	Crop    *thumbCropArg `json:"crop,omitempty" jsonschema:"Optional source rectangle in pixels. Clipped before scaling. Omit to scale the full frame."`
}

type makeThumbnailArgs struct {
	ProjectID string       `json:"project_id" jsonschema:"Stitch project UUID. An unknown project is not found."`
	Frames    []thumbFrame `json:"frames" jsonschema:"Real frames to composite, in order."`
	Words     []string     `json:"words,omitempty" jsonschema:"Words drawn on the thumbnail."`
	Style     poster.Style `json:"style,omitempty" jsonschema:"Project text style override. Empty fields do not clear the show or person style."`
	DryRun    bool         `json:"dry_run,omitempty" jsonschema:"Write nothing and return would_write plus the output size 1280x720."`
}

type thumbLoaded struct {
	Owner   pgtype.UUID
	Project poster.Style
}

type thumbnailDeps struct {
	load   func(context.Context, pgtype.UUID) (thumbLoaded, error)
	render func(context.Context, thumbLoaded, *makeThumbnailArgs) (image.Image, error)
	save   func(context.Context, pgtype.UUID, pgtype.UUID, image.Image) (string, error)
}

func registerMakeThumbnailTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "make_thumbnail", Description: makeThumbnailDescription}, makeThumbnail(dbc))
}

func makeThumbnail(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *makeThumbnailArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *makeThumbnailArgs) (*mcpsdk.CallToolResult, any, error) {
		return runMakeThumbnail(ctx, args, thumbnailDeps{
			load: func(ctx context.Context, id pgtype.UUID) (thumbLoaded, error) {
				if dbc == nil || dbc.Pool == nil {
					return thumbLoaded{}, errNotFound
				}
				tok := tokenFrom(ctx)
				if tok == nil {
					return thumbLoaded{}, errNotFound
				}
				return loadThumbProject(ctx, dbc, tok.UserID, id)
			},
			render: func(ctx context.Context, loaded thumbLoaded, args *makeThumbnailArgs) (image.Image, error) {
				return renderThumbnail(ctx, dbc, loaded, args)
			},
			save: func(ctx context.Context, owner, project pgtype.UUID, img image.Image) (string, error) {
				return saveThumb(ctx, dbc, owner, project, img)
			},
		})
	}
}

func runMakeThumbnail(ctx context.Context, args *makeThumbnailArgs, deps thumbnailDeps) (*mcpsdk.CallToolResult, any, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, nil, err
	}
	if args == nil || strings.TrimSpace(args.ProjectID) == "" {
		return nil, nil, errNotFound
	}
	id, err := parseUUID(args.ProjectID)
	if err != nil {
		return nil, nil, errNotFound
	}
	if deps.load == nil {
		return nil, nil, errNotFound
	}
	loaded, err := deps.load(ctx, id)
	if err != nil {
		if errors.Is(err, errNotFound) || errors.Is(err, poster.ErrNotFound) || errors.Is(err, stitch.ErrNotFound) {
			return nil, nil, errNotFound
		}
		return nil, nil, err
	}
	if args.DryRun {
		return jsonResult(map[string]any{
			"dry_run":        true,
			"status":         "would_write",
			"project_id":     uuidString(id),
			"width":          poster.Width,
			"height":         poster.Height,
			"size":           "1280x720",
			"thumbnail_path": poster.ThumbnailFile(uuidString(id)),
		})
	}
	if deps.render == nil || deps.save == nil {
		return nil, nil, fmt.Errorf("thumbnail was not written")
	}
	img, err := deps.render(ctx, loaded, args)
	if err != nil {
		if errors.Is(err, errNotFound) || errors.Is(err, poster.ErrNotFound) {
			return nil, nil, errNotFound
		}
		return nil, nil, err
	}
	path, err := deps.save(ctx, loaded.Owner, id, img)
	if err != nil {
		if errors.Is(err, errNotFound) || errors.Is(err, poster.ErrNotFound) {
			return nil, nil, errNotFound
		}
		return nil, nil, err
	}
	return jsonResult(map[string]any{
		"project_id":     uuidString(id),
		"thumbnail_path": path,
		"width":          poster.Width,
		"height":         poster.Height,
		"size":           "1280x720",
	})
}

func loadThumbProject(ctx context.Context, dbc *db.DatabaseConnection, caller, project pgtype.UUID) (thumbLoaded, error) {
	owner, err := stitch.NewStore(dbc).ResolveOwner(ctx, caller, project)
	if err != nil {
		if errors.Is(err, stitch.ErrNotFound) {
			return thumbLoaded{}, errNotFound
		}
		return thumbLoaded{}, err
	}
	style, err := poster.LoadProjectStyle(ctx, dbc, uuidString(project), uuidString(owner))
	if err != nil {
		if errors.Is(err, poster.ErrNotFound) {
			return thumbLoaded{}, errNotFound
		}
		return thumbLoaded{}, err
	}
	return thumbLoaded{Owner: owner, Project: style}, nil
}

func renderThumbnail(ctx context.Context, dbc *db.DatabaseConnection, loaded thumbLoaded, args *makeThumbnailArgs) (image.Image, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errNotFound
	}
	if args == nil || len(args.Frames) == 0 {
		return nil, fmt.Errorf("frames are required")
	}
	imgs := make([]image.Image, 0, len(args.Frames))
	crops := make([]*poster.Crop, 0, len(args.Frames))
	var show, person poster.Style
	showSet, personSet := false, false
	for _, fr := range args.Frames {
		img, crop, showID, err := extractThumbFrame(ctx, dbc, fr)
		if err != nil {
			return nil, err
		}
		imgs = append(imgs, img)
		crops = append(crops, crop)
		if !showSet && showID != "" {
			s, err := poster.LoadShowStyle(ctx, dbc, showID)
			if err != nil {
				return nil, err
			}
			show = s
			showSet = true
		}
		if !personSet {
			s, err := poster.FramePersonStyle(ctx, dbc, strings.TrimSpace(fr.VideoID), fr.T)
			if err != nil {
				return nil, err
			}
			if s.Name != "" || s.FontFile != "" || s.FontSize != nil || s.Outline != nil || s.Shadow != nil || s.Glow != nil || s.Fill != nil || s.TwoTone != nil || s.Highlight != nil || s.Rotation != nil {
				person = s
				personSet = true
			}
		}
	}
	style := poster.ResolveStyles(show, person, poster.MergeStyles(loaded.Project, args.Style))
	return poster.Compose(imgs, crops, args.Words, style)
}

func extractThumbFrame(ctx context.Context, dbc *db.DatabaseConnection, fr thumbFrame) (image.Image, *poster.Crop, string, error) {
	id := strings.TrimSpace(fr.VideoID)
	if _, err := parseUUID(id); err != nil {
		return nil, nil, "", errNotFound
	}
	file, err := poster.LoadVideoFile(ctx, dbc, id)
	if err != nil {
		if errors.Is(err, poster.ErrNotFound) {
			return nil, nil, "", errNotFound
		}
		return nil, nil, "", err
	}
	asset, err := frames.Resolve(id, file.Path, 0)
	if err != nil || strings.TrimSpace(asset.File) == "" {
		return nil, nil, "", errNotFound
	}
	st, err := os.Stat(asset.File)
	if err != nil || !st.Mode().IsRegular() {
		return nil, nil, "", errNotFound
	}
	img, err := poster.ExtractFrame(ctx, asset.File, fr.T)
	if err != nil {
		if errors.Is(err, poster.ErrNotFound) {
			return nil, nil, "", errNotFound
		}
		return nil, nil, "", err
	}
	return img, toPosterCrop(fr.Crop), file.ShowID, nil
}

func toPosterCrop(c *thumbCropArg) *poster.Crop {
	if c == nil || c.W <= 0 || c.H <= 0 {
		return nil
	}
	return &poster.Crop{
		X: int(math.Round(c.X)),
		Y: int(math.Round(c.Y)),
		W: int(math.Round(c.W)),
		H: int(math.Round(c.H)),
	}
}

func saveThumb(ctx context.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID, img image.Image) (string, error) {
	if dbc == nil || dbc.Pool == nil {
		return "", errNotFound
	}
	path := poster.ThumbnailFile(uuidString(project))
	if err := poster.WritePNG(path, img); err != nil {
		return "", err
	}
	if err := poster.SetThumbnailPath(ctx, dbc, uuidString(project), path, uuidString(owner)); err != nil {
		if errors.Is(err, poster.ErrNotFound) {
			return "", errNotFound
		}
		return "", err
	}
	return path, nil
}
