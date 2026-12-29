package templates

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestReviewLiveOverlayAssetsAndText(t *testing.T) {
	timeline := stitch.Timeline{
		Width: 1920, Height: 1080, DurationUS: 5_000_000, FPS: 30,
		Overlays: []stitch.Overlay{
			{ID: "still", Visible: true, Kind: "image", AssetID: "asset-a", Width: 1280, Height: 720, X: 192, Y: 108, Opacity: 1, StartUS: 1_000_000, EndUS: 3_000_000, Z: 3},
			{ID: "month", Visible: true, Kind: "text", Text: "DEC 2026", Font: "Archivo Black", FontSize: 49, Background: "#ababab", EndUS: 4_000_000, Z: 4, Opacity: 1},
			{ID: "off", Kind: "image", AssetID: "hidden-asset", EndUS: 3_000_000},
		},
	}
	var output bytes.Buffer
	if err := StitchReviewLivePlayer("project-a", StitchReviewLive{Revision: 8, Timeline: timeline, Width: 1920, Height: 1080}).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`data-project-id="project-a"`, "data-review-frame", "data-frame-preview-image", `data-overlay-asset="asset-a"`, "left:10.000000%;top:10.000000%", "z-index:3", `data-start-us="1000000"`, `data-end-us="3000000"`, `data-overlay-font="Archivo Black"`, "DEC 2026", "z-index:4"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("missing %q in live preview", want)
		}
	}
	for _, unwanted := range []string{"hidden-asset", "live asset preview unavailable", "background:#ababab"} {
		if strings.Contains(output.String(), unwanted) {
			t.Errorf("unexpected %q in live preview", unwanted)
		}
	}
}

func TestStitchLivePreviewLeavesThePictureClear(t *testing.T) {
	timeline := stitch.Timeline{
		DurationUS: 3_004_800_000,
		Width:      1920,
		Height:     1080,
		FPS:        30,
		Segments: []stitch.TimelineSegment{
			{ID: "short", Type: "video", StartUS: 0, EndUS: 4_800_000},
			{ID: "long", Type: "video", StartUS: 4_800_000, EndUS: 3_004_800_000, Transition: &stitch.Transition{Kind: stitch.TransitionFadeBlack, DurationUS: 500_000}},
		},
	}
	var output bytes.Buffer
	if err := StitchLivePreview(8, timeline, "", 1920, 1080).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if !strings.Contains(markup, `data-transition-kind="fade_black"`) {
		t.Fatal("live preview dropped the clip transition")
	}
	for _, banned := range []string{
		`data-look-before-canvas`,
		`data-look-after-canvas`,
		`data-look-fidelity`,
		`data-look-motion`,
		"Approximation",
		"not the export render",
	} {
		if strings.Contains(markup, banned) {
			t.Errorf("live preview still covers the picture with %q", banned)
		}
	}
}

func TestStitchPictureReadoutNamesTheClip(t *testing.T) {
	var output bytes.Buffer
	if err := StitchPictureReadout().Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	for _, want := range []string{
		`class="stitch-picture-readout"`,
		`data-stitch-look-preview`,
		`data-look-scope`,
		`data-look-transition`,
		`data-look-gaps`,
		`data-look-stale`,
		"No look",
		">Cut<",
		"Behind the saved project.",
	} {
		if !strings.Contains(markup, want) {
			t.Errorf("picture readout missing %q", want)
		}
	}
}

func TestStitchLivePreviewKeepsPortraitCanvasAndResolvedLayout(t *testing.T) {
	timeline := stitch.Timeline{
		Width: 1080, Height: 1920,
		Segments: []stitch.TimelineSegment{{
			ID: "teaser-segment-1", Type: "video", SourceURL: "/source.mp4", StartUS: 0, EndUS: 1_000_000,
			LayoutSpans: []stitch.TimelineLayoutSpan{{
				StartUS: 0, EndUS: 1_000_000,
				Panes: []stitch.TimelinePane{
					{Crop: stitch.TeaserCrop{X: .15, Y: .215, Width: .393, Height: .62}, Left: .15, Top: .215, Width: .393, Height: .62},
					{Crop: stitch.TeaserCrop{X: .805, Y: .215, Width: .19, Height: .3}, Left: .805, Top: .215, Width: .19, Height: .3},
				},
			}},
		}},
	}
	var output bytes.Buffer
	if err := StitchLivePreview(3, timeline, "", 1920, 1080).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	for _, want := range []string{`#stitch-preview{--stitch-aspect:0.5625}`, `data-canvas-width="1080"`, `data-canvas-height="1920"`, `data-crop-x="0.150000"`, `data-left="0.805000"`, `data-width="0.190000"`} {
		if !strings.Contains(markup, want) {
			t.Errorf("portrait preview markup missing %q: %s", want, markup)
		}
	}
}

func TestStitchLivePreviewFallsBackToSavedCanvasDimensions(t *testing.T) {
	var output bytes.Buffer
	if err := StitchLivePreview(4, stitch.Timeline{}, "preview unavailable", 1080, 1920).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if !strings.Contains(markup, `#stitch-preview{--stitch-aspect:0.5625}`) || !strings.Contains(markup, `data-canvas-width="1080"`) || !strings.Contains(markup, `data-canvas-height="1920"`) {
		t.Fatalf("preview error fallback lost saved portrait dimensions: %s", markup)
	}
}

func TestStitchLivePreviewUsesBoundedServerRenderedMediaPool(t *testing.T) {
	timeline := stitch.Timeline{
		DurationUS: 2_000_000,
		Width:      1920,
		Height:     1080,
		FPS:        30,
		Segments: []stitch.TimelineSegment{{
			ID: "cut-a", VideoID: "source-a", StartUS: 0, EndUS: 2_000_000,
			LayoutSpans: []stitch.TimelineLayoutSpan{{
				StartUS: 0, EndUS: 2_000_000,
				Panes: []stitch.TimelinePane{
					{Crop: stitch.TeaserCrop{Width: .5, Height: 1}, Left: 0, Width: .5, Height: 1},
					{Crop: stitch.TeaserCrop{X: .5, Width: .5, Height: 1}, Left: .5, Width: .5, Height: 1},
				},
			}},
		}},
		PreviewCaptions: []stitch.TimelineCaption{{Caption: stitch.Caption{StartUS: 200_000, EndUS: 800_000, Text: "hello", Style: stitch.CaptionStyle{WordHighlight: true}, Words: []stitch.Word{{Text: "hello", StartUS: 200_000, EndUS: 800_000}}}}},
		CensorIntervals: []stitch.TimelineCensorInterval{{Word: "hello", StartUS: 250_000, EndUS: 750_000}},
	}
	var output bytes.Buffer
	if err := StitchLivePreview(7, timeline, "", 1920, 1080).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if got := strings.Count(markup, "data-live-video"); got != 6 {
		t.Fatalf("media pool has %d videos, want 6 across two layers", got)
	}
	for _, layer := range []string{"primary", "secondary"} {
		if got := strings.Count(markup, "stitch-live-"+layer+"-video-"); got != 3 {
			t.Errorf("%s media pool has %d videos, want exactly 3", layer, got)
		}
	}
	for _, want := range []string{`id="stitch-live-primary-video-0"`, `id="stitch-live-secondary-video-0"`, `data-preview-video`, `data-live-state`, `data-left="0.500000"`, `data-live-word`, `data-live-bleep`, `data-timeline-revision="7"`} {
		if !strings.Contains(markup, want) {
			t.Errorf("markup missing %q", want)
		}
	}
	if strings.Contains(markup, `src="/api/videos/`) {
		t.Fatal("source URLs must be switched in the bounded media pool, not preloaded per cut")
	}
}

func TestStitchVideoStyleUsesResolvedSourceCropGeometry(t *testing.T) {
	for _, tc := range []struct {
		name, fit     string
		width, height int
		want          string
	}{
		{name: "landscape cover", fit: "cover", width: 1920, height: 1080, want: "object-fit:fill"},
		{name: "portrait contain", fit: "contain", width: 1080, height: 1920, want: "object-fit:fill"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pane := stitch.TimelinePane{Crop: stitch.TeaserCrop{X: .1, Y: .05, Width: .8, Height: .9}, SourceWidth: tc.width, SourceHeight: tc.height, Fit: tc.fit, Width: 1, Height: 1}
			got := stitchVideoStyle(pane, 16.0/9)
			placement, err := ffmpeg.ResolveCropPlacement(tc.width, tc.height, .1, .05, .8, .9, 16.0/9, tc.fit)
			if err != nil {
				t.Fatal(err)
			}
			wantPosition := fmt.Sprintf("left:%g%%;top:%g%%;width:%g%%;height:%g%%", placement.Left*100, placement.Top*100, placement.Width*100, placement.Height*100)
			if !strings.HasPrefix(got, wantPosition) || !strings.Contains(got, tc.want) {
				t.Fatalf("style %q does not match canonical placement %q", got, wantPosition)
			}
		})
	}
}

func TestStitchCaptionStyleScalesWithCanvas(t *testing.T) {
	style := stitch.CaptionStyle{X: 960, Y: 1032, FontSize: 48, SafeArea: true, Bold: true, MaxLines: 2}
	got := stitchCaptionStyle(style, 1920, 1080)
	for _, want := range []string{"left:50%", "top:90%", "font-size:max(8px,4.444444444444445cqh)", "-webkit-line-clamp:2", "-webkit-text-stroke:"} {
		if !strings.Contains(got, want) {
			t.Errorf("caption style missing %q: %s", want, got)
		}
	}
	if strings.Contains(got, "left:960px") || strings.Contains(got, "top:1032px") || strings.Contains(got, "font-size:48px") {
		t.Fatalf("caption uses canvas pixels directly: %s", got)
	}
}

func TestStitchLivePreviewPlaysWhileWordTimingIsQueued(t *testing.T) {
	var output bytes.Buffer
	timeline := stitch.Timeline{
		DurationUS:     1_000_000,
		Width:          1920,
		Height:         1080,
		FPS:            30,
		WordTimingNote: stitch.WordTimingPreviewNote,
		Segments: []stitch.TimelineSegment{{
			ID: "cut", Type: "clip", VideoID: "video-1", SourceURL: "/api/videos/video-1/stream",
			StartUS: 0, EndUS: 1_000_000,
		}},
	}
	if err := StitchLivePreview(9, timeline, "", 1920, 1080).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if strings.Contains(markup, `data-preview-unavailable="true"`) || strings.Contains(markup, "Live preview unavailable") {
		t.Fatalf("queued word timing blocked preview: %s", markup)
	}
	if !strings.Contains(markup, `data-word-timing-note`) || !strings.Contains(markup, stitch.WordTimingPreviewNote) {
		t.Fatalf("missing word timing note: %s", markup)
	}
	if !strings.Contains(markup, `/api/videos/video-1/stream`) {
		t.Fatal("preview omitted the source")
	}
}

func TestStitchLivePreviewShowsCensorFailureWithoutVideo(t *testing.T) {
	var output bytes.Buffer
	if err := StitchLivePreview(8, stitch.Timeline{}, `censor: video source-a "Sample" has no word timings; re-transcribe it`, 1920, 1080).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if !strings.Contains(markup, `data-preview-unavailable="true"`) || !strings.Contains(markup, `Live preview unavailable:`) {
		t.Fatalf("missing inline unavailable state: %s", markup)
	}
	if strings.Contains(markup, `src="/api/videos/`) {
		t.Fatal("failed censor resolution must not render uncensored source media")
	}
}

func TestStitchLiveOverlayVectorsUseLocalPixelGeometry(t *testing.T) {
	arrow := stitch.Overlay{Kind: "arrow", X: 120, Y: 80, Width: 100, Height: 60}
	if got, want := stitchLiveArrowHead(arrow), "100,60 66,50 82,26"; got != want {
		t.Fatalf("arrow head points = %q, want export canvas-local points %q", got, want)
	}
	if got := stitchLiveVectorStyle(arrow, true); !strings.Contains(got, "stroke:#57d5b2") || !strings.Contains(got, "stroke-width:8") || !strings.Contains(got, "fill:#57d5b2") {
		t.Fatalf("arrow vector style does not match the export stroke: %q", got)
	}
	freehand := stitch.Overlay{X: 120, Y: 80, Points: []stitch.Point{{X: 10, Y: 20}, {X: 80, Y: 40}}}
	if got, want := stitchLiveOverlayPoints(freehand), "10,20 80,40"; got != want {
		t.Fatalf("freehand local points = %q, want %q", got, want)
	}
	if got := stitchLiveVectorStyle(freehand, false); !strings.Contains(got, "fill:none") {
		t.Fatalf("freehand vector must stay unfilled: %q", got)
	}
}

func TestStitchLivePreviewRendersFullFrameStateForExportBackedSourceURL(t *testing.T) {
	timeline := stitch.Timeline{
		DurationUS: 1_000_000,
		Width:      1920,
		Height:     1080,
		FPS:        30,
		Segments: []stitch.TimelineSegment{{
			ID: "export-source", Type: "clip", ExportJobID: "export-1",
			SourceURL: "/api/exports/export-1/stream", StartUS: 0, EndUS: 1_000_000,
		}},
	}
	var output bytes.Buffer
	if err := StitchLivePreview(1, timeline, "", 1920, 1080).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if !strings.Contains(markup, `data-source-url="/api/exports/export-1/stream"`) || !strings.Contains(markup, `data-live-pane-state`) {
		t.Fatalf("export-backed source URL did not receive a full-frame playback state: %s", markup)
	}
}
