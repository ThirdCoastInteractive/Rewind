package stitch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestRenderOptionsOmitEmptyCensor(t *testing.T) {
	raw, err := json.Marshal(RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "censor") {
		t.Fatalf("disabled render stored a censor field: %s", raw)
	}
}

func TestValidateRenderOptionsRejectsBadCensor(t *testing.T) {
	bad := censor.Options{Enabled: true, Mode: "nope", Mask: "asterisks"}
	bad.Normalize()
	err := validateRenderOptions(RenderOptions{
		Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all", Censor: &bad,
	}, Document{})
	if err == nil {
		t.Fatal("expected invalid censor mode")
	}
	off := censor.Options{Enabled: false}
	if err := validateRenderOptions(RenderOptions{
		Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all", Censor: &off,
	}, Document{}); err != nil {
		t.Fatal(err)
	}
}

func TestUnsupportedProjectCropAndLookAreRejected(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings Settings
	}{
		{name: "crop", settings: Settings{Crop: json.RawMessage(`{"x":0.1}`)}},
		{name: "look", settings: Settings{Look: json.RawMessage(`{"name":"warm"}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRenderOptions(RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"}, Document{Settings: tc.settings})
			if err == nil || !strings.Contains(err.Error(), tc.name+" settings") {
				t.Fatalf("expected visible unsupported-setting error, got %v", err)
			}
			doc := Document{Version: CurrentVersion, FPS: 30, Width: 640, Height: 360, Segments: []Segment{{ID: "title", Type: "title", DurationUS: 1, Text: "test"}}}
			if _, _, err := Apply(doc, []Operation{{Type: "set_settings", Settings: &tc.settings}}); err == nil || !strings.Contains(err.Error(), tc.name+" settings") {
				t.Fatalf("settings save did not reject unsupported value: %v", err)
			}
		})
	}
}

func TestResolveCensorNilStaysNilExplicitToneUnchanged(t *testing.T) {
	defaults := runtimecfg.Defaults()
	defaults["censor.enabled"] = true
	defaults["censor.mode"] = "tone"
	ctx := runtimecfg.WithSnapshot(context.Background(), defaults)

	out, err := resolveCensor(ctx, RenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Censor != nil {
		t.Fatalf("nil censor copied runtime default: %+v", *out.Censor)
	}

	tone := censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 60, ToneHz: 1000}
	out, err = resolveCensor(ctx, RenderOptions{Censor: &tone})
	if err != nil {
		t.Fatal(err)
	}
	if out.Censor == nil || *out.Censor != tone {
		t.Fatalf("tone censor changed: got %+v want %+v", out.Censor, tone)
	}
	if err := out.Censor.Valid(); err != nil {
		t.Fatal(err)
	}
}

func TestSavedSilenceCensorWinsOverRuntimeToneAfterReload(t *testing.T) {
	defaults := runtimecfg.Defaults()
	defaults["censor.enabled"] = true
	defaults["censor.mode"] = "tone"
	ctx := runtimecfg.WithSnapshot(context.Background(), defaults)

	silence := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks", PadMS: 0, ToneHz: 1000}
	doc := Document{Settings: Settings{Censor: &silence}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded Document
	if err := json.Unmarshal(raw, &reloaded); err != nil {
		t.Fatal(err)
	}

	resolved, err := resolveProjectCensor(ctx, reloaded, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resolved == nil || !resolved.Enabled || resolved.Mode != "silence" || resolved.PadMS != 0 {
		t.Fatalf("reloaded project censor = %+v, want enabled silence with zero padding", resolved)
	}
}

func TestExplicitCensorOffOverridesSavedAndRuntimeOn(t *testing.T) {
	defaults := runtimecfg.Defaults()
	defaults["censor.enabled"] = true
	defaults["censor.mode"] = "tone"
	ctx := runtimecfg.WithSnapshot(context.Background(), defaults)
	project := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks", PadMS: 50}
	off := censor.Options{Enabled: false}
	resolved, err := resolveProjectCensor(ctx, Document{Settings: Settings{Censor: &project}}, &off)
	if err != nil || resolved == nil || resolved.Enabled {
		t.Fatalf("explicit off lost precedence: got %+v err=%v", resolved, err)
	}
}

func TestPartialCensorPatchUsesSavedValuesBeforeRuntimeAndKeepsFalseZero(t *testing.T) {
	defaults := runtimecfg.Defaults()
	defaults["censor.enabled"] = true
	defaults["censor.mode"] = "tone"
	ctx := runtimecfg.WithSnapshot(context.Background(), defaults)
	project := censor.Options{Enabled: true, Mode: "silence", Mask: "bleep", PadMS: 80, ToneHz: 1400, Extra: "saved"}
	off, zero := false, float64(0)
	opts, err := resolveRenderCensor(ctx, Document{Settings: Settings{Censor: &project}}, RenderOptions{CensorPatch: &CensorOverrides{Enabled: &off, PadMS: &zero}})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Censor == nil || opts.Censor.Enabled || opts.Censor.PadMS != 0 || opts.Censor.Mode != "silence" || opts.Censor.Mask != "bleep" || opts.Censor.ToneHz != 1400 || opts.Censor.Extra != "saved" || opts.CensorPatch != nil {
		t.Fatalf("partial censor resolution = %+v", opts)
	}
}
