package encode

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestGroupCanonicalOverlaysPreservesImageBoundaries(t *testing.T) {
	overlays := []stitch.Overlay{
		{ID: "hidden", Kind: "rectangle", Visible: false, StartUS: 0, EndUS: 1},
		{ID: "rect", Kind: "rectangle", Visible: true, StartUS: 0, EndUS: 1, Z: 1},
		{ID: "text", Kind: "text", Visible: true, StartUS: 0, EndUS: 1, Z: 2},
		{ID: "image", Kind: "image", AssetID: "image-1", Visible: true, StartUS: 0, EndUS: 1, Z: 3},
		{ID: "arrow", Kind: "arrow", Visible: true, StartUS: 0, EndUS: 1, Z: 4},
	}
	groups := groupCanonicalOverlays(overlays)
	if len(groups) != 3 || len(groups[0]) != 2 || len(groups[1]) != 1 || len(groups[2]) != 1 {
		t.Fatalf("groups = %#v, want two vectors, image, vector", groups)
	}
	if groups[0][0].ID != "rect" || groups[0][1].ID != "text" || groups[1][0].ID != "image" || groups[2][0].ID != "arrow" {
		t.Fatalf("group order = %#v", groups)
	}
}

func TestGroupCanonicalOverlaysBatchesPictureEffects(t *testing.T) {
	overlays := []stitch.Overlay{
		{ID: "rect", Kind: "rectangle", Visible: true, StartUS: 0, EndUS: 1},
		{ID: "blur", Kind: "rectangle", Effect: "blur", Visible: true, StartUS: 0, EndUS: 1},
		{ID: "pixel", Kind: "rectangle", Effect: "pixelate", Visible: true, StartUS: 0, EndUS: 1},
		{ID: "text", Kind: "text", Visible: true, StartUS: 0, EndUS: 1},
		{ID: "hidden-effect", Kind: "rectangle", Effect: "mosaic", Visible: false, StartUS: 0, EndUS: 1},
		{ID: "empty-effect", Kind: "rectangle", Effect: "delogo", Visible: true, StartUS: 1, EndUS: 1},
	}
	groups := groupCanonicalOverlays(overlays)
	if len(groups) != 3 || len(groups[0]) != 1 || len(groups[1]) != 2 || len(groups[2]) != 1 {
		t.Fatalf("groups = %#v, want [rect], [blur, pixelate], [text]", groups)
	}
	if groups[0][0].ID != "rect" || groups[1][0].ID != "blur" || groups[1][1].ID != "pixel" || groups[2][0].ID != "text" {
		t.Fatalf("group order = %#v", groups)
	}
}

func TestCompileCanonicalOverlaysRejectsPictureEffects(t *testing.T) {
	_, err := CompileCanonicalOverlays(stitch.Document{Width: 100, Height: 100, Overlays: []stitch.Overlay{
		{ID: "blur-1", Kind: "rectangle", Effect: "blur", Visible: true, StartUS: 0, EndUS: 1, Width: 10, Height: 10},
	}})
	if err == nil || !strings.Contains(err.Error(), "blur-1") || !strings.Contains(err.Error(), "picture effects are rendered by the filter graph") {
		t.Fatalf("error = %v", err)
	}
}

func TestRegionEffectOverlayPassHasNoExtraInput(t *testing.T) {
	ctx := context.WithValue(context.Background(), overlayThreadLimitKey{}, 2)
	graph := "[0:v]boxblur=10[v]"
	args, cpuArgs := buildCanonicalOverlayPassArgs(ctx, "video.mp4", "out.mp4", "mp4", "high", graph, nil, []string{"[v]", "0:a?"}, 2, nil)
	if len(cpuArgs) != 0 {
		t.Fatalf("CPU-only command should not create fallback: %#v", cpuArgs)
	}
	joined := strings.Join(args, " ")
	inputs := 0
	for _, arg := range args {
		if arg == "-i" {
			inputs++
		}
	}
	if inputs != 1 {
		t.Fatalf("region effect pass inputs = %d, want 1: %s", inputs, joined)
	}
	for _, want := range []string{"-hide_banner", "-loglevel error", "-filter_threads 2", "-filter_complex " + graph, "-map [v]", "-map 0:a?", "-c:a copy"} {
		if !strings.Contains(joined, want) {
			t.Errorf("region effect args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "-vf ") || strings.Contains(joined, "-loop ") {
		t.Fatalf("region effect pass used a vector or image input path: %s", joined)
	}
}

func TestCanonicalOverlayLoglevelValueIsNotProgress(t *testing.T) {
	args, fallback := buildCanonicalOverlayPassArgs(context.Background(), "input.mp4", "output.mp4", "mp4", "high", "ass=filename=captions.ass", nil, nil, 1, nil)
	if len(args) == 0 {
		t.Fatal("overlay command is empty")
	}
	for _, candidate := range [][]string{args, fallback} {
		if len(candidate) == 0 {
			continue
		}
		found := false
		for i, arg := range candidate {
			if arg != "-loglevel" {
				continue
			}
			if i+1 >= len(candidate) {
				t.Fatalf("loglevel has no value: %v", candidate)
			}
			if candidate[i+1] != "error" || strings.HasPrefix(candidate[i+1], "-") {
				t.Fatalf("loglevel value = %q in %v", candidate[i+1], candidate)
			}
			found = true
		}
		if !found {
			t.Fatalf("loglevel missing: %v", candidate)
		}
	}
}

func TestCanonicalOverlayPassArgsKeepExportQualityThreadsAndFallback(t *testing.T) {
	ctx := context.WithValue(context.Background(), overlayThreadLimitKey{}, 3)
	encoder := []ffmpeg.Option{
		ffmpeg.VideoCodec("h264_nvenc"),
		ffmpeg.ExtraArgs("-preset", "p7", "-tune", "hq", "-rc", "vbr", "-cq", "16", "-b:v", "0", "-spatial-aq", "1", "-temporal-aq", "1", "-rc-lookahead", "32", "-profile:v", "high"),
	}
	args, cpuArgs := buildCanonicalOverlayPassArgs(ctx, "input.mp4", "output.mp4", "mp4", "high", "ass=filename=captions.ass", nil, nil, 3, encoder)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-filter_threads 3", "-y", "-threads 3", "-c:v h264_nvenc", "-preset p7", "-cq 16", "-c:a copy"} {
		if !strings.Contains(joined, want) {
			t.Errorf("overlay args missing %q: %s", want, joined)
		}
	}
	for _, unwanted := range []string{"-c:v libx264", "-crf ", "-preset medium"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("overlay args kept unused x264 option %q: %s", unwanted, joined)
		}
	}
	if strings.Count(joined, "-pix_fmt") != 1 {
		t.Errorf("overlay args have %d -pix_fmt, want 1: %s", strings.Count(joined, "-pix_fmt"), joined)
	}
	fallback := strings.Join(cpuArgs, " ")
	for _, want := range []string{"-c:v libx264", "-threads 3", "-crf 21", "-preset medium", "-c:a copy"} {
		if !strings.Contains(fallback, want) {
			t.Errorf("CPU fallback missing %q: %s", want, fallback)
		}
	}
	for _, unwanted := range []string{"h264_nvenc", "-cq", "-rc-lookahead", "-spatial-aq"} {
		if strings.Contains(fallback, unwanted) {
			t.Errorf("CPU fallback retained NVENC option %q: %s", unwanted, fallback)
		}
	}
}

func TestCanonicalOverlayMaxQualityDoesNotSelectNVENC(t *testing.T) {
	if got := ffmpeg.ExportVideoOptions("mp4", "nvenc", "max"); len(got) != 0 {
		t.Fatalf("max quality selected GPU options: %#v", got)
	}
	ctx := context.WithValue(context.Background(), overlayThreadLimitKey{}, 2)
	args, fallback := buildCanonicalOverlayPassArgs(ctx, "in.mp4", "out.mp4", "mp4", "max", "ass=filename=captions.ass", nil, nil, 2, nil)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "h264_nvenc") || strings.Contains(joined, "-cq") {
		t.Fatalf("max quality overlay unexpectedly selected NVENC: %s", joined)
	}
	if fallback != nil {
		t.Fatalf("CPU-only max quality command should not create fallback: %#v", fallback)
	}
}

func TestCanonicalOverlayImageArgsKeepSecondInputLoopAndDecoderBudget(t *testing.T) {
	ctx := context.WithValue(context.Background(), overlayThreadLimitKey{}, 4)
	args, cpuArgs := buildCanonicalOverlayPassArgs(ctx, "video.mp4", "out.mp4", "mp4", "high", "[1:v]format=rgba[ov];[0:v][ov]overlay[v]", []string{"image.png"}, []string{"[v]", "0:a?"}, 4, nil)
	args = loopSecondImageInput(args)
	cpuArgs = loopSecondImageInput(cpuArgs)
	for _, candidate := range [][]string{args, cpuArgs} {
		secondInput := -1
		for i, arg := range candidate {
			if arg == "-i" {
				if secondInput >= 0 {
					if i == 0 || candidate[i-1] != "1" || candidate[i-2] != "-loop" {
						t.Fatalf("second input is not looped: %v", candidate)
					}
					break
				}
				secondInput = i
			}
		}
		inputCount := 0
		for i, arg := range candidate {
			if arg != "-i" {
				continue
			}
			inputCount++
			start := 0
			if inputCount == 2 {
				start = secondInput + 1
			}
			foundThreads := false
			for j := start; j < i; j++ {
				if candidate[j] == "-threads" && j+1 < i && candidate[j+1] == "2" {
					foundThreads = true
				}
			}
			if !foundThreads {
				t.Fatalf("input %d decoder budget not applied: %v", inputCount, candidate)
			}
		}
	}
}

func TestCanceledCanonicalOverlayPassStopsBeforeStartingFFmpeg(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	args, cpuArgs := buildCanonicalOverlayPassArgs(ctx, "input.mp4", "output.mp4", "mp4", "high", "ass=filename=captions.ass", nil, nil, 1, nil)
	err := ffmpeg.RunWithEncoderRetryPath(ctx, `C:\bin\ffmpeg.exe`, args, cpuArgs, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled overlay pass error = %v, want context.Canceled", err)
	}
}

func TestCanonicalOverlayPassUsesResolvedFFmpegExecutable(t *testing.T) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	args := []string{"-threads", "1", "-filter_threads", "1", "-f", "lavfi", "-i", "color=c=black:s=16x16:r=1:d=1", "-frames:v", "1", "-f", "null", "-"}
	if err := ffmpeg.RunWithEncoderRetryPath(context.Background(), path, args, nil, nil, nil); err != nil {
		t.Fatalf("resolved ffmpeg executable failed: %v", err)
	}
}
