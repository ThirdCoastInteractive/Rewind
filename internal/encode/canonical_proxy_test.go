package encode

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestProxyDimensionsPreserveAspectAndCapShortEdge(t *testing.T) {
	for _, tc := range []struct{ w, h, wantW, wantH int }{
		{1920, 1080, 640, 360}, {1080, 1920, 360, 640}, {1080, 1080, 360, 360}, {0, 1080, 0, 0},
	} {
		w, h := CanonicalProxyDimensions(tc.w, tc.h)
		if w != tc.wantW || h != tc.wantH {
			t.Errorf("CanonicalProxyDimensions(%d,%d)=(%d,%d), want (%d,%d)", tc.w, tc.h, w, h, tc.wantW, tc.wantH)
		}
	}
}

func TestRebaseCanonicalTimelineClipsNestedTimesWithoutMutatingSource(t *testing.T) {
	source := stitch.Timeline{
		DurationUS:      10_000_000,
		Captions:        []stitch.TimelineCaption{{Caption: stitch.Caption{StartUS: 1_000_000, EndUS: 5_000_000, Words: []stitch.Word{{StartUS: 500_000, EndUS: 2_000_000}, {StartUS: 4_000_000, EndUS: 6_000_000}}}}},
		CensorIntervals: []stitch.TimelineCensorInterval{{StartUS: 1_000_000, EndUS: 3_000_000}},
		Segments:        []stitch.TimelineSegment{{StartUS: 1_000_000, EndUS: 8_000_000, LayoutSpans: []stitch.TimelineLayoutSpan{{StartUS: 2_000_000, EndUS: 4_000_000}}, CameraSpans: []stitch.TimelineCameraSpan{{StartUS: 3_000_000, EndUS: 6_000_000}}}},
	}
	source.PreviewCaptions = source.Captions
	original, _ := json.Marshal(source)
	got := rebaseCanonicalTimeline(source, 2_000_000, 7_000_000)
	if got.DurationUS != 5_000_000 || len(got.Captions) != 1 || got.Captions[0].StartUS != 0 || got.Captions[0].EndUS != 3_000_000 {
		t.Fatalf("caption clip/rebase: %#v", got.Captions)
	}
	words := got.Captions[0].Words
	if !reflect.DeepEqual(got.PreviewCaptions, got.Captions) {
		t.Fatalf("preview captions diverged from timeline: %#v", got.PreviewCaptions)
	}
	if len(words) != 1 || words[0].StartUS != 2_000_000 || words[0].EndUS != 3_000_000 {
		t.Fatalf("word clip/rebase: %#v", words)
	}
	if got.Segments[0].StartUS != -1_000_000 || got.Segments[0].EndUS != 6_000_000 || got.Segments[0].LayoutSpans[0].StartUS != 0 || got.Segments[0].CameraSpans[0].EndUS != 4_000_000 {
		t.Fatalf("segment nested timing: %#v", got.Segments[0])
	}
	after, _ := json.Marshal(source)
	if !reflect.DeepEqual(original, after) {
		t.Fatal("timeline rebase mutated the source snapshot")
	}
}

func TestFFmpegProxyPipeReturnsFragmentedMP4WithoutFiles(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	tmp := t.TempDir()
	before, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=640x360:r=24", "-t", "0.25", "-an", "-c:v", "libx264", "-preset", "ultrafast", "-movflags", "+frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1"}
	data, err := runFFmpegOutput(ctx, args, nil, nil, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 12 || !strings.Contains(string(data[:min(len(data), 64)]), "ftyp") {
		t.Fatalf("invalid fragmented MP4 (%d bytes)", len(data))
	}
	after, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		var paths []string
		for _, e := range after {
			paths = append(paths, filepath.Join(tmp, e.Name()))
		}
		t.Fatalf("direct FFmpeg pipe created files: %v", paths)
	}
}
