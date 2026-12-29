package ffmpeg

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStitchFFConcatManifestQuotesPathsAndSpans(t *testing.T) {
	manifest := StitchFFConcatManifest([]Segment{
		{Type: SegmentClip, Input: filepath.FromSlash("C:/media/it's.mp4"), Start: 3600500 * time.Millisecond, Duration: 5 * time.Second, HasAudio: true},
		{Type: SegmentClip, Input: `/media/other.mp4`, Start: 120 * time.Second, Duration: 5 * time.Second, HasAudio: true},
	})
	want := strings.Join([]string{
		"ffconcat version 1.0",
		"",
		"file 'C:/media/it'\\''s.mp4'",
		"inpoint 3600.500",
		"outpoint 3605.500",
		"duration 5.000",
		"",
		"file '/media/other.mp4'",
		"inpoint 120.000",
		"outpoint 125.000",
		"duration 5.000",
		"",
	}, "\n")
	if manifest != want {
		t.Fatalf("manifest\n%s\nwant\n%s", manifest, want)
	}
}

func TestStitchFFConcatCommandIsOneInput(t *testing.T) {
	cmd := StitchFFConcatCommand("timeline.ffconcat", "out.mp4", 1920, 1080, nil, nil, ExportThreads(4), VideoCodec("libx264"))
	args := cmd.Build()
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-f concat -safe 0 -segment_time_metadata 1 -copyts -threads 4 -i timeline.ffconcat",
		"select=concatdec_select",
		"aselect=concatdec_select",
		"-fps_mode passthrough",
		"scale=1920:1080",
		"loudnorm=I=-14",
		"-c:v libx264 -threads 4",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "-filter_complex") || strings.Count(joined, " -i ") != 1 {
		t.Fatalf("command should be one concat input and no filter graph:\n%s", joined)
	}
}

func TestStitchFFConcatEligibleRejectsFadesAndFilters(t *testing.T) {
	plain := []Segment{
		{Type: SegmentClip, Input: "a.mp4", Duration: time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "b.mp4", Duration: time.Second, HasAudio: true},
	}
	if !StitchFFConcatEligible(plain, nil) {
		t.Fatal("plain hard cuts should use the manifest")
	}
	if StitchFFConcatEligible(plain, []*Transition{nil, {Type: "fade", Duration: 500 * time.Millisecond}}) {
		t.Fatal("a fade is not a concat-demuxer timeline")
	}
	filtered := append([]Segment(nil), plain...)
	filtered[0].VideoFilters = []string{"hflip"}
	if StitchFFConcatEligible(filtered, nil) {
		t.Fatal("per-clip filters stay on the filter graph")
	}
	titled := append(plain, Segment{Type: SegmentTitle, TitleDuration: 2 * time.Second})
	if StitchFFConcatEligible(titled, nil) {
		t.Fatal("title cards are not media files")
	}
}

func TestStitchArgvOverflowsAroundTheCommandLimit(t *testing.T) {
	short := []Segment{{Type: SegmentClip, Input: "a.mp4", Duration: time.Second, HasAudio: true}}
	if StitchArgvOverflows(short) {
		t.Fatal("one clip fits on the command line")
	}
	long := make([]Segment, 511)
	for i := range long {
		long[i] = Segment{Type: SegmentClip, Input: "/downloads/550e8400-e29b-41d4-a716-446655440000/video.mp4", Duration: time.Second, HasAudio: true}
	}
	if !StitchArgvOverflows(long) {
		t.Fatal("511 clips overflow one argv")
	}
}
