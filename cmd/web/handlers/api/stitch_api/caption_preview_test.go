package stitch_api

import (
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCaptionOptionsFromSignalPreservesStyleAndSelection(t *testing.T) {
	var sig captionPreviewSignal
	sig.Caption.PresetID = "7e6f2c50-3f86-49be-8ea8-6850903a196e"
	sig.Caption.MaxChars = 18
	sig.Caption.MaxLines = 1
	sig.Caption.ChunkWords = 2
	sig.Caption.Animation = "pop"
	sig.CaptionIDsText = "cap-a, cap-b"
	sig.CanvasWidth = 1080
	sig.CanvasHeight = 1920
	opts := captionOptionsFromSignal(sig)
	if opts.PresetStyle == nil || len(opts.CaptionIDs) != 2 || opts.CaptionIDs[0] != "cap-a" || opts.MaxCharsPerLine != 18 || opts.MaxLines != 1 || opts.ChunkWords != 2 {
		t.Fatalf("preset options or caption selection were lost: %#v", opts)
	}
	sig.Caption.PresetID = ""
	sig.Caption.Custom = stitch.CaptionStyle{Font: "Anton", FontSize: 88, Color: "#ffffff", OutlineColor: "#000000", OutlineWidth: 2, X: 540, Y: 1689.6}
	opts = captionOptionsFromSignal(sig)
	if opts.PresetStyle == nil || opts.PresetStyle.Font != "Anton" || opts.PresetStyle.FontSize != 88 || opts.PresetStyle.X != 540 || opts.PresetStyle.Y != 1689.6 {
		t.Fatalf("custom style defaults/values were not preserved: %#v", opts.PresetStyle)
	}
	sig.Caption.Custom.X = 0
	sig.Caption.Custom.Y = 0
	opts = captionOptionsFromSignal(sig)
	if opts.PresetStyle.X != 0 || opts.PresetStyle.Y != 0 {
		t.Fatalf("explicit zero position was changed: x=%v y=%v", opts.PresetStyle.X, opts.PresetStyle.Y)
	}
}

func TestAdjacentCaptionStartNavigatesAroundPlayhead(t *testing.T) {
	captions := []stitch.Caption{
		{ID: "later", StartUS: 4_000_000, EndUS: 5_000_000},
		{ID: "first", StartUS: 1_000_000, EndUS: 2_000_000},
		{ID: "invalid", StartUS: 8_000_000, EndUS: 8_000_000},
	}
	if got, ok := adjacentCaptionStart(captions, 3_000_000, true); !ok || got != 4_000_000 {
		t.Fatalf("next cue=%d %v, want 4000000 true", got, ok)
	}
	if got, ok := adjacentCaptionStart(captions, 3_000_000, false); !ok || got != 1_000_000 {
		t.Fatalf("previous cue=%d %v, want 1000000 true", got, ok)
	}
	if _, ok := adjacentCaptionStart(nil, 0, true); ok {
		t.Fatal("empty caption list unexpectedly navigated")
	}
}
