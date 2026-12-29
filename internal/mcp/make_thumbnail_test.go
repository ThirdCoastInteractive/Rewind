package mcp

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
)

func TestMakeThumbnailRegistered(t *testing.T) {
	if _, listed := liveMCPToolAllowlist()["make_thumbnail"]; !listed {
		t.Fatal("make_thumbnail compatibility alias is missing from the live allowlist")
	}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerThumbnailTools(srv, nil, "")
	ctx := context.Background()
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var tool *mcpsdk.Tool
	for _, item := range listed.Tools {
		if item.Name == "make_thumbnail" {
			tool = item
			break
		}
	}
	if tool == nil {
		t.Fatal("make_thumbnail was not listed")
	}
	if !strings.Contains(tool.Description, "dry_run") || !strings.Contains(tool.Description, "shared server-side JPEG") {
		t.Fatalf("description %q", tool.Description)
	}
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, part := range []string{"template", "hook", "aspect", "layout", "style_key", "frames"} {
		if !strings.Contains(body, part) {
			t.Errorf("schema missing %q: %s", part, body)
		}
	}
}

func TestMakeThumbnailRequiresWrite(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	args := &makeThumbnailArgs{ProjectID: id, DryRun: true}
	if _, _, err := makeThumbnail(nil)(context.Background(), nil, args); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("anon %v", err)
	}
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err := makeThumbnail(nil)(read, nil, args); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read %v", err)
	}
}

func TestMakeThumbnailNilDBNotFound(t *testing.T) {
	ctx := dryRunWriteCtx()
	id := "11111111-1111-1111-1111-111111111111"
	if _, _, err := makeThumbnail(nil)(ctx, nil, &makeThumbnailArgs{ProjectID: id, DryRun: true}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db dry_run %v", err)
	}
	if _, _, err := makeThumbnail(nil)(ctx, nil, &makeThumbnailArgs{ProjectID: id}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db %v", err)
	}
	if _, _, err := makeThumbnail(nil)(ctx, nil, &makeThumbnailArgs{ProjectID: "not-a-uuid", DryRun: true}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("bad id %v", err)
	}
}

func TestMakeThumbnailDryRunWritesNothing(t *testing.T) {
	ctx := dryRunWriteCtx()
	id := "11111111-1111-1111-1111-111111111111"
	writes := 0
	res, _, err := runMakeThumbnail(ctx, &makeThumbnailArgs{
		ProjectID: id,
		DryRun:    true,
		Words:     []string{"NO"},
		Frames:    []thumbFrame{{VideoID: "22222222-2222-2222-2222-222222222222", T: 1}},
	}, thumbnailDeps{
		load: func(context.Context, pgtype.UUID) (thumbLoaded, error) {
			return thumbLoaded{Project: poster.Style{Name: "Anton"}}, nil
		},
		render: func(context.Context, thumbLoaded, *makeThumbnailArgs) (image.Image, error) {
			writes++
			t.Fatal("dry_run rendered")
			return nil, nil
		},
		save: func(context.Context, pgtype.UUID, pgtype.UUID, image.Image) (string, error) {
			writes++
			t.Fatal("dry_run wrote")
			return "", nil
		},
	})
	if err != nil || writes != 0 {
		t.Fatalf("dry_run err=%v writes=%d", err, writes)
	}
	got := assertWould(t, res, "would_write")
	if floatArg(t, got, "width") != 1280 || floatArg(t, got, "height") != 720 || got["size"] != "1280x720" {
		t.Fatalf("%v", got)
	}
	path, _ := got["thumbnail_path"].(string)
	if path == "" || !strings.Contains(path, "thumbnail.png") {
		t.Fatalf("path %q", path)
	}
}

func TestMakeThumbnailUnknownProject(t *testing.T) {
	ctx := dryRunWriteCtx()
	writes := 0
	save := func(context.Context, pgtype.UUID, pgtype.UUID, image.Image) (string, error) {
		writes++
		return "", nil
	}
	if _, _, err := runMakeThumbnail(ctx, &makeThumbnailArgs{ProjectID: "11111111-1111-1111-1111-111111111111", DryRun: true}, thumbnailDeps{
		load: func(context.Context, pgtype.UUID) (thumbLoaded, error) {
			return thumbLoaded{}, errNotFound
		},
		save: save,
	}); err == nil || err.Error() != "not found" || writes != 0 {
		t.Fatalf("unknown dry_run err=%v writes=%d", err, writes)
	}
	if _, _, err := runMakeThumbnail(ctx, &makeThumbnailArgs{ProjectID: "11111111-1111-1111-1111-111111111111"}, thumbnailDeps{
		load: func(context.Context, pgtype.UUID) (thumbLoaded, error) {
			return thumbLoaded{}, poster.ErrNotFound
		},
		save: save,
	}); err == nil || !strings.Contains(err.Error(), "not found") || writes != 0 {
		t.Fatalf("unknown err=%v writes=%d", err, writes)
	}
}

func TestMakeThumbnailResultIncludesPath(t *testing.T) {
	ctx := dryRunWriteCtx()
	id := "11111111-1111-1111-1111-111111111111"
	writes := 0
	res, _, err := runMakeThumbnail(ctx, &makeThumbnailArgs{ProjectID: id, Words: []string{"HI"}}, thumbnailDeps{
		load: func(context.Context, pgtype.UUID) (thumbLoaded, error) {
			return thumbLoaded{}, nil
		},
		render: func(context.Context, thumbLoaded, *makeThumbnailArgs) (image.Image, error) {
			return image.NewRGBA(image.Rect(0, 0, poster.Width, poster.Height)), nil
		},
		save: func(_ context.Context, _, _ pgtype.UUID, img image.Image) (string, error) {
			writes++
			if img.Bounds().Dx() != 1280 || img.Bounds().Dy() != 720 {
				t.Fatalf("image %v", img.Bounds())
			}
			return `Y:\exports\stitch-assets\` + id + `\thumbnail.png`, nil
		},
	})
	if err != nil || writes != 1 {
		t.Fatalf("err=%v writes=%d", err, writes)
	}
	got := toolObject(t, res)
	if got["dry_run"] == true || got["thumbnail_path"] == "" || floatArg(t, got, "width") != 1280 {
		t.Fatalf("%v", got)
	}
}
