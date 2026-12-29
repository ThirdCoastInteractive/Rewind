package ffmpeg

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStitchLayoutBuildsPortraitModes(t *testing.T) {
	tests := []struct {
		name   string
		layout *Layout
		parts  []string
	}{
		{"single", &Layout{Mode: "single_speaker", Crops: []LayoutCrop{{X: .1, Y: .2, Width: .4, Height: .6}}}, []string{"crop=iw*0.400000:ih*0.600000:iw*0.100000:ih*0.200000", "scale=1080:1920"}},
		{"two", &Layout{Mode: "two_speakers", Crops: []LayoutCrop{{Width: .5, Height: 1}, {X: .5, Width: .5, Height: 1}}}, []string{"split=2", "vstack=inputs=2", "scale=1080:960"}},
		{"custom_split", &Layout{Mode: "two_speakers", Split: "35/65", Crops: []LayoutCrop{{Width: 1, Height: .35}, {Y: .35, Width: 1, Height: .65}}}, []string{"scale=1080:672", "scale=1080:1248"}},
		{"screen_hosts", &Layout{Mode: "screen_hosts", Crops: []LayoutCrop{{Width: 1, Height: .62}, {Y: .62, Width: .5, Height: .38}, {X: .5, Y: .62, Width: .5, Height: .38}}}, []string{"split", "hstack", "vstack", "scale=1080:1190"}},
		{"preserve", &Layout{Mode: "preserve_scene"}, []string{"scale=540:960:force_original_aspect_ratio=increase", "crop=540:960", "gblur=sigma=19.148542:steps=6", "scale=1080:1920:flags=lanczos", "overlay=(W-w)/2:(H-h)/2"}},
		{"picture_in_picture", &Layout{Mode: "picture_in_picture", Crops: []LayoutCrop{{Width: 1, Height: 1}, {X: .62, Y: .58, Width: .34, Height: .36}}}, []string{"split=2", "scale=1080:1920:force_original_aspect_ratio=increase", "crop=1080:1920", "scale=344:-2", "overlay=W-w:H-h", "crop=iw*0.340000:ih*0.360000:iw*0.620000:ih*0.580000"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := StitchCommandFPS([]Segment{{Type: SegmentClip, Input: "input.mp4", Duration: time.Second, HasAudio: true, Layout: tt.layout}}, nil, "out.mp4", nil, nil, 1080, 1920, 30)
			args := strings.Join(cmd.Build(), " ")
			for _, part := range tt.parts {
				if !strings.Contains(args, part) {
					t.Fatalf("layout command missing %q: %s", part, args)
				}
			}
			if StitchCopyEligible([]Segment{{Type: SegmentClip, Input: "input.mp4", Duration: time.Second, HasAudio: true, Layout: tt.layout}}, nil) {
				t.Fatal("layout should force re-encoding")
			}
		})
	}
}

func TestPreserveSceneBackgroundFilterKeepsSmallDimensionsValid(t *testing.T) {
	filter := preserveSceneBackgroundFilter(2, 2)
	for _, part := range []string{"scale=2:2:", "crop=2:2", "boxblur=1:10:0:10", "scale=2:2:flags=lanczos"} {
		if !strings.Contains(filter, part) {
			t.Fatalf("small preserve-scene filter missing %q: %s", part, filter)
		}
	}
}

func TestPreserveSceneBackgroundFilterMatchesBlurVariance(t *testing.T) {
	for _, canvas := range []struct{ width, height int }{{1080, 1920}, {720, 1280}, {160, 284}} {
		filter := preserveSceneBackgroundFilter(canvas.width, canvas.height)
		if !strings.Contains(filter, "gblur=sigma=19.148542:steps=6") {
			t.Errorf("%dx%d filter does not preserve the radius-10 blur variance: %s", canvas.width, canvas.height, filter)
		}
	}
	// On tiny canvases the existing luma and chroma radii diverge; retain boxblur's per-plane behavior.
	filter := preserveSceneBackgroundFilter(32, 64)
	if !strings.Contains(filter, "boxblur=8:10:4:10") || strings.Contains(filter, "gblur=") {
		t.Fatalf("tiny canvas should keep the per-plane box blur: %s", filter)
	}
}

func TestPreserveSceneGaussianFilterRenders(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping ffmpeg filter render")
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	filter := preserveSceneBackgroundFilter(160, 284)
	cmd := exec.Command(ffmpegPath, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=1", "-vf", filter, "-frames:v", "1", "-pix_fmt", "yuv420p", "-f", "rawvideo", "pipe:1")
	frame, err := cmd.Output()
	if err != nil {
		t.Fatalf("render gaussian preserve-scene frame: %v", err)
	}
	if len(frame) != 160*284*3/2 {
		t.Fatalf("rendered frame has %d bytes; want %d for 160x284 yuv420p", len(frame), 160*284*3/2)
	}
}

func TestLayoutEarlyFPSMatchesLateFPS(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping ffmpeg parity render")
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	singleCrop := LayoutCrop{X: .25, Y: .38, Width: .24, Height: .4}
	gameCrop := LayoutCrop{X: .25, Y: .38, Width: .24, Height: .4}
	camCrop := LayoutCrop{X: .75, Y: .52, Width: .19, Height: .3}
	layouts := []struct {
		name   string
		layout *Layout
	}{
		{"single_cover", &Layout{Mode: "single_speaker", Fit: "cover", Crops: []LayoutCrop{singleCrop}}},
		{"single_contain", &Layout{Mode: "single_speaker", Fit: "contain", Crops: []LayoutCrop{singleCrop}}},
		{"two_50_50", &Layout{Mode: "two_speakers", Split: "50/50", Crops: []LayoutCrop{{X: .22, Y: .08, Width: .65, Height: .65}, {X: 0, Y: .5, Width: .27, Height: .28}}}},
		{"two_40_60", &Layout{Mode: "two_speakers", Split: "40/60", Crops: []LayoutCrop{{X: .22, Y: .08, Width: .65, Height: .65}, {X: 0, Y: .5, Width: .27, Height: .28}}}},
		{"two_60_40", &Layout{Mode: "two_speakers", Split: "60/40", Crops: []LayoutCrop{{X: .7, Y: .26, Width: .3, Height: .55}, {X: .18, Y: .26, Width: .3, Height: .55}}}},
		{"two_65_35", &Layout{Mode: "two_speakers", Split: "65/35", Crops: []LayoutCrop{gameCrop, camCrop}}},
		{"two_65_35_contain", &Layout{Mode: "two_speakers", Fit: "contain", Split: "65/35", Crops: []LayoutCrop{gameCrop, camCrop}}},
	}
	sources := []struct {
		name  string
		lavfi string
	}{
		{"60fps_fractional_eof", "testsrc2=size=640x360:rate=60:duration=0.973"},
		{"5994fps_fractional_eof", "testsrc2=size=640x360:rate=60000/1001:duration=1.013"},
		{"23976fps_fractional_eof", "testsrc2=size=640x360:rate=24000/1001:duration=1.017"},
		{"1fps_eof", "testsrc2=size=640x360:rate=1:duration=1.37"},
		{"irregular_vfr_eof", "testsrc2=size=640x360:rate=60:duration=1.013,select='not(eq(mod(n,5),1))'"},
		{"offset_60fps_eof", "testsrc2=size=640x360:rate=60:duration=1.013,setpts=PTS+0.237/TB"},
	}
	for _, testLayout := range layouts {
		for _, source := range sources {
			t.Run(testLayout.name+"/"+source.name, func(t *testing.T) {
				chains := layoutChains(testLayout.layout, 0, 0, 180, 320, "30", nil, "")
				candidate := strings.Join(chains, ";")
				baseline := candidate
				if testLayout.layout.Mode == "single_speaker" {
					baseline = strings.Replace(baseline, ",fps=30,crop=", ",crop=", 1)
				} else {
					baseline = strings.Replace(baseline, ",fps=30,split=2[", ",split=2[", 1)
					baseline = strings.ReplaceAll(baseline, ",format=yuv420p,setsar=1[lay0", ",fps=30,format=yuv420p,setsar=1[lay0")
				}
				if candidate == baseline {
					t.Fatal("candidate and baseline graphs unexpectedly match")
				}
				render := func(graph string) []byte {
					cmd := exec.Command(ffmpegPath, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", source.lavfi, "-filter_complex_threads", "1", "-filter_complex", graph, "-map", "[v0]", "-f", "framehash", "-hash", "sha256", "pipe:1")
					out, runErr := cmd.CombinedOutput()
					if runErr != nil {
						t.Fatalf("render %s: %v\n%s\n%s", source.name, runErr, graph, out)
					}
					return out
				}
				want, got := render(baseline), render(candidate)
				if string(got) != string(want) {
					t.Fatalf("early FPS changed frame hashes, timestamps, or EOF frame count\nwant:\n%s\ngot:\n%s", want, got)
				}
			})
		}
	}
}
func TestSplitLayoutHardCutsAtKeyframes(t *testing.T) {
	baseCrops := []LayoutCrop{{Width: 1, Height: .5}, {Y: .5, Width: 1, Height: .5}}
	nextCrops := []LayoutCrop{{Width: 1, Height: .6}, {Y: .6, Width: 1, Height: .4}}
	layout := &Layout{
		Mode: "two_speakers", Split: "50/50", Fit: "cover", Crops: baseCrops,
		Keyframes: []LayoutKeyframe{
			{At: 0, Split: "50/50", Crops: baseCrops},
			{At: 4, Split: "60/40", Crops: nextCrops},
			{At: 10, Split: "60/40", Crops: nextCrops},
		},
	}
	spans := SplitLayout(layout, 10)
	if len(spans) != 2 {
		t.Fatalf("spans %+v", spans)
	}
	if spans[0].At != 0 || spans[0].Duration != 4 || spans[0].Layout.Split != "50/50" || len(spans[0].Layout.Keyframes) != 0 {
		t.Fatalf("opening %+v", spans[0])
	}
	if spans[1].At != 4 || spans[1].Duration != 6 || spans[1].Layout.Split != "60/40" || spans[1].Layout.Crops[0].Height != .6 {
		t.Fatalf("cut %+v", spans[1])
	}
	plain := SplitLayout(&Layout{Mode: "preserve_scene"}, 3)
	if len(plain) != 1 || plain[0].Duration != 3 || plain[0].Layout.Mode != "preserve_scene" {
		t.Fatalf("plain %+v", plain)
	}
}

func TestStitchLayoutContainPadAndSixtyForty(t *testing.T) {
	crops := []LayoutCrop{{Width: 1, Height: .6}, {Y: .6, Width: 1, Height: .4}}
	contain := StitchCommandFPS([]Segment{{Type: SegmentClip, Input: "input.mp4", Duration: time.Second, HasAudio: true, Layout: &Layout{Mode: "two_speakers", Fit: "contain", Split: "60/40", Crops: crops}}}, nil, "out.mp4", nil, nil, 1080, 1920, 30)
	args := strings.Join(contain.Build(), " ")
	for _, part := range []string{
		"pad=1080:1152:(ow-iw)/2:(oh-ih)/2",
		"pad=1080:768:(ow-iw)/2:(oh-ih)/2",
		"scale=1080:1152:force_original_aspect_ratio=decrease",
		"scale=1080:768:force_original_aspect_ratio=decrease",
	} {
		if !strings.Contains(args, part) {
			t.Fatalf("contain 60/40 missing %q: %s", part, args)
		}
	}
	if strings.Contains(args, "force_original_aspect_ratio=increase") {
		t.Fatalf("contain should not centre-crop: %s", args)
	}
	cover := StitchCommandFPS([]Segment{{Type: SegmentClip, Input: "input.mp4", Duration: time.Second, HasAudio: true, Layout: &Layout{Mode: "two_speakers", Fit: "cover", Split: "60/40", Crops: crops}}}, nil, "out.mp4", nil, nil, 1080, 1920, 30)
	coverArgs := strings.Join(cover.Build(), " ")
	for _, part := range []string{"scale=1080:1152:force_original_aspect_ratio=increase", "crop=1080:1152", "scale=1080:768:force_original_aspect_ratio=increase", "crop=1080:768"} {
		if !strings.Contains(coverArgs, part) {
			t.Fatalf("cover 60/40 missing %q: %s", part, coverArgs)
		}
	}
	if strings.Contains(coverArgs, "pad=1080:1152") {
		t.Fatalf("cover should keep the centre-crop: %s", coverArgs)
	}
}

func TestStitchLayoutPictureInPictureContain(t *testing.T) {
	crops := []LayoutCrop{{Width: 1, Height: 1}, {X: .66, Y: .62, Width: .32, Height: .36}}
	contain := StitchCommandFPS([]Segment{{Type: SegmentClip, Input: "input.mp4", Duration: time.Second, HasAudio: true, Layout: &Layout{Mode: "picture_in_picture", Fit: "contain", Crops: crops}}}, nil, "out.mp4", nil, nil, 1080, 1920, 30)
	args := strings.Join(contain.Build(), " ")
	for _, part := range []string{
		"scale=1080:1920:force_original_aspect_ratio=decrease",
		"pad=1080:1920:(ow-iw)/2:(oh-ih)/2",
		"scale=344:-2",
		"overlay=W-w:H-h",
	} {
		if !strings.Contains(args, part) {
			t.Fatalf("pip contain missing %q: %s", part, args)
		}
	}
	if strings.Contains(args, "force_original_aspect_ratio=increase") {
		t.Fatalf("contain background should letterbox: %s", args)
	}
}

func TestStitchLayoutRendersPortrait(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping ffmpeg layout render")
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "source.mp4")
	if output, runErr := exec.Command(ffmpegPath, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=30", "-t", "0.8", "-pix_fmt", "yuv420p", input).CombinedOutput(); runErr != nil {
		t.Fatalf("create source: %v\n%s", runErr, output)
	}
	for _, layout := range []*Layout{
		{Mode: "single_speaker", Crops: []LayoutCrop{{X: .1, Y: 0, Width: .8, Height: 1}}},
		{Mode: "two_speakers", Crops: []LayoutCrop{{Width: .5, Height: 1}, {X: .5, Width: .5, Height: 1}}},
		{Mode: "screen_hosts", Crops: []LayoutCrop{{Width: 1, Height: .62}, {Y: .62, Width: .5, Height: .38}, {X: .5, Y: .62, Width: .5, Height: .38}}},
		{Mode: "preserve_scene"},
		{Mode: "two_speakers", Fit: "contain", Split: "60/40", Crops: []LayoutCrop{{Width: 1, Height: .6}, {Y: .6, Width: 1, Height: .4}}},
		{Mode: "picture_in_picture", Crops: []LayoutCrop{{Width: 1, Height: 1}, {X: .66, Y: .62, Width: .32, Height: .36}}},
		{Mode: "picture_in_picture", Fit: "contain", Crops: []LayoutCrop{{Width: 1, Height: 1}, {X: .66, Y: .62, Width: .32, Height: .36}}},
	} {
		output := filepath.Join(dir, strings.ReplaceAll(layout.Mode, "_", "-")+".mp4")
		cmd := StitchCommandFPS([]Segment{{Type: SegmentClip, Input: input, Duration: 700 * time.Millisecond, Layout: layout}}, nil, output, nil, nil, 1080, 1920, 30)
		if err := cmd.Run(context.Background()); err != nil {
			t.Fatalf("render %s: %v\n%s", layout.Mode, err, strings.Join(cmd.Build(), " "))
		}
		probe, err := Probe(context.Background(), output)
		if err != nil || probe.Width != 1080 || probe.Height != 1920 {
			t.Fatalf("%s output=%#v err=%v", layout.Mode, probe, err)
		}
	}
}
