package ffmpeg

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/utils/crops"
)

func TestExportThreadCount(t *testing.T) {
	t.Parallel()
	got := ExportThreadCount(0)
	if got < 1 || got > 16 {
		t.Fatalf("ExportThreadCount(0)=%d, want 1..16", got)
	}
	if ExportThreadCount(-4) < 1 || ExportThreadCount(-4) > 16 {
		t.Fatalf("negative should use the CPU cap, got %d", ExportThreadCount(-4))
	}
	if ExportThreadCount(99) != 32 {
		t.Fatalf("ExportThreadCount(99)=%d", ExportThreadCount(99))
	}
	if ExportThreadCount(4) != 4 {
		t.Fatalf("ExportThreadCount(4)=%d", ExportThreadCount(4))
	}
	if ExportThreadCount(1) != 1 {
		t.Fatalf("ExportThreadCount(1)=%d", ExportThreadCount(1))
	}
}

func TestStitchCommandCapsDecoderThreadsAcrossInputs(t *testing.T) {
	t.Parallel()
	segments := make([]Segment, 17)
	for i := range segments {
		segments[i] = Segment{Type: SegmentClip, Input: fmt.Sprintf("clip-%02d.mp4", i), Duration: time.Second, HasAudio: true}
	}
	args := StitchCommandFPS(segments, nil, "out.mp4", nil, nil, 1280, 720, 30,
		VideoCodec("libx264"), ExportThreads(16)).Build()
	assertInputDecoderThreads(t, args, 17, 2)
}

func TestMultiInputStitchKeepsLargerDecoderBudget(t *testing.T) {
	t.Parallel()
	segments := []Segment{
		{Type: SegmentClip, Input: "one.mp4", Duration: time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "two.mp4", Duration: time.Second, HasAudio: true},
	}
	args := StitchCommandFPS(segments, nil, "out.mp4", nil, nil, 1280, 720, 30,
		VideoCodec("libx264"), ExportThreads(8)).Build()
	assertInputDecoderThreads(t, args, 2, 4)
}

func TestSingleInputStitchKeepsFullDecoderBudget(t *testing.T) {
	t.Parallel()
	args := StitchCommandFPS([]Segment{{Type: SegmentClip, Input: "clip.mp4", Duration: time.Second, HasAudio: true}}, nil,
		"out.mp4", nil, nil, 1280, 720, 30, VideoCodec("libx264"), ExportThreads(4)).Build()
	assertInputDecoderThreads(t, args, 1, 4)
}

func TestMultiCropCommandKeepsSingleInputDecoderBudget(t *testing.T) {
	t.Parallel()
	shots := crops.ShotList{{CropID: "a", Start: 0, End: 1}}
	cropMap := map[string]crops.Crop{"a": {ID: "a", X: .5, Y: .5, Width: .5, Height: .5}}
	args := MultiCropCommand("input.mp4", shots, cropMap, 320, 180, "out.mp4",
		VideoCodec("libx264"), ExportThreads(16)).Build()
	assertInputDecoderThreads(t, args, 1, 4)
}

func assertInputDecoderThreads(t *testing.T, args []string, wantInputs, wantThreads int) {
	t.Helper()
	inputs := 0
	for i, arg := range args {
		if arg != "-i" {
			continue
		}
		inputs++
		if i < 2 || args[i-2] != "-threads" || args[i-1] != strconv.Itoa(wantThreads) {
			t.Fatalf("input %d is not preceded by -threads %d: %v", inputs, wantThreads, args)
		}
	}
	if inputs != wantInputs {
		t.Fatalf("input count = %d, want %d: %v", inputs, wantInputs, args)
	}
}

func TestStitchExportThreadBudget(t *testing.T) {
	t.Parallel()
	const budget = 7
	cmd := StitchCommand(
		[]Segment{{Type: SegmentClip, Input: "in.mp4", Duration: time.Second, HasAudio: true}},
		[]*Transition{nil},
		"out.mp4",
		nil, nil,
		1280, 720,
		VideoCodec("libx264"),
		Preset("medium"),
		CRF(21),
		PixelFormat("yuv420p"),
		ExportThreads(budget),
	)
	args := cmd.Build()
	assertThreadBudget(t, args, "libx264", "7")
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "sliced-threads") || strings.Contains(joined, "-cpu-used") {
		t.Fatalf("unexpected thread flags: %s", joined)
	}
	if !strings.Contains(joined, "-preset medium") || !strings.Contains(joined, "-crf 21") || !strings.Contains(joined, "-pix_fmt yuv420p") {
		t.Fatalf("codec settings changed: %s", joined)
	}
}

func TestStitchExportThreadBudgetVP9(t *testing.T) {
	t.Parallel()
	opts := append(Flatten(PresetExportWebM()), ExportThreads(4))
	cmd := StitchCommandFPS(
		[]Segment{{Type: SegmentClip, Input: "in.mp4", Duration: time.Second, HasAudio: true}},
		nil,
		"out.webm",
		nil, nil,
		1280, 720, 30,
		opts...,
	)
	args := cmd.Build()
	assertThreadBudget(t, args, "libvpx-vp9", "4")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-row-mt 1") {
		t.Fatalf("vp9 should keep row-mt: %s", joined)
	}
	if !strings.Contains(joined, "-crf 24") {
		t.Fatalf("vp9 crf changed: %s", joined)
	}
	if strings.Contains(joined, "-cpu-used") || strings.Contains(joined, "sliced-threads") {
		t.Fatalf("unexpected vp9 flags: %s", joined)
	}
}

func TestCommandExportThreadsBeforeFilterComplex(t *testing.T) {
	t.Parallel()
	cmd := NewCommand("in.mp4", "out.mp4", VideoCodec("libx264"), Preset("medium"), CRF(21), ExportThreads(5))
	cmd.UseFilterComplex(nil, "[0:v]null[v]", []string{"[v]"})
	args := cmd.Build()
	assertThreadBudget(t, args, "libx264", "5")
}

func TestExportDecoderThreadsBoundEachInput(t *testing.T) {
	t.Parallel()
	cmd := NewCommand("a.mp4", "out.mp4", VideoCodec("libx264"), ExportThreads(5))
	cmd.UseFilterComplex([]string{"b.mp4", "c.mp4"}, "[0:v][1:v][2:v]concat=n=3:v=1:a=0[v]", []string{"[v]"})
	args := cmd.Build()
	decoderThreads := exportDecoderThreads(5, 3)
	inputs := 0
	for i, arg := range args {
		if arg != "-i" {
			continue
		}
		inputs++
		if i < 2 || args[i-2] != "-threads" || args[i-1] != strconv.Itoa(decoderThreads) {
			t.Fatalf("input %d is not preceded by a one-thread decoder cap: %v", inputs, args)
		}
	}
	if inputs != 3 {
		t.Fatalf("input count = %d, want 3: %v", inputs, args)
	}
	assertThreadBudget(t, args, "libx264", "5")
}

func TestExportDecoderThreadBudgetScalesWithInputs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		threads, inputs, want int
	}{
		{threads: 16, inputs: 1, want: 4},
		{threads: 7, inputs: 2, want: 3},
		{threads: 16, inputs: 17, want: 1},
		{threads: 1, inputs: 8, want: 1},
	} {
		if got := exportDecoderThreads(tc.threads, tc.inputs); got != tc.want {
			t.Errorf("exportDecoderThreads(%d, %d) = %d, want %d", tc.threads, tc.inputs, got, tc.want)
		}
	}
}

func TestExportDecoderThreadsPreserveInputOverrides(t *testing.T) {
	t.Parallel()
	args := withDecoderThreads([]string{"-i", "a.mp4", "-threads", "6", "-i", "b.mp4", "out.mp4"}, 1)
	want := []string{"-threads", "1", "-i", "a.mp4", "-threads", "6", "-i", "b.mp4", "out.mp4"}
	if !slices.Equal(args, want) {
		t.Fatalf("decoder args = %v, want %v", args, want)
	}
}

func assertThreadBudget(t *testing.T, args []string, codec, budget string) {
	t.Helper()
	fcThreads := indexArg(args, "-filter_complex_threads")
	fc := indexArg(args, "-filter_complex")
	if fcThreads < 0 || fc < 0 || fcThreads >= fc {
		t.Fatalf("want -filter_complex_threads before -filter_complex: %v", args)
	}
	if args[fcThreads+1] != budget {
		t.Fatalf("filter_complex_threads=%s want %s", args[fcThreads+1], budget)
	}
	found := false
	for i := 0; i+3 < len(args); i++ {
		if args[i] == "-c:v" && args[i+1] == codec && args[i+2] == "-threads" && args[i+3] == budget {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing -threads %s beside %s: %v", budget, codec, args)
	}
}

func indexArg(args []string, flag string) int {
	for i, a := range args {
		if a == flag {
			return i
		}
	}
	return -1
}
