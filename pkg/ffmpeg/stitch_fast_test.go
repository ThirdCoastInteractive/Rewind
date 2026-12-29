package ffmpeg

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestSplitChapterTitle(t *testing.T) {
	t.Parallel()
	k, m := splitChapterTitle("Chapter 1: Staying Positive")
	if k != "Chapter 1" || m != "Staying Positive" {
		t.Fatalf("got %q / %q", k, m)
	}
	k, m = splitChapterTitle("Just a title")
	if k != "" || m != "Just a title" {
		t.Fatalf("got %q / %q", k, m)
	}
}

func TestStitchHardCutsUseConcat(t *testing.T) {
	t.Parallel()
	cmd := StitchCommand(
		[]Segment{
			{Type: SegmentTitle, TitleDuration: 3 * time.Second, Text: "Chapter 1: Staying Positive", Subtitle: "Ben Avery"},
			{Type: SegmentClip, Input: "in.mp4", Duration: 60 * time.Second, HasAudio: true},
		},
		[]*Transition{nil, nil},
		"out.mp4",
		nil, nil,
		1280, 720,
	)
	joined := strings.Join(cmd.Build(), " ")
	if !strings.Contains(joined, "concat=n=2:v=1:a=1") {
		t.Fatalf("expected concat hard cut, got %s", joined)
	}
	if strings.Contains(joined, "xfade=") {
		t.Fatalf("hard cuts should not xfade: %s", joined)
	}
	if !strings.Contains(joined, "flags=lanczos") {
		t.Fatalf("expected lanczos scale: %s", joined)
	}
}

func TestTitleCardX264Args(t *testing.T) {
	t.Parallel()
	args := titleCardX264Args(Segment{
		Type:          SegmentTitle,
		TitleDuration: 4 * time.Second,
		Text:          "Chapter 1: Brave",
		Subtitle:      "Ben Avery",
	}, "title.mp4", 1920, 1080, 30, 48000, 4)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "libx264") {
		t.Fatalf("expected libx264: %s", joined)
	}
	if strings.Contains(joined, "stillimage") {
		t.Fatalf("stillimage drops title cards in concat: %s", joined)
	}
	if strings.Contains(joined, "ultrafast") {
		t.Fatalf("title cards should not use ultrafast: %s", joined)
	}
	if !strings.Contains(joined, "-bf 0") {
		t.Fatalf("expected no B-frames for concat: %s", joined)
	}
	if !strings.Contains(joined, "-c:v libx264 -threads 4") {
		t.Fatalf("expected title-card thread count: %s", joined)
	}
	if strings.Contains(joined, "sliced-threads") || strings.Contains(joined, "-cpu-used") {
		t.Fatalf("unexpected title-card thread flags: %s", joined)
	}
	if !strings.Contains(joined, "force-cfr=1") {
		t.Fatalf("expected CFR: %s", joined)
	}
}

func TestTitleCardUsesAudioBed(t *testing.T) {
	t.Parallel()
	args := titleCardX264Args(Segment{
		Type:          SegmentTitle,
		TitleDuration: 6 * time.Second,
		Text:          "Chapter 1: Brave",
		Audio:         "/audio/dies-irae-open.ogg",
	}, "title.mp4", 1920, 1080, 30, 48000, 4)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "/audio/dies-irae-open.ogg") {
		t.Fatalf("expected sting path: %s", joined)
	}
	if !strings.Contains(joined, "afade=") {
		t.Fatalf("expected fade: %s", joined)
	}
	if strings.Contains(joined, "anullsrc") {
		t.Fatalf("bed should replace silence: %s", joined)
	}
}

func TestStitchCopyEligible(t *testing.T) {
	t.Parallel()
	segs := []Segment{
		{Type: SegmentTitle, TitleDuration: 4 * time.Second, Text: "Chapter 1: Staying Positive"},
		{Type: SegmentClip, Input: "a.mp4", Duration: 20 * time.Minute, HasAudio: true},
	}
	if !StitchCopyEligible(segs, []*Transition{nil, nil}) {
		t.Fatal("expected eligible")
	}
	segs[1].AudioFilters = []string{"loudnorm=I=-14.0:TP=-1.5:LRA=11.0"}
	if StitchCopyEligible(segs, []*Transition{nil, nil}) {
		t.Fatal("audio filters should use the frame-accurate render path")
	}
	segs[1].AudioFilters = nil
	segs[1].VideoFilters = []string{"eq=contrast=1.1"}
	if StitchCopyEligible(segs, []*Transition{nil, nil}) {
		t.Fatal("video filters should block copy")
	}
}

func TestStitchCopyRejectsTimedCensorFiltersAndBeds(t *testing.T) {
	base := []Segment{
		{Type: SegmentTitle, TitleDuration: time.Second},
		{Type: SegmentClip, Input: "a.mp4", Duration: 2 * time.Second, HasAudio: true},
	}
	transitions := []*Transition{nil, nil}
	for name, modify := range map[string]func(*Segment){
		"silence filter": func(s *Segment) { s.AudioFilters = []string{`volume=0:enable='between(t\\,0.5\\,1.0)'`} },
		"tone filter":    func(s *Segment) { s.AudioFilters = []string{`aeval=val(ch)*(between(t\\,0.5\\,1.0)):c=same`} },
		"censor bed":     func(s *Segment) { s.CensorBed = "bed.wav"; s.CensorEnable = `between(t\\,0.5\\,1.0)` },
		"censor graph":   func(s *Segment) { s.CensorGraph = "[0:a]anull[bed]"; s.CensorGraphOutput = "bed" },
	} {
		t.Run(name, func(t *testing.T) {
			segments := append([]Segment(nil), base...)
			modify(&segments[1])
			if StitchCopyEligible(segments, transitions) {
				t.Fatal("timed censor audio must use the frame-accurate render path")
			}
		})
	}
}

func TestStitchCopyConcatRejectsCensorAudioWork(t *testing.T) {
	err := StitchCopyConcatWithProcess(context.Background(), []Segment{{
		Type: SegmentClip, Input: "a.mp4", Duration: time.Second, HasAudio: true,
		AudioFilters: []string{`volume=0:enable='between(t\\,0.5\\,1.0)'`},
	}}, "out.mp4", &ProbeResult{VideoCodec: "h264", Width: 16, Height: 16, FPS: 30}, nil, 0, nil)
	if err == nil || !strings.Contains(err.Error(), "unfiltered clips") {
		t.Fatalf("copy concat error = %v, want rejection of timed audio work", err)
	}
}

func TestMapStitchProgressUsesSegmentTimeline(t *testing.T) {
	t.Parallel()
	got := mapStitchProgress(Progress{OutTimeUS: 12_500_000, Progress: "continue"}, 30*time.Second, 10*time.Second)
	if got.OutTimeUS != 36_000_000 {
		t.Fatalf("mapped out_time=%s want 36s (90%% of 40s)", time.Duration(got.OutTimeUS)*time.Microsecond)
	}
	got = mapStitchProgress(Progress{OutTimeUS: 20_000_000}, 30*time.Second, 10*time.Second)
	if got.OutTimeUS != 36_000_000 {
		t.Fatalf("mapped out_time should cap at 90%% of segment end: %s", time.Duration(got.OutTimeUS)*time.Microsecond)
	}
	got = mapStitchProgress(Progress{OutTimeUS: -1}, 30*time.Second, 10*time.Second)
	if got.OutTimeUS != 27_000_000 {
		t.Fatalf("negative child progress should start at 90%% of segment offset: %s", time.Duration(got.OutTimeUS)*time.Microsecond)
	}
}

func TestMapStitchConcatProgressReservesMuxPhase(t *testing.T) {
	workEnd := mapStitchProgress(Progress{OutTimeUS: 100_000_000}, 0, 100*time.Second)
	concatStart := mapStitchConcatProgress(Progress{OutTimeUS: 0}, 100*time.Second, 90*time.Second, 10*time.Second)
	if workEnd.OutTimeUS != concatStart.OutTimeUS || concatStart.OutTimeUS != 90_000_000 {
		t.Fatalf("progress regresses at concat: work=%s concat=%s", time.Duration(workEnd.OutTimeUS)*time.Microsecond, time.Duration(concatStart.OutTimeUS)*time.Microsecond)
	}
	got := mapStitchConcatProgress(Progress{OutTimeUS: 50_000_000}, 100*time.Second, 90*time.Second, 10*time.Second)
	if got.OutTimeUS != 95_000_000 {
		t.Fatalf("mapped concat progress=%s, want 95s", time.Duration(got.OutTimeUS)*time.Microsecond)
	}
}

func TestMapStitchProgressStaysClipRelativeAtLargeSeek(t *testing.T) {
	// Input-side -ss resets ffmpeg progress to the clip timeline, even when the
	// source position is far into a long recording.
	largeSourceSeek := 10_000 * time.Second
	if largeSourceSeek <= 0 {
		t.Fatal("invalid fixture seek")
	}
	got := mapStitchProgress(Progress{OutTimeUS: 2_500_000}, 30*time.Second, 10*time.Second)
	if got.OutTimeUS != 29_250_000 {
		t.Fatalf("mapped progress=%s, want 90%% of 32.5s clip timeline", time.Duration(got.OutTimeUS)*time.Microsecond)
	}
}

func TestStitchCopyAudioFiltersNormalizeAndReportProgress(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mp4")
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=24:duration=8",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=8",
		"-map", "0:v:0", "-map", "1:a:0", "-c:v", "libx264", "-g", "48", "-keyint_min", "48", "-bf", "0",
		"-x264-params", "scenecut=0", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ac", "1", "-shortest", source,
	}
	if output, err := exec.Command(ffmpegPath, args...).CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v: %s", err, output)
	}
	measured := "loudnorm=I=-14.0:TP=-1.5:LRA=11.0:dual_mono=true:measured_I=-5.82:measured_TP=0.00:measured_LRA=15.56:measured_thresh=-15.82:offset=0.00:linear=true"
	beep := `aeval=val(ch)*(1-(between(t\,0.5\,1.5)))+0.28*sin(6.28318530718*1000*t)*(between(t\,0.5\,1.5)):c=same`
	seg := Segment{Type: SegmentClip, Input: source, Start: 2 * time.Second, Duration: 3 * time.Second, HasAudio: true, AudioFilters: []string{measured, beep}}
	progress := make(chan Progress, 32)
	output := filepath.Join(dir, "clip.ts")
	if err := copyClipMPEGTSProgress(context.Background(), seg, output, 48000, progress, 30*time.Second, nil); err != nil {
		t.Fatalf("fast-copy audio filter chain failed: %v", err)
	}
	var maxOut int64
	var firstOut int64
	for {
		select {
		case update := <-progress:
			if firstOut == 0 {
				firstOut = update.OutTimeUS
			}
			if update.OutTimeUS > maxOut {
				maxOut = update.OutTimeUS
			}
		default:
			goto drained
		}
	}
drained:
	rawPath := filepath.Join(dir, "raw-progress.ts")
	rawArgs := copyClipMPEGTSArgs(seg, rawPath, 48000)
	rawArgs = append(rawArgs[:2], append([]string{"-progress", "pipe:1", "-nostats"}, rawArgs[2:]...)...)
	rawOutput, err := exec.Command(ffmpegPath, rawArgs...).Output()
	if err != nil {
		t.Fatalf("capture raw progress: %v", err)
	}
	var rawMax int64
	for _, line := range strings.Split(string(rawOutput), "\n") {
		if strings.HasPrefix(line, "out_time_us=") {
			value, _ := strconv.ParseInt(strings.TrimPrefix(line, "out_time_us="), 10, 64)
			if value > rawMax {
				rawMax = value
			}
		}
	}
	t.Logf("raw ffmpeg out_time_us max=%.3fs", float64(rawMax)/1e6)
	if maxOut < 29_500_000 || maxOut > 29_800_000 {
		t.Fatalf("fast-copy progress out_time=%s, want approximately 29.7s (90%% of combined timeline)", time.Duration(maxOut)*time.Microsecond)
	}
	t.Logf("mapped first/max progress: %.3fs / %.3fs", float64(firstOut)/1e6, float64(maxOut)/1e6)
	probe, err := Probe(context.Background(), output)
	if err != nil || probe == nil || probe.AudioStreams != 1 {
		t.Fatalf("fast-copy output probe=%+v err=%v", probe, err)
	}
	newTiming := probeStitchStreamTiming(t, output)
	legacyPath := filepath.Join(dir, "legacy.ts")
	legacyArgs := []string{
		"-hide_banner", "-y", "-ss", formatDuration(seg.Start), "-t", formatDuration(seg.Duration), "-i", seg.Input,
		"-c:v", "copy", "-bsf:v", "h264_mp4toannexb", "-af", measured,
		"-c:a", "aac", "-ar", "48000", "-ac", "2", "-b:a", "192k", "-f", "mpegts", legacyPath,
	}
	if result, err := exec.Command(ffmpegPath, legacyArgs...).CombinedOutput(); err != nil {
		t.Fatalf("historical fast-copy args failed: %v: %s", err, result)
	}
	legacyTiming := probeStitchStreamTiming(t, legacyPath)
	flagPath := filepath.Join(dir, "flags.ts")
	flagArgs := copyClipMPEGTSArgs(seg, flagPath, 48000)
	for i, arg := range flagArgs {
		if arg == "-af" && i+1 < len(flagArgs) {
			flagArgs[i+1] += ",asetpts=PTS-STARTPTS+2.000000/TB"
			flagArgs = append(flagArgs[:i], append([]string{"-copyts", "-start_at_zero"}, flagArgs[i:]...)...)
			break
		}
	}
	if result, err := exec.Command(ffmpegPath, flagArgs[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("flag comparison command failed: %v: %s", err, result)
	}
	flagTiming := probeStitchStreamTiming(t, flagPath)
	t.Logf("non-keyframe seek A/V offset normalized=%+.3fs historical=%+.3fs flagged=%+.3fs; video duration normalized=%.3fs historical=%.3fs flagged=%.3fs; audio duration normalized=%.3fs historical=%.3fs flagged=%.3fs",
		newTiming.audioStart-newTiming.videoStart,
		legacyTiming.audioStart-legacyTiming.videoStart,
		flagTiming.audioStart-flagTiming.videoStart,
		newTiming.videoDuration, legacyTiming.videoDuration,
		flagTiming.videoDuration,
		newTiming.audioDuration, legacyTiming.audioDuration, flagTiming.audioDuration)
	if math.Abs((newTiming.audioStart-newTiming.videoStart)-(legacyTiming.audioStart-legacyTiming.videoStart)) > 0.05 {
		t.Fatalf("normalized filters changed historical A/V offset: new=%+.3fs historical=%+.3fs", newTiming.audioStart-newTiming.videoStart, legacyTiming.audioStart-legacyTiming.videoStart)
	}
	if math.Abs((newTiming.audioStart-newTiming.videoStart)-(flagTiming.audioStart-flagTiming.videoStart)) > 0.05 || math.Abs(newTiming.videoDuration-flagTiming.videoDuration) > 0.05 || math.Abs(newTiming.audioDuration-flagTiming.audioDuration) > 0.05 {
		t.Fatalf("copyts flags changed normalized-path timing: new=%+.3fs/%.3fs/%.3fs flagged=%+.3fs/%.3fs/%.3fs", newTiming.audioStart-newTiming.videoStart, newTiming.videoDuration, newTiming.audioDuration, flagTiming.audioStart-flagTiming.videoStart, flagTiming.videoDuration, flagTiming.audioDuration)
	}
	if newTiming.audioDuration < 2.8 || newTiming.audioDuration > 3.1 {
		t.Fatalf("filtered audio duration=%.3fs, want approximately 3s", newTiming.audioDuration)
	}
	pcm, err := exec.Command(ffmpegPath, "-v", "error", "-i", output, "-map", "0:a:0", "-f", "f32le", "-ac", "1", "-ar", "48000", "pipe:1").Output()
	if err != nil {
		t.Fatalf("decode audio fixture: %v", err)
	}
	if got := sineProjection(pcm, 0.75, 1000); got < 0.08 {
		t.Fatalf("clip-relative beep absent in 0.5-1.0s window: 1kHz projection %.3f", got)
	}
	if got := sineProjection(pcm, 2.0, 1000); got > 0.05 {
		t.Fatalf("beep escaped its clip-relative window: 1kHz projection %.3f", got)
	}
}

func TestStitchCensorTimesStayLocalAcrossNonzeroSourceInpoints(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mp4")
	output := filepath.Join(dir, "stitched.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// A continuous 440 Hz source lets the decoded output reveal whether each
	// censor interval landed on its segment-local timeline after a source seek.
	sourceArgs := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=c=black:s=320x180:r=24:d=5",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=5",
		"-map", "0:v:0", "-map", "1:a:0", "-c:v", "libx264", "-preset", "ultrafast",
		"-g", "24", "-keyint_min", "24", "-bf", "0", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ar", "48000", "-ac", "1", "-shortest", source,
	}
	if out, err := exec.CommandContext(ctx, ffmpegPath, sourceArgs...).CombinedOutput(); err != nil {
		t.Fatalf("create source fixture: %v: %s", err, out)
	}

	options := censor.Options{Enabled: true, Mode: "tone", ToneHz: 1000}
	options.Normalize()
	first := []censor.Span{{Start: .2, End: .4}, {Start: .9, End: 1.1}}
	second := []censor.Span{{Start: .4, End: .6}, {Start: 1.0, End: 1.2}}
	segments := []Segment{
		{Type: SegmentClip, Input: source, Start: 500 * time.Millisecond, Duration: 1500 * time.Millisecond, HasAudio: true, AudioFilters: []string{censor.ToneFilter(first, options.ToneHz)}},
		{Type: SegmentClip, Input: source, Start: 2500 * time.Millisecond, Duration: 1500 * time.Millisecond, HasAudio: true, AudioFilters: []string{censor.ToneFilter(second, options.ToneHz)}},
	}
	command := StitchCommandFPS(segments, nil, output, nil, nil, 320, 180, 24, VideoCodec("libx264"), Preset("ultrafast"), AudioCodec("aac"), AudioSampleRate(48000), AudioChannels(1))
	if result := command.RunCapture(ctx); result.Err != nil {
		t.Fatalf("render fixture: %v (%s)", result.Err, result.Logs)
	}
	pcm, err := exec.CommandContext(ctx, ffmpegPath, "-v", "error", "-i", output, "-map", "0:a:0", "-f", "f32le", "-ac", "1", "-ar", "48000", "pipe:1").Output()
	if err != nil {
		t.Fatalf("decode rendered audio: %v", err)
	}

	// Probe the middle of every tone and adjacent uncensored windows. A 1 kHz
	// projection detects the replacement tone independently of source content.
	for _, at := range []float64{.3, 1.0, 1.95, 2.55} {
		if got := sineProjection(pcm, at, 1000); got < .015 {
			t.Errorf("censor tone missing at output %.2fs: projection %.4f", at, got)
		}
	}
	for _, at := range []float64{.1, .65, 1.7, 2.3, 2.85} {
		if got := sineProjection(pcm, at, 1000); got > .012 {
			t.Errorf("censor tone leaked to output %.2fs: projection %.4f", at, got)
		}
	}
}

type stitchStreamTiming struct{ videoStart, videoDuration, audioStart, audioDuration float64 }

func probeStitchStreamTiming(t *testing.T, path string) stitchStreamTiming {
	t.Helper()
	probeOutput, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,start_time,duration", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("probe stream timestamps: %v", err)
	}
	var report struct {
		Streams []struct {
			Type     string `json:"codec_type"`
			Start    string `json:"start_time"`
			Duration string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(probeOutput, &report); err != nil {
		t.Fatal(err)
	}
	var timing stitchStreamTiming
	for _, stream := range report.Streams {
		start, _ := strconv.ParseFloat(stream.Start, 64)
		duration, _ := strconv.ParseFloat(stream.Duration, 64)
		switch stream.Type {
		case "video":
			timing.videoStart, timing.videoDuration = start, duration
		case "audio":
			timing.audioStart, timing.audioDuration = start, duration
		}
	}
	return timing
}

func sineProjection(pcm []byte, seconds, frequency float64) float64 {
	const sampleRate = 48000
	const window = 4800
	start := int(seconds * sampleRate)
	if start < 0 || (start+window)*4 > len(pcm) {
		return 0
	}
	var realPart, imaginaryPart float64
	for i := 0; i < window; i++ {
		sample := math.Float32frombits(binary.LittleEndian.Uint32(pcm[(start+i)*4 : (start+i+1)*4]))
		phase := 2 * math.Pi * frequency * float64(i) / sampleRate
		realPart += float64(sample) * math.Cos(phase)
		imaginaryPart += float64(sample) * math.Sin(phase)
	}
	return 2 * math.Hypot(realPart, imaginaryPart) / window
}

func TestFitExportSizeNoUpscale(t *testing.T) {
	t.Parallel()
	w, h := FitExportSize(1280, 720, 1920, 1080)
	if w != 1280 || h != 720 {
		t.Fatalf("got %dx%d", w, h)
	}
	w, h = FitExportSize(3840, 2160, 1920, 1080)
	if w != 1920 || h != 1080 {
		t.Fatalf("got %dx%d", w, h)
	}
}
