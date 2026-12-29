package templates

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchWorkspaceRendersPreviewTransportControls(t *testing.T) {
	var output bytes.Buffer
	component := StitchWorkspace("project", false, 1, 1080, 1920, stitch.CaptionStyle{}, "", nil, nil, stitch.Timeline{}, "", "", stitch.Snapshot{}, nil, "", "", "", nil, "fixture-operation-key")
	if err := component.Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	for _, want := range []string{
		`data-transport="play"`,
		`aria-label="Play"`,
		`data-transport-mute`,
		`data-transport-volume`,
		`data-transport-captions`,
		`<select data-transport-rate aria-label="Playback speed">`,
		`aria-pressed="true"`,
		`>Clips</div>`,
		`Render 3-second sample`,
		`processed 3-second sample`,
		`Render frame`,
		`data-render-loading`,
		`Snap to frames`,
	} {
		if !strings.Contains(markup, want) {
			t.Errorf("transport markup missing %q", want)
		}
	}

	if path := os.Getenv("STITCH_UI_PREVIEW_PATH"); path != "" {
		doc := stitch.Document{
			Version: 1, Title: "Workspace preview fixture", FPS: 30, Width: 1080, Height: 1920,
			Segments: []stitch.Segment{{ID: "segment-1", Type: "video", VideoID: "source-1", Text: "Sample source", DurationUS: 3_000_000}},
			Captions: []stitch.Caption{{ID: "caption-1", SegmentID: "segment-1", Text: "Sample caption", StartUS: 500_000, EndUS: 2_500_000}},
			Overlays: []stitch.Overlay{{ID: "overlay-1", Kind: "text", Text: "Sample overlay", StartUS: 800_000, EndUS: 2_400_000, X: .1, Y: .1, Width: .4, Height: .1, Opacity: 1, Visible: true}},
		}
		timeline := stitch.Timeline{
			DurationUS: 3_000_000, Width: 1080, Height: 1920, FPS: 30,
			Segments:        []stitch.TimelineSegment{{ID: "segment-1", Type: "video", VideoID: "source-1", Text: "Sample source", StartUS: 0, EndUS: 3_000_000, DurationUS: 3_000_000}},
			Overlays:        doc.Overlays,
			Captions:        []stitch.TimelineCaption{{Caption: doc.Captions[0]}},
			PreviewCaptions: []stitch.TimelineCaption{{Caption: doc.Captions[0]}},
		}
		page := StitchWorkspacePage("preview", "Preview", false, 1, 1080, 1920, stitch.CaptionStyle{}, "", []string{"Tomorrow", "Inter", "Arial"}, nil, timeline, "", "", stitch.Snapshot{Revision: 1, Document: doc}, nil, "", "", "", nil, "fixture-operation-key")
		var pageOutput bytes.Buffer
		if err := page.Render(context.Background(), &pageOutput); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, pageOutput.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if landscapePath := os.Getenv("STITCH_UI_LANDSCAPE_PREVIEW_PATH"); landscapePath != "" {
			landscapeDoc := doc
			landscapeDoc.Width, landscapeDoc.Height = 1920, 1080
			landscapeTimeline := timeline
			landscapeTimeline.Width, landscapeTimeline.Height = 1920, 1080
			landscapePage := StitchWorkspacePage("preview", "Preview", false, 1, 1920, 1080, stitch.CaptionStyle{}, "", []string{"Tomorrow", "Inter", "Arial"}, nil, landscapeTimeline, "", "", stitch.Snapshot{Revision: 1, Document: landscapeDoc}, nil, "", "", "", nil, "fixture-operation-key")
			var landscapeOutput bytes.Buffer
			if err := landscapePage.Render(context.Background(), &landscapeOutput); err != nil {
				t.Fatal(err)
			}
			markup := landscapeOutput.String()
			previewStart := strings.Index(markup, `<div id="stitch-live-preview"`)
			previewEnd := -1
			if previewStart >= 0 {
				if end := strings.Index(markup[previewStart:], ">"); end >= 0 {
					previewEnd = previewStart + end
				}
			}
			if previewStart < 0 || previewEnd < 0 || !strings.Contains(markup[previewStart:previewEnd], `data-canvas-width="1920"`) {
				t.Fatal("landscape preview fixture did not render landscape canvas dimensions")
			}
			if err := os.WriteFile(landscapePath, landscapeOutput.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
