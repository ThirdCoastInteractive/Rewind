package stitch

import "testing"

func TestInitialRenderPriority(t *testing.T) {
	landscape := Document{Width: 1920, Height: 1080}
	portrait := Document{Width: 1080, Height: 1920}
	for _, tt := range []struct {
		name, kind string
		doc        Document
		duration   int64
		opts       RenderOptions
		want       int
	}{
		{"long", "export", landscape, 7200, RenderOptions{}, 0},
		{"unknown", "export", landscape, 0, RenderOptions{}, 0},
		{"under one minute", "export", landscape, 59, RenderOptions{}, 91},
		{"one minute", "export", landscape, 60, RenderOptions{}, 0},
		{"short", "export", portrait, 90, RenderOptions{}, 92},
		{"range", "export", landscape, 7200, RenderOptions{Scope: "range", StartUS: 10e6, EndUS: 38e6}, 90},
		{"manual", "export", portrait, 12, RenderOptions{Priority: 900}, 900},
		{"preview", "preview", portrait, 4, RenderOptions{}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			snap := RenderSnapshot{Document: tt.doc, Timeline: Timeline{DurationUS: tt.duration * 1e6}}
			if got := initialRenderPriority(tt.kind, snap, tt.opts); got != tt.want {
				t.Fatalf("got %d want %d", got, tt.want)
			}
		})
	}
}
