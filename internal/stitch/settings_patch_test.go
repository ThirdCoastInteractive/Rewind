package stitch

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func richSettings() Settings {
	contrast := 1.4
	return Settings{
		Quality: "high", Format: "mp4", Background: "#000000", AudioGain: 3,
		Filter:      []byte(`[{"type":"scale"}]`),
		CaptionMode: "burn", CaptionFont: "Tomorrow",
		Picture: &PictureLook{Preset: "punch", Brightness: 0.2, Contrast: &contrast},
		Censor:  &censor.Options{Enabled: true, Mode: "tone", Mask: "bleep", Mild: true, Extra: "dance", PadMS: 40, ToneHz: 800},
	}
}

func TestPatchSettingsKeepsAbsentAndAppliesZeros(t *testing.T) {
	got, err := PatchSettings(richSettings(), []byte(`{"audio_gain":0,"caption_font":"","picture":{"preset":"grayscale"},"censor":{"enabled":false,"extra":"","mild":false,"moderate":true,"pad_ms":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Quality != "high" || got.Format != "mp4" || got.CaptionMode != "burn" || got.AudioGain != 0 || got.CaptionFont != "" {
		t.Fatalf("scalars: %+v", got)
	}
	if string(got.Filter) != `[{"type":"scale"}]` {
		t.Fatalf("filter changed: %s", got.Filter)
	}
	if got.Picture == nil || got.Picture.Preset != "grayscale" || got.Picture.Brightness != 0.2 || got.Picture.Contrast == nil || *got.Picture.Contrast != 1.4 {
		t.Fatalf("picture: %+v", got.Picture)
	}
	if got.Censor == nil || got.Censor.Enabled || !got.Censor.Moderate || got.Censor.Mild || got.Censor.Extra != "" || got.Censor.PadMS != 0 || got.Censor.Mode != "tone" || got.Censor.ToneHz != 800 {
		t.Fatalf("censor: %+v", got.Censor)
	}
	cleared, err := PatchSettings(got, []byte(`{"picture":null,"censor":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Picture != nil || cleared.Censor != nil || cleared.Quality != "high" || cleared.AudioGain != 0 {
		t.Fatalf("clear: %+v", cleared)
	}
}

func TestPatchSettingsRejectsUnsupportedCropAndLook(t *testing.T) {
	if _, err := PatchSettings(richSettings(), []byte(`{"crop":{"x":1}}`)); err == nil || !strings.Contains(err.Error(), "crop") {
		t.Fatalf("crop: %v", err)
	}
	if _, err := PatchSettings(richSettings(), []byte(`{"look":{"preset":"noir"}}`)); err == nil || !strings.Contains(err.Error(), "look") {
		t.Fatalf("look: %v", err)
	}
	got, err := PatchSettings(richSettings(), []byte(`{"crop":{},"look":[],"filter":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Crop) != "{}" || string(got.Look) != "[]" || string(got.Filter) != "[]" || got.Quality != "high" {
		t.Fatalf("empty raw: crop=%s look=%s filter=%s", got.Crop, got.Look, got.Filter)
	}
	if _, err := PatchSettings(richSettings(), []byte(`{"pictur":"punch"}`)); err == nil || !strings.Contains(err.Error(), "unknown settings field") {
		t.Fatalf("unknown: %v", err)
	}
}

func TestPatchSettingsNonePresetAndApplyKeepsZeros(t *testing.T) {
	got, err := PatchSettings(richSettings(), []byte(`{"picture":{"preset":"none","brightness":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Picture == nil || got.Picture.Preset != "" || got.Picture.Brightness != 0 || got.Picture.Contrast == nil {
		t.Fatalf("none preset: %+v", got.Picture)
	}
	doc := baseDoc()
	doc.Settings = richSettings()
	ops := []Operation{{Type: "set_settings", Settings: &got}}
	next, _, err := Apply(doc, ops)
	if err != nil {
		t.Fatal(err)
	}
	if next.Settings.AudioGain != 3 || next.Settings.CaptionFont != "Tomorrow" || next.Settings.Quality != "high" {
		t.Fatalf("apply scalars: %+v", next.Settings)
	}
	if next.Settings.Picture == nil || next.Settings.Picture.Preset != "" || next.Settings.Picture.Brightness != 0 || next.Settings.Censor == nil || !next.Settings.Censor.Enabled || next.Settings.Censor.Extra != "dance" {
		t.Fatalf("apply nested: picture=%+v censor=%+v", next.Settings.Picture, next.Settings.Censor)
	}
	zeroed, err := PatchSettings(richSettings(), []byte(`{"audio_gain":0,"caption_font":"","censor":{"enabled":false,"extra":""}}`))
	if err != nil {
		t.Fatal(err)
	}
	next, _, err = Apply(doc, []Operation{{Type: "set_settings", Settings: &zeroed}})
	if err != nil {
		t.Fatal(err)
	}
	if next.Settings.AudioGain != 0 || next.Settings.CaptionFont != "" || next.Settings.Format != "mp4" || next.Settings.Censor == nil || next.Settings.Censor.Enabled || next.Settings.Censor.Extra != "" || next.Settings.Censor.Mode != "tone" {
		t.Fatalf("zeros did not survive apply: %+v censor=%+v", next.Settings, next.Settings.Censor)
	}
}
