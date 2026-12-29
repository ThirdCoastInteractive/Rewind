package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/poster"
)

func TestThumbnailToolSchemasFocused(t *testing.T) {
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

	tools := map[string]*mcpsdk.Tool{}
	for _, tool := range listed.Tools {
		tools[tool.Name] = tool
	}
	required := []string{
		"describe_thumbnail_editor",
		"list_thumb_styles",
		"create_thumbnail",
		"set_thumbnail_layout",
		"set_thumbnail_style",
		"set_thumbnail_pop",
		"set_thumbnail_bobblehead",
		"cut_thumbnail_background",
		"add_thumbnail_layer",
		"make_thumbnail",
		"search_clipart",
		"add_thumbnail_sticker",
		"save_thumbnail_template",
		"get_thumbnail_template",
		"list_thumbnail_templates",
		"update_thumbnail_template",
		"delete_thumbnail_template",
		"template_from_thumbnail",
		"save_show_theme",
		"list_show_themes",
		"get_show_theme",
		"delete_show_theme",
		"describe_thumbnail_templates",
		"make_thumbnail_variants",
		"delete_thumbnail",
		"delete_thumb_style",
	}
	for _, name := range required {
		if _, ok := tools[name]; !ok {
			t.Errorf("tool %q not registered", name)
		}
	}

	for _, check := range []struct {
		name  string
		parts []string
	}{
		{"describe_thumbnail_editor", []string{"subject_big", "stack916", "list_thumb_styles"}},
		{"list_thumb_styles", []string{"kino", "lemonparty", "inherits"}},
		{"set_thumbnail_layout", []string{"subject_big", "stack916"}},
		{"set_thumbnail_pop", []string{"sticker", "shout", "float", "pile"}},
		{"set_thumbnail_bobblehead", []string{"head_scale", "1.15", "2.4", "1.85"}},
		{"cut_thumbnail_background", []string{"face", "subject"}},
		{"create_thumbnail", []string{"subject_big", "list_thumb_styles"}},
		{"make_thumbnail", []string{"dry_run", "shared server-side JPEG", "subject_big", "list_thumb_styles"}},
		{"search_clipart", []string{"FreeSVG", "download URL"}},
		{"add_thumbnail_sticker", []string{"svg_id", "upright", "JPEG"}},
	} {
		tool := tools[check.name]
		if tool == nil {
			continue
		}
		for _, part := range check.parts {
			if !strings.Contains(tool.Description, part) {
				t.Errorf("%s description %q missing %q", check.name, tool.Description, part)
			}
		}
	}

	for _, check := range []struct {
		name   string
		has    []string
		absent []string
	}{
		{"set_thumbnail_layout", []string{"layout", "subject_big"}, []string{"author_bot"}},
		{"set_thumbnail_pop", []string{"pop", "sticker"}, []string{"author_bot"}},
		{"set_thumbnail_bobblehead", []string{"head_scale"}, []string{"author_bot"}},
		{"cut_thumbnail_background", []string{"mask"}, []string{"author_bot"}},
		{"make_thumbnail", []string{"layout", "style_key", "frames", "template", "hook", "aspect"}, nil},
		{"list_thumb_styles", []string{"project_id"}, nil},
		{"search_clipart", []string{"query", "page"}, []string{"password", "token"}},
		{"add_thumbnail_sticker", []string{"svg_id", "box", "rotate"}, []string{"password", "png"}},
	} {
		tool := tools[check.name]
		if tool == nil {
			continue
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s schema: %v", check.name, err)
		}
		body := string(raw)
		for _, part := range check.has {
			if !strings.Contains(body, part) {
				t.Errorf("%s schema missing %q: %s", check.name, part, body)
			}
		}
		for _, part := range check.absent {
			if strings.Contains(body, part) {
				t.Errorf("%s schema contains %q: %s", check.name, part, body)
			}
		}
	}
}

func TestLegacyAliasSpecPlacesSubjectBigHostBox(t *testing.T) {
	frames := []thumbFrame{
		{VideoID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", T: 1},
		{VideoID: "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", T: 2},
	}
	spec, err := legacyAliasSpec(frames, nil, poster.Style{}, "subject_big", "kino")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Layout != "subject_big" || spec.Style != "kino" || len(spec.Layers) != 2 {
		t.Fatalf("spec layout=%s style=%s layers=%d", spec.Layout, spec.Style, len(spec.Layers))
	}
	g := poster.GeometryForLayout("subject_big", 1280, 720)
	if spec.Layers[0].Role != "subject" || spec.Layers[1].Role != "host" {
		t.Fatalf("roles %q %q", spec.Layers[0].Role, spec.Layers[1].Role)
	}
	wantHost := []float64{g.HostBox.X, g.HostBox.Y, g.HostBox.W, g.HostBox.H}
	if !reflect.DeepEqual(spec.Layers[1].Box, wantHost) {
		t.Fatalf("host box %v want %v", spec.Layers[1].Box, wantHost)
	}
	if _, err := legacyAliasSpec(frames[:1], nil, poster.Style{}, "stack916", ""); err == nil {
		t.Fatal("stack916 on the landscape alias must return an error")
	}
}
