package ffmpeg

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStitchDeliveryFramesBeforeScaling(t *testing.T) {
	norm := clipVideoNorm(1920, 1080, "lanczos", "30", 1.25)
	if !strings.HasPrefix(norm, "setpts=(PTS-STARTPTS)/1.250000,fps=30,scale=") || strings.Count(norm, "fps=") != 1 {
		t.Fatalf("retime, select output frames, then scale: %s", norm)
	}
}

func TestStitchDeliveryDurationAfterMastering(t *testing.T) {
	segs := []Segment{{Type: SegmentClip, Input: "teaser.mp4", Duration: 13133333 * time.Microsecond, HasAudio: true}, {Type: SegmentClip, Input: "program.mp4", Duration: 128 * time.Second, HasAudio: true}, {Type: SegmentClip, Input: "outro.mp4", Duration: 9 * time.Second, HasAudio: true}}
	for _, codec := range []string{"h264_nvenc", "libx264"} {
		args := StitchCommandFPSStrict(segs, nil, "out.mp4", nil, nil, 1920, 1080, 30, VideoCodec(codec)).Build()
		all := strings.Join(args, " ")
		master := strings.Index(all, "loudnorm=")
		if master < 0 || !strings.Contains(all[master:], ",atrim=duration=150.133333[finala]") || !strings.Contains(all, "-r:v 30 ") {
			t.Fatalf("incorrect delivery timing: %s", all)
		}
	}
}

func TestStitchNVENCHardCutDecoderBudget(t *testing.T) {
	for _, tc := range []struct{ n, threads, want int }{{4, 4, 4}, {4, 3, 3}, {6, 12, 4}, {9, 4, 2}} {
		segs := make([]Segment, tc.n)
		for i := range segs {
			segs[i] = Segment{Type: SegmentClip, Input: "main.mp4", Duration: time.Second, HasAudio: true}
		}
		args := StitchCommandFPSStrict(segs, nil, "out.mp4", nil, nil, 1920, 1080, 30, VideoCodec("h264_nvenc"), ExportThreads(tc.threads)).Build()
		inputs := 0
		for i, v := range args {
			if v != "-i" {
				continue
			}
			inputs++
			if i < 2 || args[i-2] != "-threads" || args[i-1] != strconv.Itoa(tc.want) {
				t.Fatalf("threads for %d inputs, budget %d: %v", tc.n, tc.threads, args[:i+1])
			}
		}
		if inputs != tc.n {
			t.Fatalf("got %d inputs, want %d", inputs, tc.n)
		}
	}
}
