package ffmpeg

import (
	"strings"
	"testing"
	"time"
)

func TestSplitAudioMixDelaysSoundWithoutChangingPictureSeek(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "a.mp4", Start: 0, Duration: 2 * time.Second, HasAudio: true},
		{
			Type: SegmentClip, Input: "b.mp4", Start: 4 * time.Second, Duration: 2 * time.Second, HasAudio: true,
			AudioSplit: true, AudioStart: 3500 * time.Millisecond, AudioDuration: 2500 * time.Millisecond, AudioAt: 1500 * time.Millisecond,
		},
	}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	joined := strings.Join(cmd.Build(), " ")
	if !strings.Contains(joined, "-ss 4.000 -t 2.000 -i b.mp4") || !strings.Contains(joined, "-ss 3.500 -t 2.500 -i b.mp4") {
		t.Fatalf("picture and sound seeks missing: %s", joined)
	}
	if !strings.Contains(joined, "anullsrc=r=48000:cl=stereo:d=1.500,aformat=sample_fmts=fltp[delay1];[delay1][a1]concat=n=2:v=0:a=1") || !strings.Contains(joined, "amix=inputs=2:duration=longest:normalize=0:dropout_transition=0") {
		t.Fatalf("timeline mix missing: %s", joined)
	}
	if strings.Contains(joined, "concat=n=2:v=1:a=1") || strings.Contains(joined, "acrossfade") {
		t.Fatalf("split edit used the linked audio concat: %s", joined)
	}
	if !strings.Contains(joined, "apad=whole_dur=") {
		t.Fatalf("pad is unbounded: %s", joined)
	}
}

func TestLinkedStitchGraphOmitsSplitMix(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "a.mp4", Duration: 2 * time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "b.mp4", Duration: 2 * time.Second, HasAudio: true},
	}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	joined := strings.Join(cmd.Build(), " ")
	if strings.Contains(joined, "[delay") || strings.Contains(joined, "adelay=") || strings.Contains(joined, "amix=inputs=2:duration=longest") {
		t.Fatalf("linked cut changed the audio graph: %s", joined)
	}
	if !strings.Contains(joined, "concat=n=2:v=1:a=1") {
		t.Fatalf("linked concat missing: %s", joined)
	}
}

func TestFrameGraphIgnoresSplitAudio(t *testing.T) {
	cmd := StitchFrameCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "a.mp4", Start: time.Second, Duration: 2 * time.Second, HasAudio: true, AudioSplit: true, AudioStart: 0, AudioDuration: time.Second, AudioAt: 0},
	}, nil, "frame.png", nil, 320, 180, 24, 100*time.Millisecond)
	joined := strings.Join(cmd.Build(), " ")
	if strings.Contains(joined, "[delay") || strings.Contains(joined, "adelay=") || strings.Contains(joined, "amix=") || strings.Contains(joined, "[a0]") {
		t.Fatalf("frame graph included audio: %s", joined)
	}
}
