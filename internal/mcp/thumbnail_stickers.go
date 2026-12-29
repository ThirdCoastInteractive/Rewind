package mcp

import (
	"context"
	"errors"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/clipart"
	"thirdcoast.systems/rewind/internal/thumbs"
)

const searchClipartDescription = "Search FreeSVG drawings for a thumbnail sticker. Read-only. Requires a FreeSVG sign-in on the admin clipart page. page starts at 1 and stops at 100. An empty query lists drawings. Each drawing includes svg_id and the public download URL. The saved sign-in is not sent to that download URL."

const addThumbnailStickerDescription = "Add a FreeSVG drawing as an SVG sticker layer. Requires mcp:write and a FreeSVG sign-in. svg_id is the numeric FreeSVG id. box is output pixels [x,y,w,h]. rotate is degrees from -6 to 8, and 0 stays upright. At most 8 svg drawings. The file stays SVG until the cover JPEG is encoded. A failed download does not change the draft."

type searchClipartArgs struct {
	Query string `json:"query,omitempty" jsonschema:"Words to search. Empty lists recent FreeSVG drawings."`
	Page  int    `json:"page,omitempty" jsonschema:"Page number from 1 to 100. Omit it for the first page."`
}

type addThumbnailStickerArgs struct {
	ThumbnailID string    `json:"thumbnail_id,omitempty" jsonschema:"Thumbnail UUID."`
	ID          string    `json:"id,omitempty" jsonschema:"Thumbnail UUID when thumbnail_id is omitted."`
	Rev         *int      `json:"rev,omitempty" jsonschema:"Current revision. A stale rev is a revision conflict."`
	SVGID       string    `json:"svg_id,omitempty" jsonschema:"Numeric FreeSVG drawing id, up to 12 digits."`
	Box         []float64 `json:"box,omitempty" jsonschema:"Output box [x,y,w,h] in pixels."`
	Rotate      float64   `json:"rotate,omitempty" jsonschema:"Degrees from -6 to 8. 0 stays upright."`
}

// registerThumbnailStickerTools publishes FreeSVG search and the SVG sticker writer.
func registerThumbnailStickerTools(srv *mcpsdk.Server, service *thumbs.Service, drawings *clipart.Store) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "search_clipart", Description: searchClipartDescription}, searchClipart(drawings))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "add_thumbnail_sticker", Description: addThumbnailStickerDescription}, addThumbnailSticker(service))
}

func searchClipart(drawings *clipart.Store) func(context.Context, *mcpsdk.CallToolRequest, *searchClipartArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *searchClipartArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		if drawings == nil {
			return nil, nil, errClipartUnavailable
		}
		query := ""
		page := 0
		if args != nil {
			query = args.Query
			page = args.Page
		}
		items, err := drawings.Search(ctx, query, page)
		if err != nil {
			return nil, nil, err
		}
		if page == 0 {
			page = 1
		}
		return jsonResult(map[string]any{"drawings": items, "page": page})
	}
}

func addThumbnailSticker(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *addThumbnailStickerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *addThumbnailStickerArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if service == nil {
			return nil, nil, errClipartUnavailable
		}
		if args == nil {
			args = &addThumbnailStickerArgs{}
		}
		ac, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		id, err := thumbID(&thumbnailToolArgs{ThumbnailID: args.ThumbnailID, ID: args.ID})
		if err != nil {
			return nil, nil, err
		}
		thumb, index, err := service.AddSVGSticker(ctx, ac, id, args.Rev, "freesvg", strings.TrimSpace(args.SVGID), args.Box, args.Rotate)
		if err != nil {
			return finishThumbnailLook(err, nil)
		}
		return jsonResult(map[string]any{
			"thumbnail_id": uuidString(thumb.ID),
			"rev":          thumb.Rev,
			"index":        index,
			"svg_source":   "freesvg",
			"svg_id":       strings.TrimSpace(args.SVGID),
			"rotate":       args.Rotate,
		})
	}
}

var errClipartUnavailable = errors.New("clipart is unavailable")
