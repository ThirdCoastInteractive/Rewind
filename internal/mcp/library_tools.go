package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/imagegen"
	"thirdcoast.systems/rewind/internal/library"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbs"
)

// registerLibraryTools publishes the shared library and image_gen jobs.
// A nil database registers the tools and returns an error when they are called.
func registerLibraryTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection, exportsDir string, service *thumbs.Service) {
	store := library.New(dbc, exportsDir)
	queries := func(ctx context.Context) *db.Queries {
		if dbc == nil {
			return nil
		}
		return dbc.Queries(ctx)
	}
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "submit_image_job", Description: "Queue one SDXL-Lightning background or clipart. The same prompt, seed, size, and mode return the existing ml_jobs row. Photographs and frame ids are rejected. This does not render a thumbnail."}, submitImageJob(queries))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_image_job", Description: "Read one image_gen job. Progress is step and steps, not a percent."}, getImageJob(queries))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "cancel_image_job", Description: "Cancel one image_gen job. A cancelled run does not publish a library version."}, cancelImageJob(queries))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_library_assets", Description: "List library plates and clipart visible to this owner, including shared rows."}, listLibrary(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "search_library_assets", Description: "Search library plates and clipart by title. Shared rows and this owner's rows are visible."}, listLibrary(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_library_asset", Description: "Read one library asset head. Another owner's private row is not found."}, getLibraryAsset(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "create_library_upload", Description: "Open a one-hour library upload. The response has an upload id and no filesystem path."}, createLibraryUpload(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "finalize_library_upload", Description: "Store PNG bytes for one upload id. A path field is rejected. The same hash is not a second blob."}, finalizeLibraryUpload(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "import_library_url", Description: "Import a public PNG or JPEG into the library. Loopback, private, and link-local addresses are refused."}, importLibraryURL(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "save_library_asset", Description: "Save a PNG into the library as a new immutable version. This is not selecting a thumbnail or publishing a video."}, saveLibraryAsset(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "add_thumbnail_plate", Description: "Pin one library plate on a thumbnail. rev is required. The plate is generated art, not a photograph."}, addLibraryLayer(service, "plate"))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "add_thumbnail_clipart", Description: "Pin one library clipart version on a thumbnail. rev is required. The same version can be pinned by more than one project."}, addLibraryLayer(service, "clipart"))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_layer_lock", Description: "Lock or unlock one thumbnail layer. rev is required. Unlocking does not move the layer."}, setLibraryLock(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_layer_visible", Description: "Show or hide one thumbnail layer. rev is required."}, setLibraryVisible(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_thumbnail_mask", Description: "Point a frame at a loose crop, a face crop, or a stored subject mask. rev is required."}, setLibraryMask(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "capture_subject_mask", Description: "Store one subject matte when the segmenter is already installed. A missing matte does not change the thumbnail. rev is required."}, captureLibraryMask(service))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "archive_library_asset", Description: "Archive a library catalog row. Pinned versions stay readable."}, archiveLibrary(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_library_version", Description: "Delete an unreferenced library version. A version that a thumbnail still pins is refused."}, deleteLibraryVersion(store))
}

type imageJobArgs struct {
	Prompt    string `json:"prompt,omitempty" jsonschema:"What the plate or clipart should show. People are refused by the negative prompt."`
	Negative  string `json:"negative,omitempty" jsonschema:"Extra negative prompt. The fixed people-and-text negative is always included."`
	Seed      int64  `json:"seed,omitempty" jsonschema:"Sampler seed."`
	Width     int    `json:"width,omitempty" jsonschema:"Multiple of 64 from 512 through 1024. Omit both sides for 1024."`
	Height    int    `json:"height,omitempty" jsonschema:"Multiple of 64 from 512 through 1024."`
	Mode      string `json:"mode,omitempty" jsonschema:"background or clipart."`
	VideoID   string `json:"video_id,omitempty" jsonschema:"Optional archive video UUID. Shared clipart leaves this empty."`
	ProjectID string `json:"project_id,omitempty" jsonschema:"Stitch project UUID stored on the job. It does not create a thumbnail."`
	FrameID   string `json:"frame_id,omitempty" jsonschema:"Rejected. Photographs are not an input."`
	JobID     string `json:"job_id,omitempty" jsonschema:"ml_jobs UUID."`
}

type libraryAssetArgs struct {
	AssetID   string `json:"asset_id,omitempty" jsonschema:"Library asset UUID."`
	VersionID string `json:"library_version_id,omitempty" jsonschema:"Immutable library version UUID."`
	UploadID  string `json:"upload_id,omitempty" jsonschema:"Library upload session UUID."`
	Kind      string `json:"kind,omitempty" jsonschema:"plate or clipart."`
	Title     string `json:"title,omitempty"`
	Query     string `json:"query,omitempty"`
	ShowKey   string `json:"show_key,omitempty"`
	URL       string `json:"url,omitempty" jsonschema:"Public http(s) image URL."`
	PNG       string `json:"png,omitempty" jsonschema:"Base64 PNG bytes."`
	Path      string `json:"path,omitempty" jsonschema:"Rejected. A filesystem path is not a library object."`
}

type libraryLayerArgs struct {
	ThumbnailID      string    `json:"thumbnail_id,omitempty"`
	ID               string    `json:"id,omitempty"`
	Rev              *int      `json:"rev,omitempty" jsonschema:"Current thumbnail revision. Required."`
	Index            int       `json:"index,omitempty"`
	LibraryVersionID string    `json:"library_version_id,omitempty"`
	Locked           bool      `json:"locked,omitempty"`
	Visible          bool      `json:"visible,omitempty"`
	Mask             string    `json:"mask,omitempty" jsonschema:"Empty, face, or subject."`
	MaskAssetID      string    `json:"mask_asset_id,omitempty"`
	Box              []float64 `json:"box,omitempty" jsonschema:"x, y, width, height for clipart."`
}

func submitImageJob(queries func(context.Context) *db.Queries) func(context.Context, *mcpsdk.CallToolRequest, *imageJobArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *imageJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			args = &imageJobArgs{}
		}
		actor, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		var video pgtype.UUID
		if strings.TrimSpace(args.VideoID) != "" {
			if err = video.Scan(args.VideoID); err != nil {
				return nil, nil, errors.New("invalid video_id")
			}
		}
		req := imagegen.Request{
			Prompt: args.Prompt, Negative: args.Negative, Seed: args.Seed,
			Width: args.Width, Height: args.Height, Mode: args.Mode, FrameID: args.FrameID,
			OwnerID: actor.UserID.String(), ProjectID: args.ProjectID,
		}
		row, err := imagegen.Enqueue(ctx, queries(ctx), video, req)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(imageJobView(row))
	}
}

func getImageJob(queries func(context.Context) *db.Queries) func(context.Context, *mcpsdk.CallToolRequest, *imageJobArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *imageJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		q := queries(ctx)
		if q == nil || args == nil {
			return nil, nil, errors.New("image generation queue is unavailable")
		}
		var id pgtype.UUID
		if err := id.Scan(args.JobID); err != nil {
			return nil, nil, errors.New("invalid job_id")
		}
		row, err := q.GetMLJob(ctx, id)
		if err != nil || row == nil || row.Kind != imagegen.Kind {
			return nil, nil, errors.New("image generation job not found")
		}
		return jsonResult(imageJobView(row))
	}
}

func cancelImageJob(queries func(context.Context) *db.Queries) func(context.Context, *mcpsdk.CallToolRequest, *imageJobArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *imageJobArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		q := queries(ctx)
		if q == nil || args == nil {
			return nil, nil, errors.New("image generation queue is unavailable")
		}
		var id pgtype.UUID
		if err := id.Scan(args.JobID); err != nil {
			return nil, nil, errors.New("invalid job_id")
		}
		n, err := q.CancelMLJob(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"job_id": args.JobID, "cancelled": n > 0})
	}
}

func imageJobView(row *db.MlJob) map[string]any {
	if row == nil {
		return map[string]any{}
	}
	step, steps := checkpointSteps(row.Checkpoint)
	out := map[string]any{
		"job_id": row.ID.String(), "status": row.Status, "kind": row.Kind,
		"step": step, "steps": steps, "error": row.LastError,
	}
	if version := checkpointString(row.Checkpoint, "library_version_id"); version != "" {
		out["library_version_id"] = version
	}
	if checkpointBool(row.Checkpoint, "fixture") {
		out["fixture"] = true
	}
	return out
}

func checkpointSteps(raw []byte) (int, int) {
	var body struct {
		Step  int `json:"step"`
		Steps int `json:"steps"`
	}
	_ = json.Unmarshal(raw, &body)
	return body.Step, body.Steps
}

func checkpointString(raw []byte, key string) string {
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	text, _ := body[key].(string)
	return text
}

func checkpointBool(raw []byte, key string) bool {
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return false
	}
	flag, _ := body[key].(bool)
	return flag
}

func listLibrary(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		who, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		if args == nil {
			args = &libraryAssetArgs{}
		}
		if store == nil || store.DB == nil {
			return nil, nil, errors.New("library is unavailable")
		}
		rows, err := store.Search(ctx, args.Kind, args.ShowKey, args.Query, who.UserID)
		if err != nil {
			return nil, nil, err
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, libraryVersionView(row))
		}
		return jsonResult(map[string]any{"assets": out})
	}
}

func getLibraryAsset(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		who, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		var id pgtype.UUID
		if args == nil || id.Scan(args.AssetID) != nil {
			return nil, nil, errors.New("invalid asset_id")
		}
		row, err := store.Visible(ctx, id, who.UserID)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(libraryVersionView(row))
	}
}

func libraryVersionView(row library.Version) map[string]any {
	return map[string]any{
		"asset_id": row.AssetID.String(), "library_version_id": row.ID.String(),
		"kind": row.Kind, "title": row.Title, "width": row.Width, "height": row.Height,
		"bytes": row.Bytes, "sha256": row.SHA256, "has_alpha": row.HasAlpha,
		"model_id": row.ModelID, "prompt": row.Prompt, "seed": row.Seed,
	}
}

func createLibraryUpload(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		who, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		id, exp, remain, err := store.CreateUpload(ctx, who.UserID)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"upload_id": id.String(), "expires": exp, "remaining_bytes": remain})
	}
}

func finalizeLibraryUpload(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		return savePNG(ctx, store, args, true)
	}
}

func saveLibraryAsset(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		return savePNG(ctx, store, args, false)
	}
}

func savePNG(ctx context.Context, store *library.Store, args *libraryAssetArgs, upload bool) (*mcpsdk.CallToolResult, any, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, nil, err
	}
	if args != nil && strings.TrimSpace(args.Path) != "" {
		return nil, nil, library.ErrUploadPath
	}
	who, err := actor(ctx)
	if err != nil {
		return nil, nil, err
	}
	if args == nil {
		return nil, nil, errors.New("png is required")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(args.PNG))
	if err != nil || len(raw) == 0 {
		return nil, nil, errors.New("png is required")
	}
	kind := args.Kind
	if kind == "" {
		kind = "clipart"
	}
	var saved library.Version
	if upload {
		var id pgtype.UUID
		if id.Scan(args.UploadID) != nil {
			return nil, nil, errors.New("invalid upload_id")
		}
		saved, err = store.FinalizeUpload(ctx, id, raw, kind, args.Title, who.UserID)
	} else {
		saved, err = store.Save(ctx, library.SaveInput{
			Kind: kind, Title: args.Title, Owner: who.UserID, PNG: raw, Source: "upload", CreatedBy: who.UserID,
		})
	}
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(libraryVersionView(saved))
}

func importLibraryURL(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args != nil && strings.TrimSpace(args.Path) != "" {
			return nil, nil, library.ErrUploadPath
		}
		who, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, library.ErrPrivateURL
		}
		body, mime, err := library.ImportURL(ctx, args.URL)
		if err != nil {
			return nil, nil, err
		}
		kind := args.Kind
		if kind == "" {
			kind = "clipart"
		}
		if mime == "image/jpeg" {
			return nil, nil, errors.New("import must be a png")
		}
		saved, err := store.Save(ctx, library.SaveInput{Kind: kind, Title: args.Title, Owner: who.UserID, PNG: body, Source: "import", CreatedBy: who.UserID})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(libraryVersionView(saved))
	}
}

func addLibraryLayer(service *thumbs.Service, kind string) func(context.Context, *mcpsdk.CallToolRequest, *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if service == nil {
			return nil, nil, errors.New("thumbnail service is unavailable")
		}
		if args == nil || strings.TrimSpace(args.LibraryVersionID) == "" {
			return nil, nil, errors.New("library_version_id is required")
		}
		rev, err := requiredRev(args.Rev)
		if err != nil {
			return nil, nil, err
		}
		who, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		id, err := thumbID(&thumbnailToolArgs{ThumbnailID: args.ThumbnailID, ID: args.ID})
		if err != nil {
			return nil, nil, err
		}
		input := thumbs.LayerInput{"type": kind, "library_version_id": args.LibraryVersionID}
		if kind == "clipart" {
			box := args.Box
			if len(box) != 4 {
				current, getErr := service.Get(ctx, who, id)
				if getErr != nil {
					return libraryToolError(getErr)
				}
				spec, parseErr := poster.ParseSpec(current.Spec)
				if parseErr != nil {
					return nil, nil, parseErr
				}
				w, h := 1280.0, 720.0
				if len(spec.Size) == 2 {
					w, h = float64(spec.Size[0]), float64(spec.Size[1])
				}
				box = []float64{w * 0.55, h * 0.35, w * 0.35, h * 0.45}
			}
			input["box"] = box
		}
		thumb, index, err := service.AddLayer(ctx, who, id, rev, input)
		if err != nil {
			return libraryToolError(err)
		}
		return jsonResult(map[string]any{"thumbnail_id": thumb.ID.String(), "rev": thumb.Rev, "index": index, "library_version_id": args.LibraryVersionID})
	}
}

func setLibraryLock(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
		return mutateLibraryLayer(ctx, service, args, func(who thumbs.Actor, id pgtype.UUID, rev *int) (thumbs.Thumbnail, error) {
			return service.SetLayerLocked(ctx, who, id, rev, args.Index, args.Locked)
		})
	}
}

func setLibraryVisible(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
		return mutateLibraryLayer(ctx, service, args, func(who thumbs.Actor, id pgtype.UUID, rev *int) (thumbs.Thumbnail, error) {
			return service.SetLayerVisible(ctx, who, id, rev, args.Index, args.Visible)
		})
	}
}

func setLibraryMask(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
		return mutateLibraryLayer(ctx, service, args, func(who thumbs.Actor, id pgtype.UUID, rev *int) (thumbs.Thumbnail, error) {
			return service.SetLayerMask(ctx, who, id, rev, args.Index, args.Mask, args.MaskAssetID)
		})
	}
}

func captureLibraryMask(service *thumbs.Service) func(context.Context, *mcpsdk.CallToolRequest, *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryLayerArgs) (*mcpsdk.CallToolResult, any, error) {
		return mutateLibraryLayer(ctx, service, args, func(who thumbs.Actor, id pgtype.UUID, rev *int) (thumbs.Thumbnail, error) {
			return service.CaptureSubjectMask(ctx, who, id, rev, args.Index)
		})
	}
}

func mutateLibraryLayer(ctx context.Context, service *thumbs.Service, args *libraryLayerArgs, fn func(thumbs.Actor, pgtype.UUID, *int) (thumbs.Thumbnail, error)) (*mcpsdk.CallToolResult, any, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, nil, err
	}
	if service == nil {
		return nil, nil, errors.New("thumbnail service is unavailable")
	}
	if args == nil {
		return nil, nil, errors.New("rev is required")
	}
	rev, err := requiredRev(args.Rev)
	if err != nil {
		return nil, nil, err
	}
	who, err := actor(ctx)
	if err != nil {
		return nil, nil, err
	}
	id, err := thumbID(&thumbnailToolArgs{ThumbnailID: args.ThumbnailID, ID: args.ID})
	if err != nil {
		return nil, nil, err
	}
	thumb, err := fn(who, id, rev)
	if err != nil {
		return libraryToolError(err)
	}
	return jsonResult(map[string]any{"thumbnail_id": thumb.ID.String(), "rev": thumb.Rev, "index": args.Index})
}

func archiveLibrary(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		who, err := actor(ctx)
		if err != nil {
			return nil, nil, err
		}
		var id pgtype.UUID
		if args == nil || id.Scan(args.AssetID) != nil {
			return nil, nil, errors.New("invalid asset_id")
		}
		if _, err = store.Visible(ctx, id, who.UserID); err != nil {
			return nil, nil, err
		}
		if err = store.Archive(ctx, id); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"asset_id": id.String(), "archived": true})
	}
}

func deleteLibraryVersion(store *library.Store) func(context.Context, *mcpsdk.CallToolRequest, *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *libraryAssetArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if store == nil || store.DB == nil {
			return nil, nil, errors.New("library is unavailable")
		}
		var id pgtype.UUID
		if args == nil || id.Scan(args.VersionID) != nil {
			return nil, nil, errors.New("invalid library_version_id")
		}
		if err := store.DeleteVersion(ctx, id); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"library_version_id": id.String(), "deleted": true})
	}
}

func requiredRev(rev *int) (*int, error) {
	if rev == nil || *rev <= 0 {
		return nil, errors.New("rev is required")
	}
	return rev, nil
}

func libraryToolError(err error) (*mcpsdk.CallToolResult, any, error) {
	if err == nil {
		return nil, nil, nil
	}
	var conflict *thumbs.ConflictError
	if errors.As(err, &conflict) {
		return &mcpsdk.CallToolResult{IsError: true}, map[string]any{
			"error": "revision_conflict", "code": "revision_conflict",
			"current_rev": conflict.CurrentRev,
			"last_editor": map[string]any{"kind": conflict.LastEditor.Kind, "name": conflict.LastEditor.Name},
		}, nil
	}
	return nil, nil, err
}
