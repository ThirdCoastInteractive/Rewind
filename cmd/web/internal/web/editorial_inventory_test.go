package web

import (
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/agent_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/runtime_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/vision_api"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type editorialLiveBoundary struct{ plugin.Live }

func editorialRouteList(t *testing.T, live bool) []string {
	t.Helper()
	old := plugin.Current()
	defer func() { plugin.Reset(); plugin.Use(old) }()
	if live {
		plugin.Use(plugin.Set{Live: editorialLiveBoundary{}})
	}
	s := &Webserver{Echo: echo.New(), sessionManager: auth.NewSessionManager("route-test")}
	s.registerRoutes(http.NotFoundHandler())
	if !live {
		agent_api.Register(s.Echo, s.sessionManager, s.dbc)
		runtime_api.Register(s.Echo, s.sessionManager, s.dbc)
		vision_api.Register(s.Echo, s.sessionManager, s.dbc)
	}
	var paths []string
	for _, r := range s.Routes() {
		if r.Method == echo.RouteNotFound || r.Method == http.MethodOptions {
			continue
		}
		if live && (strings.HasPrefix(r.Path, "/api/v1/") || r.Path == "/clipping" || r.Path == "/models") {
			t.Errorf("self-hosted route %s exposed to Live", r.Path)
		}
		paths = append(paths, r.Method+" "+r.Path)
	}
	slices.Sort(paths)
	return paths
}
func TestEditorialLiveRouting(t *testing.T) {
	paths := editorialRouteList(t, true)
	for _, route := range []string{"GET /stitch/:id", "GET /review", "POST /mcp", "GET /stitch/review", "GET /stitch/review/approved", "GET /stitch/review/:id/preview"} {
		require.Contains(t, paths, route)
	}
}

func routeResponsibility(path string) string {
	p := strings.TrimPrefix(path, "/api")
	p = strings.TrimPrefix(p, "/")
	switch {
	case strings.HasPrefix(p, "v1/") || p == "clipping" || p == "models":
		return "Workflow 1.0 · shared editorial services and browser entry"
	case strings.HasPrefix(p, "review") || strings.Contains(p, "/review") || strings.HasSuffix(p, "/ready-for-upload"):
		return "Retained · human gallery decisions, marks and playback"
	case strings.Contains(p, "thumbnail") || strings.HasPrefix(p, "frames") || strings.HasPrefix(p, "fonts"):
		return "Retained · native artwork, layers, source frames and fonts"
	case strings.HasPrefix(p, "stitch") || strings.HasPrefix(p, "audio"):
		return "Retained · Stitch projects, timelines, assets, history and render inspection"
	case strings.HasPrefix(p, "clip") || strings.HasPrefix(p, "extension/marks") || strings.Contains(p, "/clip") || strings.Contains(p, "/cut"):
		return "Retained · source selections, browser marks and Cut editing"
	case strings.HasPrefix(p, "exports") || strings.HasPrefix(p, "youtube") || strings.HasPrefix(p, "calendar") || strings.HasPrefix(p, "admin/youtube"):
		return "Retained · export, publication and scheduling tools with independent protections"
	case strings.HasPrefix(p, "videos") || strings.HasPrefix(p, "visual") || strings.HasPrefix(p, "faces") || strings.HasPrefix(p, "flags") || strings.HasPrefix(p, "context") || strings.HasPrefix(p, "discard") || strings.HasPrefix(p, "timeline"):
		return "Retained · recording library, playback, analysis and source evidence"
	case strings.HasPrefix(p, "agents") || strings.HasPrefix(p, "agent") || strings.HasPrefix(p, "settings") || strings.HasPrefix(p, "admin/settings") || strings.HasPrefix(p, "admin/models") || strings.HasPrefix(p, "mcp"):
		return "Retained · agent sessions, connections, settings and model management"
	}
	return ""
}

// Set REWIND_UPDATE_TOOL_INDEX=1 to refresh alongside the MCP finder.
func TestEditorialMigrationInventory(t *testing.T) {
	routes := map[string][]string{}
	for _, route := range editorialRouteList(t, false) {
		require.NotContains(t, route, " /stitch/review")
		require.NotContains(t, route, "/ready-for-review")
		_, path, _ := strings.Cut(route, " ")
		if label := routeResponsibility(path); label != "" {
			routes[label] = append(routes[label], route)
		}
	}
	var b strings.Builder
	fmt.Fprintln(&b, "# Self-hosted editorial route inventory")
	fmt.Fprintln(&b, "\nGenerated from registered browser and HTTP routes. Parameter names use Echo notation. See the [migration map](editorial-migration.md) for retired interfaces and the [MCP finder](../.agents/skills/rewind-clip/references/mcp-tools.md) for registered tools, task groups and corresponding HTTP calls.")
	for _, label := range slices.Sorted(maps.Keys(routes)) {
		fmt.Fprintf(&b, "\n## %s\n\n", label)
		for _, route := range routes[label] {
			fmt.Fprintf(&b, "- `%s`\n", route)
		}
	}
	path := filepath.Join("..", "..", "..", "..", "docs", "editorial-routes.md")
	if os.Getenv("REWIND_UPDATE_TOOL_INDEX") == "1" {
		require.NoError(t, os.WriteFile(path, []byte(b.String()), 0644))
	}
	doc, err := os.ReadFile(path)
	require.NoError(t, err)
	if strings.ReplaceAll(string(doc), "\r\n", "\n") != b.String() {
		t.Fatal("Editorial routes changed. Regenerate with REWIND_UPDATE_TOOL_INDEX=1 and review the migration map.")
	}
}
