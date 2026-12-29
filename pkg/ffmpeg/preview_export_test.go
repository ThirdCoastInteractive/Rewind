package ffmpeg

import (
	"strings"
	"testing"
	"time"
)

func TestPreviewCanvasSizeFits480p(t *testing.T) {
	t.Parallel()
	cases := []struct{ w, h, wantW, wantH int }{
		{1920, 1080, 854, 480},
		{1080, 1920, 480, 854},
		{1280, 720, 854, 480},
		{640, 360, 640, 360},
		{1000, 1000, 480, 480},
		{320, 180, 320, 180},
		{0, 1080, 0, 1080},
	}
	for _, tc := range cases {
		gotW, gotH := PreviewCanvasSize(tc.w, tc.h)
		if gotW != tc.wantW || gotH != tc.wantH {
			t.Errorf("PreviewCanvasSize(%d,%d) = %dx%d, want %dx%d", tc.w, tc.h, gotW, gotH, tc.wantW, tc.wantH)
		}
	}
}

func TestPreviewExportPresetIsFasterThanHigh(t *testing.T) {
	t.Parallel()
	w, h := PreviewCanvasSize(1920, 1080)
	video, audio, ext := ExportPresetForFormat("mp4", "preview")
	if ext != ".mp4" {
		t.Fatalf("extension = %s", ext)
	}
	cmd := StitchCommand([]Segment{{Type: SegmentClip, Input: "in.mp4", Duration: time.Second, HasAudio: true}}, nil, "out.mp4", nil, nil, w, h, append(video, audio...)...)
	joined := strings.Join(cmd.Build(), " ")
	for _, want := range []string{"scale=854:480", "flags=fast_bilinear", "-preset ultrafast", "-crf 30", "-b:a 96k"} {
		if !strings.Contains(joined, want) {
			t.Errorf("preview command missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "lanczos") || strings.Contains(joined, "-preset medium") {
		t.Fatalf("preview command kept a slow export setting: %s", joined)
	}

	highVideo, highAudio, _ := ExportPresetForFormat("mp4", "high")
	high := strings.Join(StitchCommand([]Segment{{Type: SegmentClip, Input: "in.mp4", Duration: time.Second, HasAudio: true}}, nil, "out.mp4", nil, nil, 1920, 1080, append(highVideo, highAudio...)...).Build(), " ")
	if !strings.Contains(high, "flags=lanczos+accurate_rnd") || !strings.Contains(high, "-preset medium") || !strings.Contains(high, "-crf 21") {
		t.Fatalf("high export changed: %s", high)
	}
	if strings.Contains(high, "fast_bilinear") {
		t.Fatalf("high export used the preview scaler: %s", high)
	}
}

func TestPreviewLayoutUsesFastScaler(t *testing.T) {
	t.Parallel()
	video, _, _ := ExportPresetForFormat("mp4", "preview")
	layout := &Layout{Mode: "single_speaker", Crops: []LayoutCrop{{X: .1, Y: .2, Width: .4, Height: .6}}}
	joined := strings.Join(StitchCommandFPS([]Segment{{Type: SegmentClip, Input: "in.mp4", Duration: time.Second, HasAudio: true, Layout: layout}}, nil, "out.mp4", nil, nil, 480, 854, 30, video...).Build(), " ")
	if !strings.Contains(joined, "flags=fast_bilinear") {
		t.Fatalf("preview layout missing fast scaler: %s", joined)
	}
	if strings.Contains(joined, "flags=lanczos") {
		t.Fatalf("preview layout kept lanczos: %s", joined)
	}
}

func TestPreviewWebMUsesRealtimeDeadline(t *testing.T) {
	t.Parallel()
	video, audio, ext := ExportPresetForFormat("webm", "preview")
	if ext != ".webm" {
		t.Fatalf("extension = %s", ext)
	}
	joined := strings.Join(StitchCommand([]Segment{{Type: SegmentClip, Input: "in.mp4", Duration: time.Second, HasAudio: true}}, nil, "out.webm", nil, nil, 854, 480, append(video, audio...)...).Build(), " ")
	for _, want := range []string{"libvpx-vp9", "-deadline realtime", "-cpu-used 8", "flags=fast_bilinear"} {
		if !strings.Contains(joined, want) {
			t.Errorf("webm preview missing %q: %s", want, joined)
		}
	}
}

func TestPreviewNVENCFallbackKeepsUltrafast(t *testing.T) {
	t.Parallel()
	input := []string{"-c:v", "libx264", "-crf", "30", "-preset", "ultrafast", "-c:v", "h264_nvenc", "-preset", "p1", "-rc", "vbr", "-cq", "32", "-b:v", "0", "out.mp4"}
	got := strings.Join(CPURetryArgs(input), " ")
	for _, want := range []string{"-c:v libx264", "-preset ultrafast", "-crf 30"} {
		if !strings.Contains(got, want) {
			t.Errorf("fallback missing %q: %s", want, got)
		}
	}
	for _, unwanted := range []string{"h264_nvenc", "-preset p1", "-cq", "-rc "} {
		if strings.Contains(got, unwanted) {
			t.Errorf("fallback kept %q: %s", unwanted, got)
		}
	}
}
