package ffmpeg

import (
	"strings"
	"testing"
)

func TestCompileScaleKeepsLanczosFlags(t *testing.T) {
	opts, err := CompileFilters([]FilterSpec{{
		Type:   "scale",
		Params: map[string]any{"width": float64(1920), "height": float64(1080), "flags": "lanczos"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	args := NewCommand("in.mp4", "out.mp4", opts...).Build()
	if !strings.Contains(strings.Join(args, " "), "scale=1920:1080:flags=lanczos") {
		t.Fatalf("args = %q", args)
	}
}

func TestCompileScaleRejectsUnsafeFlags(t *testing.T) {
	_, err := CompileFilters([]FilterSpec{{
		Type:   "scale",
		Params: map[string]any{"width": 1920, "height": 1080, "flags": "lanczos,crop"},
	}}, nil)
	if err == nil {
		t.Fatal("expected invalid flags")
	}
}
