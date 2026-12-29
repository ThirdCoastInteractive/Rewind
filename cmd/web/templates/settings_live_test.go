package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
)

func TestLiveSettingsKeepsAssistantKey(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkeys.LiveProduct, true)
	var html bytes.Buffer
	if err := SettingsContent("", "", "rw_once", nil, "clipper", nil, "").Render(ctx, &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	for _, need := range []string{`action="/settings/username?section=account"`, `value="clipper"`, `action="/settings/tokens?section=connections"`, "rw_once", "assistant to this workspace", `href="/extension/rewind-chrome.zip"`, `href="/extension/rewind-firefox.xpi"`} {
		if !strings.Contains(text, need) {
			t.Fatalf("live settings missing %q", need)
		}
	}
	for _, hidden := range []string{"cookies.txt", "BOOKMARKLET", "follow, and download", "Archive Video"} {
		if strings.Contains(text, hidden) {
			t.Fatalf("live settings showed downloader UI %q", hidden)
		}
	}
}

func TestClearCookiesUsesItsOwnPost(t *testing.T) {
	var html bytes.Buffer
	if err := SettingsContent("stored", "", "", nil, "clipper", nil, "").Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	if !strings.Contains(text, `id="settings-cookies-save"`) || !strings.Contains(text, `action="/settings/cookies?section=connections"`) {
		t.Fatal("save form missing")
	}
	if !strings.Contains(text, `action="/settings/cookies/delete?section=connections"`) {
		t.Fatal("clear must post to the delete endpoint")
	}
	if strings.Contains(text, "formaction=") {
		t.Fatal("clear must be its own form")
	}
	save := text[strings.Index(text, `id="settings-cookies-save"`):strings.Index(text, `action="/settings/cookies/delete?section=connections"`)]
	if strings.Contains(save, ">Clear<") {
		t.Fatal("clear button is still inside the save form")
	}
}

func TestOSSSettingsKeepsDownloaderAndToken(t *testing.T) {
	var html bytes.Buffer
	if err := SettingsContent("", "", "", nil, "clipper", nil, "").Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	for _, need := range []string{"cookies.txt", "BOOKMARKLET", `action="/settings/username?section=account"`, `value="clipper"`, `action="/settings/tokens?section=connections"`, "follow, and download", `href="/extension/rewind-chrome.zip"`, `href="/extension/rewind-firefox.xpi"`} {
		if !strings.Contains(text, need) {
			t.Fatalf("oss settings missing %q", need)
		}
	}
}

func TestSettingsShowsYouTubeAdminLinkOnlyToAdmins(t *testing.T) {
	adminCtx := context.WithValue(context.Background(), ctxkeys.AccessLevel, "admin")
	var adminHTML bytes.Buffer
	if err := SettingsContent("", "", "", nil, "admin", nil, "").Render(adminCtx, &adminHTML); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(adminHTML.String(), `href="/admin/youtube"`) || !strings.Contains(adminHTML.String(), "Manage YouTube connection") {
		t.Fatal("admin settings are missing the YouTube connection link")
	}

	var userHTML bytes.Buffer
	if err := SettingsContent("", "", "", nil, "user", nil, "").Render(context.Background(), &userHTML); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(userHTML.String(), `href="/admin/youtube"`) {
		t.Fatal("non-admin settings expose the admin-only YouTube page")
	}
}

func TestSettingsWebhooksCard(t *testing.T) {
	var html bytes.Buffer
	hooks := []SettingsWebhookRow{{
		ID:         "00ebee5e-e3aa-41ba-a765-f411d384de6d",
		URL:        "https://example.test/hook",
		Events:     "export.completed",
		EventTypes: []string{"export.completed"},
		Active:     true,
		Headers:    "Authorization: ••••",
		LastCode:   "401",
		LastWhen:   "2 hours ago",
	}}
	if err := SettingsContent("", "", "", nil, "clipper", hooks, "whsec_once").Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	for _, need := range []string{
		"WEBHOOKS",
		`action="/settings/webhooks?section=connections"`,
		`name="event_types"`,
		`name="header_name"`,
		`name="delivery"`,
		`name="grok_bot_key"`,
		"Grok Bot routine",
		`name="header_value"`,
		"CREATE WEBHOOK",
		"SAVE WEBHOOK",
		"form-checkbox",
		"EXPORT",
		`action="/settings/webhooks/00ebee5e-e3aa-41ba-a765-f411d384de6d?section=connections"`,
		`value="https://example.test/hook"`,
		"https://example.test/hook",
		"export.completed",
		`value="stitch.review_submitted"`,
		`value="stitch.review_sent_back"`,
		`value="stitch.review_approved"`,
		`value="stitch.review_dropped"`,
		`value="stitch.review_returned"`,
		`value="stitch.review_withdrawn"`,
		`value="stitch.review_reopened"`,
		`value="stitch.review_revised"`,
		`value="stitch.review_unlocked"`,
		"Leave the value blank to keep it",
		"Authorization: ••••",
		"HTTP 401",
		`action="/settings/webhooks/00ebee5e-e3aa-41ba-a765-f411d384de6d/test?section=connections"`,
		`action="/settings/webhooks/00ebee5e-e3aa-41ba-a765-f411d384de6d/pause?section=connections"`,
		`action="/settings/webhooks/00ebee5e-e3aa-41ba-a765-f411d384de6d/delete?section=connections"`,
		"whsec_once",
	} {
		if !strings.Contains(text, need) {
			t.Fatalf("settings webhooks card missing %q", need)
		}
	}
	if strings.Contains(text, "not-a-real-header-value") {
		t.Fatal("saved header value must stay masked")
	}
	if strings.Count(text, `type="password"`) < 2 || strings.Count(text, `autocomplete="new-password"`) < 2 {
		t.Fatal("header value must stay a password field and opt out of login autofill")
	}
	if !strings.Contains(text, "removeAttribute") || !strings.Contains(text, "readonly") {
		t.Fatal("header value must ignore saved logins until focused")
	}
}

func TestPersonalSettingsSearchAndWebhookState(t *testing.T) {
	for _, active := range []bool{false, true} {
		var html bytes.Buffer
		hooks := []SettingsWebhookRow{{ID: "hook", Active: active}}
		if err := SettingsContent("", "", "once", nil, "user", hooks, "").Render(context.Background(), &html); err != nil {
			t.Fatal(err)
		}
		text := html.String()
		for _, marker := range []string{`data-section-selected="connections"`, "data-settings-search", `data-settings-label="Keyboard shortcuts"`, `data-settings-label="Assistant tokens (MCP)"`, `data-settings-label="Sound effects"`, "data-webhook-key", "data-webhook-delivery"} {
			if !strings.Contains(text, marker) {
				t.Errorf("missing %s", marker)
			}
		}
		if strings.Contains(text, "/hook/pause?") != active || strings.Contains(text, "/hook/active?") == active || strings.Contains(text, `name="active" value="on"`) == active {
			t.Errorf("expected a single delivery action for active=%t", active)
		}
	}
}
