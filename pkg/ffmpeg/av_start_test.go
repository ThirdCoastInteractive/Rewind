package ffmpeg

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckAVStart(t *testing.T) {
	cases := []struct {
		name string
		json string
		ok   bool
	}{
		{"aligned", `{"streams":[{"codec_type":"video","start_time":"0.000000"},{"codec_type":"audio","start_time":"0.021333"}]}`, true},
		{"no audio", `{"streams":[{"codec_type":"video","start_time":"0.000000"}]}`, true},
		{"audio late 0.3s (N-104)", `{"streams":[{"codec_type":"video","start_time":"0.000000"},{"codec_type":"audio","start_time":"0.300000"}]}`, false},
		{"audio late 4s (N-104)", `{"streams":[{"codec_type":"video","start_time":"0.000000"},{"codec_type":"audio","start_time":"4.004000"}]}`, false},
		{"video late", `{"streams":[{"codec_type":"video","start_time":"1.000000"},{"codec_type":"audio","start_time":"0.000000"}]}`, false},
		{"N/A start", `{"streams":[{"codec_type":"video","start_time":"N/A"},{"codec_type":"audio","start_time":"0.000000"}]}`, true},
	}
	for _, c := range cases {
		s, err := parseStreamStarts([]byte(c.json))
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		err = s.CheckAVStart()
		if c.ok && err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
		}
		if !c.ok && (err == nil || !strings.Contains(err.Error(), "audio")) {
			t.Errorf("%s: want audio start error, got %v", c.name, err)
		}
	}
}

// Copy-path parts must zero mpegts mux delay. Unfiltered audio stays on
// stream copy so it keeps the keyframe preroll with the video. Filtered
// audio is re-encoded; snapClipToKeyframe moves that seek back to the
// keyframe before these args are built (N-104).
func TestCopyClipMPEGTSArgsAudioAligned(t *testing.T) {
	plain := Segment{Type: SegmentClip, Input: "/x.mp4", Start: 12 * time.Second, Duration: 30 * time.Second, HasAudio: true}
	plainArgs := strings.Join(copyClipMPEGTSArgs(plain, "/out.ts", 48000), " ")
	for _, want := range []string{"-c:a copy", "-muxdelay 0", "-muxpreload 0", "-avoid_negative_ts make_zero"} {
		if !strings.Contains(plainArgs, want) {
			t.Errorf("plain copy args missing %q: %s", want, plainArgs)
		}
	}
	if strings.Contains(plainArgs, "atrim=") {
		t.Errorf("unfiltered audio must keep the keyframe preroll: %s", plainArgs)
	}

	filtered := plain
	filtered.AudioFilters = []string{"volume=1.5"}
	filteredArgs := strings.Join(copyClipMPEGTSArgs(filtered, "/out.ts", 48000), " ")
	for _, want := range []string{"-muxdelay 0", "-muxpreload 0", "-avoid_negative_ts make_zero", "asetpts=PTS-STARTPTS", "aresample=48000"} {
		if !strings.Contains(filteredArgs, want) {
			t.Errorf("filtered copy args missing %q: %s", want, filteredArgs)
		}
	}
	if strings.Contains(filteredArgs, "-c:a copy") {
		t.Errorf("filtered audio must be re-encoded: %s", filteredArgs)
	}
}

func TestFilteredCopyStartsWithVideo(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mp4")
	fixture := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=24:duration=12",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=12",
		"-map", "0:v:0", "-map", "1:a:0",
		"-c:v", "libx264", "-g", "96", "-keyint_min", "96", "-bf", "0", "-x264-params", "scenecut=0", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ac", "2", "-shortest", source)
	if out, err := fixture.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v: %s", err, out)
	}
	for _, filters := range [][]string{nil, {"volume=1.2"}} {
		seg := Segment{Type: SegmentClip, Input: source, Start: 6 * time.Second, Duration: 3 * time.Second, HasAudio: true, AudioFilters: filters}
		outPath := filepath.Join(dir, "clip.ts")
		if err := copyClipMPEGTS(context.Background(), seg, outPath, 48000); err != nil {
			t.Fatalf("filters=%v: %v", filters, err)
		}
		starts, err := ProbeStreamStarts(context.Background(), outPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := starts.CheckAVStart(); err != nil {
			t.Fatalf("filters=%v: %v (%+v)", filters, err, starts)
		}
	}
}

// Every atrim in the re-encode filter graph must be followed by asetpts.
func TestStitchFilterGraphAudioResetsPTS(t *testing.T) {
	segs := []Segment{
		{Type: SegmentClip, Input: "/a.mp4", Start: 5 * time.Second, Duration: 10 * time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "/b.mp4", Start: 3 * time.Second, Duration: 8 * time.Second, HasAudio: false},
		{Type: SegmentClip, Input: "/c.mp4", Start: 90 * time.Second, Duration: 6 * time.Second, HasAudio: true},
	}
	args := StitchCommandFPS(segs, nil, "/out.mp4", nil, nil, 1920, 1080, 30).Build()
	var graph string
	for i, a := range args {
		if a == "-filter_complex" && i+1 < len(args) {
			graph = args[i+1]
		}
	}
	if graph == "" {
		t.Fatalf("no -filter_complex in %v", args)
	}
	for _, chain := range strings.Split(graph, ";") {
		if i := strings.Index(chain, "atrim"); i >= 0 && !strings.Contains(chain[i:], "asetpts=PTS-STARTPTS") {
			t.Errorf("atrim without asetpts=PTS-STARTPTS: %s", chain)
		}
	}
}
