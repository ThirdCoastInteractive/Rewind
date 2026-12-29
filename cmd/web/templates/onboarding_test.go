package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
)

func renderOnboarding(t *testing.T, page templ.Component, access string, live bool) string {
	t.Helper()
	ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, access)
	ctx = context.WithValue(ctx, ctxkeys.LiveProduct, live)
	var buf bytes.Buffer
	if err := page.Render(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestOnboardingHome(t *testing.T) {
	admin := renderOnboarding(t, IndexContent(), "admin", false)
	for _, path := range []string{"/upload", "/settings?section=connections#connect-agent", "/models"} {
		if !strings.Contains(admin, path) {
			t.Errorf("missing home link %s", path)
		}
	}
	if strings.Contains(renderOnboarding(t, IndexContent(), "user", false), "/models") {
		t.Error("non-admin offered model installation")
	}
	if strings.Contains(renderOnboarding(t, IndexContent(), "unauthenticated", false), "#connect-agent") {
		t.Error("signed-out visitor offered agent setup")
	}
	for _, live := range []bool{true, false} {
		grid := renderOnboarding(t, RecentVideosGrid(nil), "admin", live)
		if strings.Contains(grid, "Make your first clip") == live {
			t.Errorf("unexpected empty archive guide for live=%v", live)
		}
	}
}

func TestOnboardingAgentConnection(t *testing.T) {
	for _, secret := range []string{"", "rw_fixture"} {
		page := renderOnboarding(t, SettingsContent("", "", secret, nil, "clipper", nil, ""), "admin", false)
		for _, part := range []string{`id="connect-agent"`, "data-mcp-address", `data-mcp-copy="address"`} {
			if !strings.Contains(page, part) {
				t.Errorf("missing %s", part)
			}
		}
		for _, part := range []string{"data-mcp-token", `data-mcp-copy="config"`, `data-mcp-copy="token"`} {
			if strings.Contains(page, part) != (secret != "") {
				t.Errorf("unexpected token controls %s", part)
			}
		}
		if secret != "" && strings.Count(page, secret) != 1 {
			t.Error("expected only the one-time field to contain the secret")
		}
	}
}
