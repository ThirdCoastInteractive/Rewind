package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestThumbnailLookToolSchemas(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerThumbnailLookTools(srv, nil)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			ctx = withToken(ctx, &db.APIToken{Scopes: []string{"mcp:read", "mcp:write"}})
			return next(ctx, method, req)
		}
	})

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
	for _, name := range []string{
		"set_thumbnail_grade",
		"set_thumbnail_border",
		"set_thumbnail_vignette",
		"set_thumbnail_shadow",
		"set_thumbnail_tilt",
	} {
		if _, ok := tools[name]; !ok {
			t.Errorf("tool %q not registered", name)
		}
	}

	for _, check := range []struct {
		name  string
		parts []string
	}{
		{"set_thumbnail_grade", []string{"0.25", "1.8"}},
		{"set_thumbnail_border", []string{"accent", "40"}},
		{"set_thumbnail_vignette", []string{"corners"}},
		{"set_thumbnail_shadow", []string{"card shadow"}},
		{"set_thumbnail_tilt", []string{"-6", "8"}},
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
		{"set_thumbnail_grade", []string{"sat", "contrast"}, []string{"author_bot"}},
		{"set_thumbnail_border", []string{"color"}, []string{"author_bot"}},
		{"set_thumbnail_tilt", []string{"degrees"}, nil},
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

	called, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "set_thumbnail_grade",
		Arguments: map[string]any{"sat": 1},
	})
	if err != nil {
		if !strings.Contains(err.Error(), "thumbnail service is unavailable") {
			t.Fatal(err)
		}
		return
	}
	if called == nil || !called.IsError {
		t.Fatal("nil service was accepted")
	}
	text := ""
	if len(called.Content) > 0 {
		if content, ok := called.Content[0].(*mcpsdk.TextContent); ok {
			text = content.Text
		}
	}
	if !strings.Contains(text, "thumbnail service is unavailable") {
		t.Fatalf("nil service error = %#v", called)
	}
}
