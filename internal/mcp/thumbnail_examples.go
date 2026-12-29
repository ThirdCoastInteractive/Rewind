package mcp

import (
	"context"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const listThumbnailExamplesDescription = "Read-only worked thumbnail calls an agent can copy. subject_big is the landscape host picture-in-picture cover from make_thumbnail. stack916 is the 1080x1920 short from create_thumbnail. Photo grade uses set_thumbnail_grade. clipart_sticker places a FreeSVG drawing with add_thumbnail_sticker. Publishing the selected cover onto a YouTube video the account already owns uses set_youtube_thumbnail and does not upload the video again."

const (
	exampleProjectID   = "11111111-1111-1111-1111-111111111111"
	exampleThumbnailID = "11111111-1111-1111-1111-111111111111"
	exampleAccountID   = "55555555-5555-5555-5555-555555555555"
	exampleSubjectVid  = "33333333-3333-3333-3333-333333333333"
	exampleHostVid     = "44444444-4444-4444-4444-444444444444"
	exampleYouTubeID   = "abcdefghijk"
)

type thumbnailExampleCall struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
}

type thumbnailExample struct {
	Name  string                 `json:"name"`
	Does  string                 `json:"does"`
	Calls []thumbnailExampleCall `json:"calls"`
}

// registerThumbnailExampleTools publishes the static worked-call catalog.
// It does not read a database.
func registerThumbnailExampleTools(srv *mcpsdk.Server) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_thumbnail_examples", Description: listThumbnailExamplesDescription}, listThumbnailExamples)
}

func listThumbnailExamples(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
	if err := requireThumbnailRead(ctx); err != nil {
		return nil, nil, err
	}
	return jsonResult(map[string]any{"examples": thumbnailWorkedExamples()})
}

func thumbnailWorkedExamples() []thumbnailExample {
	thumb := func(extra map[string]any) map[string]any {
		args := map[string]any{
			"thumbnail_id": exampleThumbnailID,
			"rev":          3,
		}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	return []thumbnailExample{
		{
			Name: "subject_big_host_pip",
			Does: "Landscape cover. Frame 0 is the subject and frame 1 is the host box.",
			Calls: []thumbnailExampleCall{{
				Tool: "make_thumbnail",
				Arguments: map[string]any{
					"project_id": exampleProjectID,
					"layout":     "subject_big",
					"style_key":  "kino",
					"dry_run":    false,
					"frames": []any{
						map[string]any{"video_id": exampleSubjectVid, "t": 12.4},
						map[string]any{"video_id": exampleHostVid, "t": 86.5},
					},
					"words": []string{"WRONG", "PERSON"},
				},
			}},
		},
		{
			Name: "short_stack",
			Does: "1080x1920 short.",
			Calls: []thumbnailExampleCall{{
				Tool: "create_thumbnail",
				Arguments: map[string]any{
					"project_id": exampleProjectID,
					"size":       "short",
					"layout":     "stack916",
					"style":      "lemonparty",
				},
			}},
		},
		{
			Name: "face_bobble",
			Does: "Face cutout and a big head on frame 0.",
			Calls: []thumbnailExampleCall{
				{
					Tool: "cut_thumbnail_background",
					Arguments: thumb(map[string]any{
						"index": 0,
						"mask":  "face",
					}),
				},
				{
					Tool: "set_thumbnail_bobblehead",
					Arguments: thumb(map[string]any{
						"index": 0,
					}),
				},
			},
		},
		{
			Name: "sticker_pop",
			Does: "Sticker pop on frame 0.",
			Calls: []thumbnailExampleCall{{
				Tool: "set_thumbnail_pop",
				Arguments: thumb(map[string]any{
					"index": 0,
					"pop":   "sticker",
				}),
			}},
		},
		{
			Name: "graded_border",
			Does: "Punch the photo and ring it in the accent colour.",
			Calls: []thumbnailExampleCall{
				{
					Tool: "set_thumbnail_grade",
					Arguments: thumb(map[string]any{
						"index":    0,
						"sat":      1.35,
						"contrast": 1.15,
					}),
				},
				{
					Tool: "set_thumbnail_border",
					Arguments: thumb(map[string]any{
						"index": 0,
						"color": "accent",
					}),
				},
			},
		},
		{
			Name: "vignette_tilt_shadow",
			Does: "Darken the corners, tilt the frame, and drop a card shadow.",
			Calls: []thumbnailExampleCall{
				{
					Tool: "set_thumbnail_vignette",
					Arguments: thumb(map[string]any{
						"index": 0,
						"on":    true,
					}),
				},
				{
					Tool: "set_thumbnail_tilt",
					Arguments: thumb(map[string]any{
						"index":   0,
						"degrees": -4,
					}),
				},
				{
					Tool: "set_thumbnail_shadow",
					Arguments: thumb(map[string]any{
						"index": 0,
						"on":    true,
					}),
				},
			},
		},
		{
			Name: "clipart_sticker",
			Does: "Place a FreeSVG drawing in a box. The drawing stays SVG until the cover JPEG is encoded. Rotate 0 is upright; this example tilts it by -4 degrees.",
			Calls: []thumbnailExampleCall{
				{
					Tool: "add_thumbnail_sticker",
					Arguments: thumb(map[string]any{
						"svg_id": "75119",
						"box":    []any{900, 40, 280, 280},
						"rotate": -4,
					}),
				},
			},
		},
		{
			Name: "publish_cover",
			Does: "Render, select the cover, then set it on a YouTube video the account already owns.",
			Calls: []thumbnailExampleCall{
				{
					Tool:      "render_thumbnail",
					Arguments: thumb(map[string]any{}),
				},
				{
					Tool: "set_project_thumbnail",
					Arguments: map[string]any{
						"project_id":   exampleProjectID,
						"thumbnail_id": exampleThumbnailID,
						"rev":          3,
					},
				},
				{
					Tool: "set_youtube_thumbnail",
					Arguments: map[string]any{
						"account_id":   exampleAccountID,
						"video_id":     exampleYouTubeID,
						"project_id":   exampleProjectID,
						"thumbnail_id": exampleThumbnailID,
					},
				},
			},
		},
	}
}
