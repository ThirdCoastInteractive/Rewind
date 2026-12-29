package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestSettingsBooleanAttributes(t *testing.T) {
	var html bytes.Buffer
	if err := LiveSettings(runtimecfg.Defaults(), nil, "").Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	for _, invalid := range []string{`checked="false"`, `selected="false"`, `readonly="false"`} {
		if strings.Contains(text, invalid) {
			t.Fatalf("HTML boolean attribute incorrectly emitted: %s", invalid)
		}
	}
	if strings.Contains(text, `<details`) {
		t.Fatal("operational settings hidden in disclosures")
	}
	for _, group := range runtimecfg.Catalog {
		if !strings.Contains(text, `id="settings-`+group.ID+`"`) {
			t.Fatalf("missing navigation target %s", group.ID)
		}
	}
	for _, key := range []string{
		"storage.downloads_min_free_bytes", "storage.downloads_min_free_percent",
		"storage.spool_min_free_bytes", "storage.spool_min_free_percent",
		"storage.exports_min_free_bytes", "storage.exports_min_free_percent",
	} {
		if !strings.Contains(text, `id="setting-`+key+`"`) {
			t.Fatalf("admin settings missing disk threshold %s", key)
		}
	}
}

// Every editable definition must be reachable on the real instance page,
// including options in a newly added section. Only the lexicon has a custom editor.
func TestInstanceSettingsRenderWholeCatalog(t *testing.T) {
	values := runtimecfg.Defaults()
	values[runtimecfg.LibraryMaxBytes] = int64(123456789)
	ctx := context.WithValue(context.Background(), ctxkeys.UISection, "library")
	var shell, fields bytes.Buffer
	if err := AdminSettings("admin", false, nil, "", "", ClipartAccountView{}).Render(ctx, &shell); err != nil {
		t.Fatal(err)
	}
	if err := LiveSettings(values, nil, "").Render(ctx, &fields); err != nil {
		t.Fatal(err)
	}
	for _, section := range runtimecfg.Catalog {
		if !strings.Contains(shell.String(), `id="instance-tab-`+section.ID+`"`) {
			t.Errorf("missing tab for %s", section.ID)
		}
	}
	for _, option := range runtimecfg.Registry {
		if option.Key == "censor.allow" || option.Key == "censor.extra" {
			continue // exercised by TestCurseWordListShowsBuiltins
		}
		if n := strings.Count(fields.String(), `id="setting-`+option.Key+`"`); n != 1 {
			t.Errorf("%s rendered %d controls, want one", option.Key, n)
		}
	}
	_, capTag, _ := strings.Cut(fields.String(), `id="setting-library.max_bytes"`)
	capTag, _, _ = strings.Cut(capTag, ">")
	if !strings.Contains(shell.String(), `data-section-selected="library"`) ||
		!strings.Contains(capTag, `value="123456789"`) ||
		!strings.Contains(fields.String(), "/api/settings/live/library.max_bytes") {
		t.Fatal("library settings deep link, saved cap or write endpoint missing")
	}
}

func TestCurseWordListShowsBuiltins(t *testing.T) {
	values := runtimecfg.Defaults()
	values["censor.allow"] = "shit"
	values["censor.extra"] = "yeet"
	var html bytes.Buffer
	ctx := context.WithValue(context.Background(), ctxkeys.UISection, "processing")
	if err := LiveSettings(values, nil, "").Render(ctx, &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	for _, need := range []string{
		"The filter matches these words and common variants",
		"Include moderate words and abbreviations",
		"action=add&amp;word=bitch",
		"Add bitch to the filter",
		"action=restore&amp;word=shit",
		"Put shit back on the filter",
		"action=remove&amp;word=fuck",
		"Remove fuck from the filter",
		">yeet<",
		"Added",
	} {
		if !strings.Contains(text, need) {
			t.Fatalf("missing %s", need)
		}
	}
	if strings.Contains(text, `id="setting-censor.extra"`) || strings.Contains(text, `id="setting-censor.allow"`) {
		t.Fatal("raw extra/allow fields still replace the word list")
	}
}

func TestUserSettingsOmitInstanceConfig(t *testing.T) {
	var html bytes.Buffer
	if err := Settings("", "", true, "henry", "", nil, nil, "").Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	for _, forbidden := range []string{`id="live-settings"`, `settings-agent`, `ADMIN SETTINGS`, `registration_enabled`} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("user settings still includes instance config: %s", forbidden)
		}
	}
}

func TestInstanceSettingsIncludeLiveConfig(t *testing.T) {
	var html bytes.Buffer
	if err := AdminSettings("henry", true, nil, "", "", ClipartAccountView{}).Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	for _, need := range []string{`id="live-settings"`, `settings-access`, `registration_enabled`, `/api/settings/live`, `action="/admin/settings/clipart"`} {
		if !strings.Contains(text, need) {
			t.Fatalf("instance page missing %s", need)
		}
	}
}

func TestClipartSettingsOmitTokenAndPassword(t *testing.T) {
	const sentinel = "freesvg-token-sentinel"
	var html bytes.Buffer
	connected := ClipartAccountView{Connected: true, Email: "ada@example.com", ExpiresLabel: "Expiry was not in the token."}
	if err := AdminSettings("henry", false, nil, "", "", connected).Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text := html.String()
	if strings.Contains(text, sentinel) || strings.Contains(text, `name="token"`) || strings.Contains(text, `type="password"`) {
		t.Fatal("connected clipart view exposed a secret field")
	}
	if !strings.Contains(text, "ada@example.com") || !strings.Contains(text, "Expiry was not in the token.") || !strings.Contains(text, `action="/admin/settings/clipart"`) {
		t.Fatal("connected clipart status missing")
	}
	html.Reset()
	if err := AdminSettings("henry", false, nil, "", "", ClipartAccountView{}).Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	text = html.String()
	if strings.Contains(text, sentinel) || strings.Contains(text, `name="token"`) {
		t.Fatal("token field rendered")
	}
	idx := strings.Index(text, `id="clipart-password"`)
	if idx < 0 {
		t.Fatal("password field missing")
	}
	end := strings.Index(text[idx:], ">")
	if end < 0 {
		t.Fatal("password tag unclosed")
	}
	tag := text[idx : idx+end]
	if !strings.Contains(tag, `type="password"`) || strings.Contains(tag, sentinel) {
		t.Fatalf("password tag %s", tag)
	}
	if strings.Contains(tag, `value="`) && !strings.Contains(tag, `value=""`) {
		t.Fatalf("password value filled: %s", tag)
	}
}

func TestAppearanceUsesStoredPreferences(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkeys.InterfacePreferences, map[string]any{"theme": "federal", "color_mode": "light", "sounds_enabled": false})
	if appearancePreference(ctx, "theme") != "federal" || appearancePreference(ctx, "color_mode") != "light" || interfacePreference(ctx, "sounds_enabled") {
		t.Fatal("stored preferences lost")
	}
	if appearancePreference(context.Background(), "theme") != "mono" || appearancePreference(context.Background(), "color_mode") != "system" {
		t.Fatal("incorrect appearance defaults")
	}
	var html bytes.Buffer
	if err := AppearanceSettings().Render(ctx, &html); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html.String(), `checked="false"`) {
		t.Fatal("invalid radio boolean attribute")
	}
}
