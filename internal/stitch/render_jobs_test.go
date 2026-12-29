package stitch

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestExportRequestHashIncludesCensorMatchingSettings(t *testing.T) {
	base := RenderOptions{Format: "mp4", Quality: "high", Scope: "all", Censor: &censor.Options{
		Enabled: true, Mode: "silence", PadMS: 50, Extra: "customword", Allow: "",
	}}
	h := renderRequestHash(7, "export", base)
	cases := []struct {
		name string
		edit func(*censor.Options)
	}{
		{"moderate", func(o *censor.Options) { o.Moderate = true }},
		{"word list", func(o *censor.Options) { o.Extra = "differentword" }},
		{"allow list", func(o *censor.Options) { o.Allow = "shit" }},
		{"pad", func(o *censor.Options) { o.PadMS = 75 }},
		{"mode", func(o *censor.Options) { o.Mode = "tone" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed := base
			opt := *base.Censor
			tc.edit(&opt)
			changed.Censor = &opt
			if got := renderRequestHash(7, "export", changed); got == h {
				t.Fatalf("changed censor %s reused request hash %s", tc.name, got)
			}
		})
	}
	if got := renderRequestHash(7, "export", base); got != h {
		t.Fatalf("same settings changed hash: %s != %s", got, h)
	}
}

func TestRenderOptionsForRetryReusesFrozenDefaultsAndRejectsExplicitChanges(t *testing.T) {
	storedCensor := &censor.Options{Enabled: true, Mode: "silence", PadMS: 0}
	stored := RenderOptions{Format: "webm", Quality: "max", CaptionMode: "srt", Scope: "all", WordHighlightSet: true, Censor: storedCensor}
	request := RenderOptions{}
	retry := renderOptionsForRetry(request, stored)
	if retry.Format != stored.Format || retry.Quality != stored.Quality || retry.CaptionMode != stored.CaptionMode || retry.Censor != stored.Censor || !retry.WordHighlightSet {
		t.Fatalf("omitted retry options were not resolved from immutable job: %+v", retry)
	}
	if renderRequestHash(8, "export", retry) != renderRequestHash(8, "export", stored) {
		t.Fatal("lost-response retry changed the original request hash")
	}
	changed := renderOptionsForRetry(RenderOptions{CaptionMode: "burn"}, stored)
	if renderRequestHash(8, "export", changed) == renderRequestHash(8, "export", stored) {
		t.Fatal("explicitly changed caption mode reused the original request hash")
	}
}

func TestCensorOverridesUseSavedDefaultsAndFrozenRetryValues(t *testing.T) {
	zero := float64(0)
	off := false
	patch := &CensorOverrides{Enabled: &off, PadMS: &zero}
	saved := &censor.Options{Enabled: true, Mode: "tone", Mask: "bleep", Extra: "saved-term", Allow: "saved-allow", PadMS: 80, ToneHz: 1400, Clip: "saved-clip"}
	resolved := patch.Apply(saved)
	if resolved.Enabled || resolved.PadMS != 0 || resolved.Mode != "tone" || resolved.Mask != "bleep" || resolved.Extra != "saved-term" || resolved.Allow != "saved-allow" || resolved.ToneHz != 1400 || resolved.Clip != "saved-clip" {
		t.Fatalf("partial override did not preserve saved values and explicit off/zero: %+v", resolved)
	}
	stored := RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "burn", Scope: "all", Censor: saved}
	request := RenderOptions{CensorPatch: patch}
	retry := renderOptionsForRetry(request, stored)
	if retry.Censor == nil || retry.Censor.Enabled || retry.Censor.PadMS != 0 || retry.Censor.Mode != "tone" || retry.Censor.ToneHz != 1400 || retry.CensorPatch != nil {
		t.Fatalf("partial retry was not resolved against frozen job values: %+v", retry)
	}
	if got, want := renderRequestHash(4, "export", retry), renderRequestHash(4, "export", RenderOptions{Format: stored.Format, Quality: stored.Quality, CaptionMode: stored.CaptionMode, Scope: stored.Scope, Censor: resolved}); got != want {
		t.Fatalf("retry hash changed after runtime defaults could change: got %s want %s", got, want)
	}
}

func TestResolveRenderOptionsUsesProjectValuesBeforeStableDefaults(t *testing.T) {
	project := Document{Settings: Settings{Format: "webm", Quality: "max", CaptionMode: "vtt"}}
	resolved := ResolveRenderOptions(RenderOptions{}, project)
	if resolved.Format != "webm" || resolved.Quality != "max" || resolved.CaptionMode != "vtt" || resolved.Scope != "all" {
		t.Fatalf("project render defaults = %+v", resolved)
	}
	resolved = ResolveRenderOptions(RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "range"}, project)
	if resolved.Format != "mp4" || resolved.Quality != "high" || resolved.CaptionMode != "none" || resolved.Scope != "range" {
		t.Fatalf("explicit render settings were overwritten: %+v", resolved)
	}
}

func TestSetRenderSettingsPreservesOtherSettingsForIdempotentRetry(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 640, Height: 360,
		Segments: []Segment{{ID: "title", Type: "title", DurationUS: 1_000_000, Text: "test"}},
		Settings: Settings{Format: "mp4", Quality: "high", CaptionMode: "none", AudioGain: -3, Background: "#000000"}}
	selected := Settings{Format: "webm", Quality: "max", CaptionMode: "burn"}
	next, _, err := Apply(d, []Operation{{Type: "set_render_settings", Settings: &selected}})
	if err != nil {
		t.Fatal(err)
	}
	if next.Settings.Format != "webm" || next.Settings.Quality != "max" || next.Settings.CaptionMode != "burn" || next.Settings.AudioGain != -3 || next.Settings.Background != "#000000" {
		t.Fatalf("render settings update replaced unrelated settings: %+v", next.Settings)
	}
	// The idempotency payload is only the selected render fields, independent
	// of the current project settings read during a retry.
	retry := Settings{Format: "webm", Quality: "max", CaptionMode: "burn"}
	firstHash, _, _ := hashRequest([]Operation{{Type: "set_render_settings", Settings: &selected}})
	retryHash, _, _ := hashRequest([]Operation{{Type: "set_render_settings", Settings: &retry}})
	if firstHash != retryHash {
		t.Fatal("stable render settings produced a different retry hash")
	}
}

func TestRenderSidecarURLsOnlyExposeReadyRequestedFormat(t *testing.T) {
	id := pgtype.UUID{Bytes: uuid.MustParse("11111111-1111-1111-1111-111111111111"), Valid: true}
	urls := renderSidecarURLs(id, "ready", "srt")
	if urls["srt"] != "/api/stitch/11111111-1111-1111-1111-111111111111/captions?format=srt" {
		t.Fatalf("urls=%v", urls)
	}
	if renderSidecarURLs(id, "processing", "srt") != nil || renderSidecarURLs(id, "ready", "none") != nil {
		t.Fatal("sidecars exposed before ready or for unsupported mode")
	}
}

func TestPreviewQualityIsAnExportPreset(t *testing.T) {
	doc := Document{Version: CurrentVersion, Title: "preview", FPS: 24, Width: 1920, Height: 1080,
		Segments: []Segment{{ID: "title", Type: "title", StartUS: 0, DurationUS: 5_000_000, Text: "Preview"}}}
	options := RenderOptions{Format: "mp4", Quality: "preview", CaptionMode: "none", Scope: "all"}
	if err := validateRenderOptions(options, doc); err != nil {
		t.Fatalf("preview export rejected: %v", err)
	}
	selected := Settings{Format: "mp4", Quality: "preview", CaptionMode: "none"}
	next, _, err := Apply(doc, []Operation{{Type: "set_render_settings", Settings: &selected}})
	if err != nil {
		t.Fatal(err)
	}
	if next.Settings.Quality != "preview" {
		t.Fatalf("project quality = %s", next.Settings.Quality)
	}
	if err := validateRenderOptions(RenderOptions{Format: "mp4", Quality: "draft", CaptionMode: "none", Scope: "all"}, doc); err == nil {
		t.Fatal("unknown quality was accepted")
	}
}

func TestProxyRenderOptionsAreAcceptedForFrameSnapshot(t *testing.T) {
	doc := Document{Version: CurrentVersion, Title: "proxy", FPS: 24, Width: 640, Height: 360,
		Segments: []Segment{{ID: "title", Type: "title", StartUS: 0, DurationUS: 5_000_000, Text: "Proxy"}}}
	options := ProxyRenderOptions(1_250_000, "", false, nil)
	if err := validateRenderOptionsForKind(options, doc, ""); err != nil {
		t.Fatalf("proxy snapshot options rejected: %+v: %v", options, err)
	}
	if options.Quality != "high" || options.Scope != "all" || options.FrameTimeUS != 1_250_000 || options.CaptionMode != "burn" {
		t.Fatalf("unexpected proxy snapshot options: %+v", options)
	}
}

func TestProjectSaveAndExportShareOutputChoices(t *testing.T) {
	d := baseDoc()
	for _, f := range ExportFormats {
		for _, q := range ExportQualities {
			for _, c := range CaptionModes {
				settings := Settings{Format: f.Value, Quality: q.Value, CaptionMode: c.Value}
				saved, _, err := Apply(d, []Operation{{Type: "set_settings", Settings: &settings}})
				if err != nil {
					t.Fatal(settings, err)
				}
				if err := validateRenderOptions(ResolveRenderOptions(RenderOptions{}, saved), saved); err != nil {
					t.Fatal(settings, err)
				}
			}
		}
	}
	for _, bad := range []Settings{{Format: "png"}, {Quality: "ultra"}, {CaptionMode: "unknown"}} {
		if _, _, err := Apply(d, []Operation{{Type: "set_settings", Settings: &bad}}); err == nil {
			t.Errorf("saved invalid settings %+v", bad)
		}
	}
	if _, _, err := Apply(d, []Operation{{Type: "set_settings", Settings: &Settings{}}}); err != nil {
		t.Fatalf("inherited settings: %v", err)
	}
	d.Settings.Quality = "legacy"
	changed := d.Settings
	changed.AudioGain = 0.5
	saved, _, err := Apply(d, []Operation{{Type: "set_settings", Settings: &changed}})
	if err != nil || saved.Settings.AudioGain != changed.AudioGain || saved.Settings.Quality != d.Settings.Quality {
		t.Fatalf("editing gain on a legacy project: %v", err)
	}
	if err := validateRenderOptions(ResolveRenderOptions(RenderOptions{}, saved), saved); err == nil {
		t.Fatal("queued a render using the legacy quality")
	}
	changed.Quality = "another-unsupported-quality"
	if _, _, err := Apply(saved, []Operation{{Type: "set_settings", Settings: &changed}}); err == nil {
		t.Fatal("replaced a legacy quality with an unsupported choice")
	}
}
