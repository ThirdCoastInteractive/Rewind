package templates

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestModelWorkspaceSettingsBoundary(t *testing.T) {
	for _, live := range []bool{true, false} {
		ctx := context.WithValue(t.Context(), ctxkeys.LiveProduct, live)
		var b strings.Builder
		if err := LiveSettings(runtimecfg.Defaults(), nil, "").Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		markup := b.String()
		if strings.Contains(markup, "/api/models/action") != live || strings.Contains(markup, "href=\"/models?view=installed\"") == live {
			t.Errorf("unexpected model settings links in live=%v", live)
		}
		if !live {
			for _, key := range modelruntime.RoleSettings {
				if !modelruntime.WorkspaceSetting(key) || strings.Contains(markup, "/api/settings/live/"+key+"?") {
					t.Errorf("direct assignment for %s bypasses model tests", key)
				}
			}
		}
	}
}

func TestModelWorkspace(t *testing.T) {
	for _, tc := range []struct {
		role       string
		live, want bool
	}{
		{"admin", false, true}, {"user", false, true}, {"admin", true, false}, {"unauthenticated", false, false},
	} {
		ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, tc.role)
		ctx = context.WithValue(ctx, ctxkeys.CurrentPath, "/models")
		ctx = context.WithValue(ctx, ctxkeys.LiveProduct, tc.live)
		var b strings.Builder
		if err := ModelWorkspace("Example").Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		for _, needle := range []string{"model-workspace", "data-mw-page", "data-mw-message", "data-mw-count", "data-view=\"advanced\"", "data-view=\"performance\""} {
			if strings.Contains(b.String(), needle) != tc.want {
				t.Errorf("role %s live %v, expected %s visible %v", tc.role, tc.live, needle, tc.want)
			}
		}
		b.Reset()
		if err := Navbar("Example").Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		if currentPageLink(b.String(), "/models") != tc.want {
			t.Errorf("role %s live %v, navigation boundary failed", tc.role, tc.live)
		}
	}
}

// The browser only receives a rendered shell and local fixtures. No model or
// processing server is required and no requests can reach a live installation.
func TestModelWorkspaceBrowser(t *testing.T) {
	if os.Getenv("REWIND_MODEL_BROWSER") != "1" {
		t.Skip("set REWIND_MODEL_BROWSER=1 to run Chromium after the frontend build")
	}
	ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, "admin")
	var b strings.Builder
	if err := ModelWorkspace("Example").Render(ctx, &b); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	start := strings.Index(s, "<section id=\"model-workspace\"")
	if start < 0 {
		t.Fatal("workspace missing")
	}
	section, _, ok := strings.Cut(s[start:], "</section>")
	if !ok {
		t.Fatal("invalid workspace")
	}
	cmd := exec.Command("node", "tests/e2e/models-browser.mjs")
	cmd.Dir = "../../.."
	cmd.Stdin = strings.NewReader(section + "</section>")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("models browser failed: %v\n%s", err, out)
	}
}
