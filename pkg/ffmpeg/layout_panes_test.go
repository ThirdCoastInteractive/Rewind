package ffmpeg

import (
	"bytes"
	"math"
	"os/exec"
	"testing"
)

func TestResolveCropPlacementMatchesCoverAndContainForLandscapeAndPortrait(t *testing.T) {
	cases := []struct {
		name                      string
		sourceWidth, sourceHeight int
		paneAspect                float64
		fit                       string
		want                      CropPlacement
	}{
		{"16:9 crop cover", 1920, 1080, 1, "cover", CropPlacement{Left: -.5, Top: -.0625, Width: 2, Height: 1.125}},
		{"16:9 crop contain", 1920, 1080, 1, "contain", CropPlacement{Left: -.3888888888888889, Top: 0, Width: 1.7777777777777777, Height: 1}},
		{"9:16 crop cover", 1080, 1920, .5625, "cover", CropPlacement{Left: -.5, Top: -.5, Width: 2, Height: 2}},
		{"9:16 crop contain", 1080, 1920, .5625, "contain", CropPlacement{Left: 0, Width: 1, Height: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveCropPlacement(tc.sourceWidth, tc.sourceHeight, .25, 0, .5, 1, tc.paneAspect, tc.fit)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(got.Left-tc.want.Left) > 1e-9 || math.Abs(got.Top-tc.want.Top) > 1e-9 || math.Abs(got.Width-tc.want.Width) > 1e-9 || math.Abs(got.Height-tc.want.Height) > 1e-9 {
				t.Fatalf("placement=%+v want=%+v", got, tc.want)
			}
		})
	}
}

func TestCenteredCropFitMatchesFFmpegCoverAndContainPixels(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	// The source has red edges and a green center. A centered cover crop into a
	// portrait pane must show green at both horizontal edges; contain must show
	// black letterbox pixels above and below the unchanged source image.
	for _, tc := range []struct {
		name, fit, filter string
		sampleX, sampleY  int
		want              []byte
	}{
		{name: "cover", fit: "cover", filter: "scale=100:177:force_original_aspect_ratio=increase,crop=100:177", sampleX: 5, sampleY: 88, want: []byte{1, 128, 1}},
		{name: "contain", fit: "contain", filter: "scale=100:177:force_original_aspect_ratio=decrease,pad=100:177:(ow-iw)/2:(oh-ih)/2:black", sampleX: 50, sampleY: 2, want: []byte{0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := "drawbox=x=0:y=0:w=80:h=180:color=red:t=fill,drawbox=x=80:y=0:w=160:h=180:color=green:t=fill,drawbox=x=240:y=0:w=80:h=180:color=blue:t=fill," + tc.filter + ",format=rgb24"
			cmd := exec.Command(ffmpegPath, "-v", "error", "-f", "lavfi", "-i", "color=black:s=320x180:d=1", "-vf", filter, "-frames:v", "1", "-f", "rawvideo", "pipe:1")
			got, runErr := cmd.Output()
			if runErr != nil {
				t.Fatalf("ffmpeg: %v", runErr)
			}
			offset := (tc.sampleY*100 + tc.sampleX) * 3
			if len(got) < offset+3 || !bytes.Equal(got[offset:offset+3], tc.want) {
				t.Fatalf("sample pixel = %v want %v", got[offset:offset+3], tc.want)
			}
			placement, placeErr := ResolveCropPlacement(320, 180, 0, 0, 1, 1, 100.0/177, tc.fit)
			if placeErr != nil {
				t.Fatal(placeErr)
			}
			if tc.fit == "cover" && placement.Left >= 0 {
				t.Fatalf("cover placement does not center overflow: %+v", placement)
			}
			if tc.fit == "contain" && placement.Top <= 0 {
				t.Fatalf("contain placement does not center letterbox: %+v", placement)
			}
		})
	}
}

func TestResolveLayoutPanesUsesRendererGeometry(t *testing.T) {
	two, err := ResolveLayoutPanes(&Layout{Mode: "two_speakers", Split: "60/40", Crops: []LayoutCrop{{Width: 1, Height: .6}, {Y: .6, Width: 1, Height: .4}}}, 1080, 1920)
	if err != nil || len(two) != 2 || two[0].Height != 1152 || two[1].Y != 1152 || two[1].Height != 768 {
		t.Fatalf("two_speakers panes=%+v err=%v", two, err)
	}
	hosts, err := ResolveLayoutPanes(&Layout{Mode: "screen_hosts", Crops: []LayoutCrop{{Width: 1, Height: .62}, {Width: .5, Height: .38}, {X: .5, Width: .5, Height: .38}}}, 1080, 1920)
	if err != nil || len(hosts) != 3 || hosts[0].Height != 1190 || hosts[1].Y != 1190 || hosts[1].Width != 540 || hosts[2].X != 540 || hosts[2].Height != 730 {
		t.Fatalf("screen_hosts panes=%+v err=%v", hosts, err)
	}
	tall, err := ResolveLayoutPanes(&Layout{Mode: "two_speakers", Split: "84.1/15.9", Crops: []LayoutCrop{{Width: 1, Height: .841}, {Y: .841, Width: 1, Height: .159}}}, 1080, 1920)
	if err != nil || len(tall) != 2 || tall[0].Height < 1600 || tall[0].Height > 1620 {
		t.Fatalf("computed pip panes=%+v err=%v", tall, err)
	}
	pip, err := ResolveLayoutPanes(&Layout{Mode: "picture_in_picture", Crops: []LayoutCrop{{Width: 1, Height: 1}, {X: .62, Y: .58, Width: .34, Height: .36}}}, 1080, 1920)
	if err != nil || len(pip) != 2 || pip[1].X != 736 || pip[1].Width != 344 || pip[1].Anchor != "bottom-right" {
		t.Fatalf("pip panes=%+v err=%v", pip, err)
	}
}
