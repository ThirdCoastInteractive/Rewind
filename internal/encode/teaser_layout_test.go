package encode

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/utils/crops"
)

func TestLayoutPiecesFollowKeyframes(t *testing.T) {
	layout := encoderLayout(&stitch.TeaserLayout{
		Mode:  stitch.TeaserLayoutTwoSpeakers,
		Split: "50/50",
		Crops: []stitch.TeaserCrop{{Width: 1, Height: .5}, {Y: .5, Width: 1, Height: .5}},
		Keyframes: []stitch.TeaserKeyframe{{
			At: 2, Split: "60/40",
			Crops: []stitch.TeaserCrop{{Width: 1, Height: .6}, {Y: .6, Width: 1, Height: .4}},
		}},
	})
	pieces := layoutPieces(ffmpeg.Segment{Start: 10 * time.Second, Duration: 5 * time.Second, VideoFilters: []string{"eq"}}, layout)
	if len(pieces) != 2 {
		t.Fatalf("%d pieces", len(pieces))
	}
	if pieces[0].Start != 10*time.Second || pieces[0].Duration != 2*time.Second || pieces[0].Layout.Split != "50/50" {
		t.Fatalf("first %+v", pieces[0])
	}
	if pieces[1].Start != 12*time.Second || pieces[1].Duration != 3*time.Second || pieces[1].Layout.Split != "60/40" || len(pieces[1].Layout.Keyframes) != 0 {
		t.Fatalf("second %+v layout %+v", pieces[1], pieces[1].Layout)
	}
	if len(pieces[0].VideoFilters) != 1 || &pieces[0].VideoFilters[0] == &pieces[1].VideoFilters[0] {
		t.Fatal("filter slices are shared")
	}
}

func TestShotsClearKeyframedLayout(t *testing.T) {
	_, shots, layout, err := encoderMulticam(stitchSegmentJSON{
		Layout: &stitch.TeaserLayout{
			Mode:  stitch.TeaserLayoutTwoSpeakers,
			Crops: []stitch.TeaserCrop{{Width: 1, Height: .5}, {Y: .5, Width: 1, Height: .5}},
			Keyframes: []stitch.TeaserKeyframe{{
				At:    1,
				Crops: []stitch.TeaserCrop{{Width: 1, Height: .6}, {Y: .6, Width: 1, Height: .4}},
			}},
		},
		Crops: crops.CropArray{{ID: "a", Width: 1, Height: 1}},
		Shots: crops.ShotList{{CropID: "a", Start: 0, End: 5}},
	}, 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	if layout != nil || len(shots) != 1 {
		t.Fatalf("layout %#v shots %#v", layout, shots)
	}
}

func TestResolveCamTopPIPUsesOriginalProbeAndKeyframes(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is unavailable")
	}
	input := filepath.Join(t.TempDir(), "source.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=black:s=1920x1080:r=30", "-t", "1", "-pix_fmt", "yuv420p", "-y", input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create source fixture: %v: %s", err, output)
	}
	cam := ffmpeg.LayoutCrop{Width: 352.0 / 1920, Height: 198.0 / 1080}
	keyframeCam := ffmpeg.LayoutCrop{Width: .5, Height: 1}
	layout := &ffmpeg.Layout{Mode: "two_speakers", Split: "cam_top_pip", Crops: []ffmpeg.LayoutCrop{cam, {Width: 1, Height: 1}}, Keyframes: []ffmpeg.LayoutKeyframe{{At: 2, Crops: []ffmpeg.LayoutCrop{keyframeCam, {Width: 1, Height: 1}}}}}
	resolved, err := resolveCamTopPIP(context.Background(), input, 1080, 1920, layout)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Split != "31.640625/68.359375" || resolved.Keyframes[0].Split != "63.28125/36.71875" {
		t.Fatalf("resolved layout=%+v", resolved)
	}
	if layout.Split != "cam_top_pip" || layout.Keyframes[0].Split != "" {
		t.Fatal("resolver mutated the persisted layout")
	}
	for _, renderLayout := range []*ffmpeg.Layout{
		resolved,
		{Mode: "two_speakers", Split: "35/65", Crops: []ffmpeg.LayoutCrop{{Width: 1, Height: .35}, {Y: .35, Width: 1, Height: .65}}},
	} {
		output := filepath.Join(t.TempDir(), "layout.mp4")
		cmd := ffmpeg.StitchCommandFPS([]ffmpeg.Segment{{Type: ffmpeg.SegmentClip, Input: input, Duration: time.Second, Layout: renderLayout}}, nil, output, nil, nil, 1080, 1920, 30)
		if err := cmd.Run(context.Background()); err != nil {
			t.Fatalf("render split %q: %v\n%s", renderLayout.Split, err, strings.Join(cmd.Build(), " "))
		}
		probe, err := ffmpeg.Probe(context.Background(), output)
		if err != nil || probe.Width != 1080 || probe.Height != 1920 {
			t.Fatalf("rendered split %q output=%#v err=%v", renderLayout.Split, probe, err)
		}
	}
}
