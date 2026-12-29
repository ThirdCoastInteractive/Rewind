package encode

import (
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestScalePreviewTitleFontsFollowsCanvas(t *testing.T) {
	t.Parallel()
	segments := []ffmpeg.Segment{
		{Type: ffmpeg.SegmentTitle, FontSize: 96, TitleDuration: time.Second},
		{Type: ffmpeg.SegmentTitle, TitleDuration: time.Second},
		{Type: ffmpeg.SegmentClip, FontSize: 96},
	}
	got := scalePreviewTitleFonts(segments, 1080, 480)
	if got[0].FontSize != 43 {
		t.Fatalf("explicit title size = %d, want 43", got[0].FontSize)
	}
	if got[1].FontSize != 43 {
		t.Fatalf("default title size = %d, want 43", got[1].FontSize)
	}
	if got[2].FontSize != 96 {
		t.Fatalf("clip font changed: %d", got[2].FontSize)
	}
	unchanged := []ffmpeg.Segment{{Type: ffmpeg.SegmentTitle, FontSize: 72, TitleDuration: time.Second}}
	same := scalePreviewTitleFonts(unchanged, 480, 480)
	if same[0].FontSize != 72 {
		t.Fatalf("unchanged canvas scaled titles: %d", same[0].FontSize)
	}
}

func TestScaleImageOverlayToPreviewCanvas(t *testing.T) {
	t.Parallel()
	overlay := stitch.Overlay{X: 192, Y: 108, Width: 960, Height: 540}
	got := scaleImageOverlayToCanvas(overlay, 1920, 1080, 854, 480)
	if got.X < 85 || got.X > 86 || got.Y < 47 || got.Y > 49 || got.Width < 426 || got.Width > 428 || got.Height < 239 || got.Height > 241 {
		t.Fatalf("scaled overlay = %+v", got)
	}
	same := scaleImageOverlayToCanvas(overlay, 854, 480, 854, 480)
	if same.X != overlay.X || same.Width != overlay.Width {
		t.Fatalf("same canvas changed overlay: %+v", same)
	}
}
