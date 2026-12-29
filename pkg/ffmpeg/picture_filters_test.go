package ffmpeg

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

func TestPictureFiltersCompile(t *testing.T) {
	video, audio, err := CompileFilterStrings([]FilterSpec{
		{Type: "eq", Params: map[string]any{"brightness": 0.1, "contrast": 1.2}},
		{Type: "hue", Params: map[string]any{"h": 20.0}},
		{Type: "blur", Params: map[string]any{"sigma": 1.5}},
		{Type: "negative"},
		{Type: "vibrance", Params: map[string]any{"intensity": 0.4}},
		{Type: "grayscale"},
		{Type: "deband", Params: map[string]any{"threshold": 0.03}},
		{Type: "pixelate", Params: map[string]any{"width": 8.0}},
		{Type: "mosaic", Params: map[string]any{"width": 8.0}},
		{Type: "noise", Params: map[string]any{"alls": 12.0}},
		{Type: "ffmpeg", Params: map[string]any{"chain": "eq=gamma=1.2, volume=0.5"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantVideo := []string{
		"eq=brightness=0.1000:contrast=1.2000",
		"hue=h=20.00",
		"gblur=sigma=1.500",
		"negate",
		"vibrance=intensity=0.400",
		"hue=s=0",
		"deband=1thr=0.0300:2thr=0.0300:3thr=0.0300",
		"pixelize=w=8:h=8",
		"geq=lum='p(floor(X/(8*SW))*8*SW,floor(Y/(8*SH))*8*SH)':i=nearest",
		"noise=alls=12:allf=t+u",
		"eq=gamma=1.2",
	}
	if len(video) != len(wantVideo) {
		t.Fatalf("video filters = %#v", video)
	}
	for i := range wantVideo {
		if video[i] != wantVideo[i] {
			t.Fatalf("video[%d] = %q, want %q", i, video[i], wantVideo[i])
		}
	}
	if len(audio) != 1 || audio[0] != "volume=0.5" {
		t.Fatalf("audio filters = %#v", audio)
	}
	if _, _, err = CompileFilterStrings([]FilterSpec{{Type: "ffmpeg", Params: map[string]any{"chain": "movie=x.mp4"}}}, nil); err == nil {
		t.Fatal("movie chain was compiled")
	}
}

func TestMosaicKeepsPartialEdgeBlocks(t *testing.T) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not on PATH")
	}
	video, _, err := CompileFilterStrings([]FilterSpec{{Type: "mosaic"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=1:duration=1", "-vf", video[0], "-pix_fmt", "yuv420p", "-f", "rawvideo", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 160*90*3/2 {
		t.Fatalf("mosaic changed frame size: got %d bytes", len(out))
	}
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			if out[y*160+x] != out[y/16*16*160+x/16*16] {
				t.Fatalf("mosaic block not uniform at %d,%d", x, y)
			}
		}
	}
}

func TestDenoiseKeepsPictureStrengthWithoutNR(t *testing.T) {
	video, audio, err := CompileFilterStrings([]FilterSpec{
		{Type: "denoise", Params: map[string]any{"strength": "medium"}},
		{Type: "denoise"},
		{Type: "denoise", Params: map[string]any{"nr": 12.0}},
		{Type: "phone"},
		{Type: "deesser", Params: map[string]any{"i": 0.4}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantVideo := []string{"hqdn3d=4:3:6:4.5", "hqdn3d=2:1.5:3:2.25"}
	if len(video) != len(wantVideo) {
		t.Fatalf("video filters = %#v", video)
	}
	for i := range wantVideo {
		if video[i] != wantVideo[i] {
			t.Fatalf("video[%d] = %q, want %q", i, video[i], wantVideo[i])
		}
	}
	wantAudio := []string{"afftdn=nr=12", "highpass=f=300", "lowpass=f=3000", "deesser=i=0.4"}
	if len(audio) != len(wantAudio) {
		t.Fatalf("audio filters = %#v", audio)
	}
	for i := range wantAudio {
		if audio[i] != wantAudio[i] {
			t.Fatalf("audio[%d] = %q, want %q", i, audio[i], wantAudio[i])
		}
	}
}
