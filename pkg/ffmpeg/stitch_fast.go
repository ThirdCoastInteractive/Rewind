package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// StitchCopyEligible is true when every join is a hard cut and clips have no
// filter work that requires frame-accurate re-encoding.
func StitchCopyEligible(segments []Segment, transitions []*Transition) bool {
	if len(segments) == 0 {
		return false
	}
	if !stitchHardCuts(transitions, len(segments)) {
		return false
	}
	clips := 0
	for _, s := range segments {
		switch s.Type {
		case SegmentTitle:
			if s.TitleDuration <= 0 {
				return false
			}
		case SegmentClip:
			if s.Input == "" || s.Duration <= 0 || !s.HasAudio || s.Layout != nil || len(s.Shots) > 0 || s.CensorBed != "" || s.CensorControl != "" || s.CensorGraph != "" {
				return false
			}
			if len(s.VideoFilters) > 0 || len(s.AudioFilters) > 0 {
				return false
			}
			clips++
		default:
			return false
		}
	}
	return clips >= 1
}

// StitchCopyConcat writes output by stream-copying clip ranges and encoding
// only title cards, then mpegts-concat. Falls back to error for the caller
// to use StitchCommandFPS.
func StitchCopyConcat(ctx context.Context, segments []Segment, output string, probe *ProbeResult, progress chan<- Progress, threads int) error {
	return StitchCopyConcatWithProcess(ctx, segments, output, probe, progress, threads, nil)
}

// StitchCopyConcatWithProcess reports progress from every ffmpeg subprocess and
// exposes its lifecycle so the owning job can persist the active PID and cancel it.
func StitchCopyConcatWithProcess(ctx context.Context, segments []Segment, output string, probe *ProbeResult, progress chan<- Progress, threads int, onProcess func(*Process)) error {
	if !StitchCopyEligible(segments, nil) {
		return fmt.Errorf("copy concat requires unfiltered clips and hard cuts")
	}
	if probe == nil {
		return fmt.Errorf("probe required")
	}
	if !strings.EqualFold(probe.VideoCodec, "h264") {
		return fmt.Errorf("copy concat needs h264, have %s", probe.VideoCodec)
	}
	w, h := FitExportSize(probe.Width, probe.Height, 1920, 1080)
	fps := probe.FPS
	if fps <= 0 || fps > 120 {
		fps = 30
	}
	ar := probe.AudioSampleRate
	if ar <= 0 {
		ar = 48000
	}

	dir, err := os.MkdirTemp("", "rewind-stitch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	parts := make([]string, 0, len(segments))
	var offset time.Duration
	for i, seg := range segments {
		part := filepath.Join(dir, fmt.Sprintf("p%d.ts", i))
		switch seg.Type {
		case SegmentTitle:
			if err := encodeTitleMPEGTSProgress(ctx, seg, part, w, h, fps, ar, threads, progress, offset, onProcess); err != nil {
				return err
			}
		case SegmentClip:
			if err := copyClipMPEGTSProgress(ctx, seg, part, ar, progress, offset, onProcess); err != nil {
				return err
			}
		}
		parts = append(parts, part)
		offset += seg.segDuration()
	}

	listPath := filepath.Join(dir, "list.txt")
	var b strings.Builder
	for _, p := range parts {
		fmt.Fprintf(&b, "file '%s'\n", strings.ReplaceAll(filepath.ToSlash(p), `'`, `'\''`))
	}
	if err := os.WriteFile(listPath, []byte(b.String()), 0o644); err != nil {
		return err
	}

	args := []string{
		"-hide_banner", "-y",
		"-f", "concat", "-safe", "0", "-i", listPath,
		"-c", "copy",
		"-bsf:a", "aac_adtstoasc",
		"-avoid_negative_ts", "make_zero",
		"-movflags", "+faststart",
		output,
	}
	// Reserve the final ten percent for muxing. ffmpeg reports the full
	// concatenated timeline here, so scale it into that last phase instead of
	// treating its timestamp as another clip-relative duration.
	return runStitchProgressScaled(ctx, args, progress, offset*9/10, offset, offset/10, onProcess)
}

func encodeTitleMPEGTS(ctx context.Context, seg Segment, out string, w, h int, fps float64, ar, threads int) error {
	mp4 := strings.TrimSuffix(out, filepath.Ext(out)) + ".mp4"
	if err := (&Command{rawArgs: titleCardX264Args(seg, mp4, w, h, fps, ar, threads)}).Run(ctx); err != nil {
		return err
	}
	// Remux the encoded title into mpegts so concat copy can join it with clips.
	return (&Command{rawArgs: []string{
		"-hide_banner", "-y",
		"-i", mp4,
		"-c", "copy",
		"-bsf:v", "h264_mp4toannexb",
		"-muxdelay", "0", "-muxpreload", "0",
		"-f", "mpegts",
		out,
	}}).Run(ctx)
}

func encodeTitleMPEGTSProgress(ctx context.Context, seg Segment, out string, w, h int, fps float64, ar, threads int, progress chan<- Progress, offset time.Duration, onProcess func(*Process)) error {
	mp4 := strings.TrimSuffix(out, filepath.Ext(out)) + ".mp4"
	dur := seg.TitleDuration
	if dur <= 0 {
		dur = 3 * time.Second
	}
	if err := runStitchProgress(ctx, titleCardX264Args(seg, mp4, w, h, fps, ar, threads), progress, offset, dur, onProcess); err != nil {
		return err
	}
	return runStitchProgress(ctx, []string{
		"-hide_banner", "-y", "-i", mp4, "-c", "copy", "-bsf:v", "h264_mp4toannexb",
		"-muxdelay", "0", "-muxpreload", "0", "-f", "mpegts", out,
	}, nil, offset, dur, onProcess)
}

// titleCardX264Args encodes a title card as real CFR libx264 (never stillimage /
// copy). stillimage + mpegts concat drops the card in players.
// threads > 0 adds -threads beside libx264. CRF, preset, and audio bitrate stay put.
func titleCardX264Args(seg Segment, out string, w, h int, fps float64, ar, threads int) []string {
	bg := seg.BgColor
	if bg == "" {
		bg = "black"
	}
	fg := seg.TextColor
	if fg == "" {
		fg = "white"
	}
	if fps <= 0 || fps > 120 {
		fps = 30
	}
	if ar <= 0 {
		ar = 48000
	}
	gop := int(fps + 0.5)
	if gop < 1 {
		gop = 30
	}
	dur := seg.TitleDuration.Seconds()
	if dur <= 0 {
		dur = 3
	}
	lavfi := titleCardLavfi(seg, bg, fg, w, h, fps, dur)
	args := []string{
		"-hide_banner", "-y",
		"-f", "lavfi", "-i", lavfi,
	}
	args = append(args, titleAudioInput(seg, dur, ar)...)
	args = append(args,
		"-r", fmt.Sprintf("%g", fps),
		"-fps_mode", "cfr",
		"-c:v", "libx264",
	)
	if threads > 0 {
		args = append(args, "-threads", strconv.Itoa(threads))
	}
	args = append(args,
		"-preset", "medium", "-crf", "18",
		"-pix_fmt", "yuv420p", "-profile:v", "high", "-level", "4.1",
		"-bf", "0",
		"-g", fmt.Sprintf("%d", gop),
		"-x264-params", fmt.Sprintf("keyint=%d:min-keyint=%d:scenecut=0:force-cfr=1", gop, gop),
		"-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709",
		"-af", titleAudioFilters(dur),
		"-c:a", "aac", "-ar", fmt.Sprintf("%d", ar), "-ac", "2", "-b:a", "192k",
		"-t", fmt.Sprintf("%.6f", dur),
		"-shortest",
		"-movflags", "+faststart",
		out,
	)
	return args
}

func titleAudioInput(seg Segment, dur float64, ar int) []string {
	if p := strings.TrimSpace(seg.Audio); p != "" {
		return []string{"-stream_loop", "-1", "-t", fmt.Sprintf("%.9f", dur), "-i", p}
	}
	if ar <= 0 {
		ar = 48000
	}
	if dur <= 0 {
		dur = 3
	}
	return []string{"-f", "lavfi", "-t", fmt.Sprintf("%.6f", dur), "-i", fmt.Sprintf("anullsrc=r=%d:cl=stereo", ar)}
}

func titleAudioFilters(dur float64) string {
	if dur <= 0 {
		dur = 3
	}
	fadeIn := 0.35
	fadeOut := 0.85
	if dur < 1.4 {
		fadeIn, fadeOut = 0.08, 0.18
	}
	if fadeOut > dur/2 {
		fadeOut = dur / 2
	}
	st := dur - fadeOut
	if st < 0 {
		st = 0
	}
	return fmt.Sprintf("atrim=0:%.6f,afade=t=in:st=0:d=%.3f,afade=t=out:st=%.6f:d=%.3f,aformat=sample_fmts=fltp:channel_layouts=stereo,asetpts=PTS-STARTPTS", dur, fadeIn, st, fadeOut)
}

func copyClipMPEGTS(ctx context.Context, seg Segment, out string, ar int) error {
	seg = snapClipToKeyframe(ctx, seg)
	return (&Command{rawArgs: copyClipMPEGTSArgs(seg, out, ar)}).Run(ctx)
}

func copyClipMPEGTSProgress(ctx context.Context, seg Segment, out string, ar int, progress chan<- Progress, offset time.Duration, onProcess func(*Process)) error {
	// Progress stays on the requested segment. Keyframe preroll is a short
	// extra decode, and the mapper caps timestamps at seg.Duration.
	snapped := snapClipToKeyframe(ctx, seg)
	return runStitchProgress(ctx, copyClipMPEGTSArgs(snapped, out, ar), progress, offset, seg.Duration, onProcess)
}

func copyClipMPEGTSArgs(seg Segment, out string, ar int) []string {
	// N-104: the mpegts muxer's default delay (~0.7s) leaves both streams
	// with a start_time well above zero, so YouTube opens the export silent.
	// Video copy also begins on the keyframe at or before seg.Start. Decoding
	// audio from seg.Start drops that preroll and puts the sound a GOP behind
	// the picture. Stream-copy audio when there is no filter. When there is,
	// snapClipToKeyframe has already moved Start back to that keyframe.
	args := []string{
		"-hide_banner", "-y",
		"-ss", formatDurationPrecise(seg.Start),
		"-t", formatDurationPrecise(seg.Duration),
		"-i", seg.Input,
		"-c:v", "copy",
		"-bsf:v", "h264_mp4toannexb",
	}
	if len(seg.AudioFilters) > 0 {
		if ar <= 0 {
			ar = 48000
		}
		filters := append([]string{
			"atrim=duration=" + formatDurationPrecise(seg.Duration),
			"asetpts=PTS-STARTPTS",
			"aresample=48000",
			"aformat=sample_fmts=fltp:channel_layouts=stereo",
		}, RemoveLoudnormFilters(seg.AudioFilters)...)
		args = append(args,
			"-af", strings.Join(filters, ","),
			"-c:a", "aac", "-ar", fmt.Sprintf("%d", ar), "-ac", "2", "-b:a", "192k",
		)
	} else {
		args = append(args, "-c:a", "copy")
	}
	args = append(args,
		"-avoid_negative_ts", "make_zero",
		"-muxdelay", "0", "-muxpreload", "0",
	)
	return append(args, "-f", "mpegts", out)
}

// snapClipToKeyframe extends a filtered clip back to the previous video
// keyframe. Stream copy cannot start video between keyframes; decoding audio
// from the later in-point is what opened exports silent (N-104).
func snapClipToKeyframe(ctx context.Context, seg Segment) Segment {
	if len(seg.AudioFilters) == 0 || seg.Input == "" || seg.Start <= 0 {
		return seg
	}
	kf, ok := previousVideoKeyframe(ctx, seg.Input, seg.Start)
	if !ok {
		return seg
	}
	delta := seg.Start - kf
	if delta < 20*time.Millisecond {
		return seg
	}
	seg.Start = kf
	seg.Duration += delta
	return seg
}

func previousVideoKeyframe(ctx context.Context, path string, at time.Duration) (time.Duration, bool) {
	for _, lookback := range []time.Duration{20 * time.Second, 60 * time.Second} {
		from := at - lookback
		if from < 0 {
			from = 0
		}
		// The interval end is exclusive, so a keyframe exactly at `at` is
		// only listed when the window runs past it.
		times, err := videoKeyframes(ctx, path, from, at+500*time.Millisecond)
		if err != nil || len(times) == 0 {
			continue
		}
		best, found := time.Duration(0), false
		limit := at + time.Millisecond
		for _, ts := range times {
			if ts <= limit && (!found || ts > best) {
				best, found = ts, true
			}
		}
		if found {
			return best, true
		}
	}
	return 0, false
}

func videoKeyframes(ctx context.Context, path string, from, to time.Duration) ([]time.Duration, error) {
	interval := formatDuration(from) + "%" + formatDuration(to)
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error",
		"-select_streams", "v:0", "-skip_frame", "nokey",
		"-show_entries", "frame=best_effort_timestamp_time",
		"-read_intervals", interval, "-of", "csv=p=0", path)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffprobe keyframes: %w: %s", err, stderr.String())
	}
	var out []time.Duration
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "N/A" {
			continue
		}
		secs, err := strconv.ParseFloat(line, 64)
		if err != nil {
			continue
		}
		out = append(out, time.Duration(math.Round(secs*float64(time.Second))))
	}
	return out, nil
}

func runStitchProgress(ctx context.Context, args []string, progress chan<- Progress, offset, duration time.Duration, onProcess func(*Process)) error {
	return runStitchProgressMapped(ctx, args, progress, func(update Progress) Progress {
		return mapStitchProgress(update, offset, duration)
	}, onProcess)
}

func runStitchProgressScaled(ctx context.Context, args []string, progress chan<- Progress, offset, sourceDuration, phaseDuration time.Duration, onProcess func(*Process)) error {
	return runStitchProgressMapped(ctx, args, progress, func(update Progress) Progress {
		return mapStitchConcatProgress(update, sourceDuration, offset, phaseDuration)
	}, onProcess)
}

func mapStitchConcatProgress(progress Progress, sourceDuration, offset, phaseDuration time.Duration) Progress {
	elapsed := time.Duration(progress.OutTimeUS) * time.Microsecond
	if elapsed < 0 {
		elapsed = 0
	}
	if sourceDuration > 0 {
		elapsed = time.Duration(float64(elapsed) * float64(phaseDuration) / float64(sourceDuration))
	}
	if elapsed > phaseDuration {
		elapsed = phaseDuration
	}
	progress.OutTimeUS = (offset + elapsed).Microseconds()
	return progress
}

func runStitchProgressMapped(ctx context.Context, args []string, progress chan<- Progress, mapProgress func(Progress) Progress, onProcess func(*Process)) error {
	childProgress := make(chan Progress, 16)
	proc, err := Start(ctx, withProgressArgs(args), childProgress)
	if err != nil {
		return err
	}
	if onProcess != nil {
		onProcess(proc)
		defer onProcess(nil)
	}
	consumerStopped := false
	for update := range childProgress {
		if progress == nil || consumerStopped {
			continue
		}
		select {
		case progress <- mapProgress(update):
		case <-ctx.Done():
			consumerStopped = true
		}
	}
	err = proc.Wait()
	return err
}

func mapStitchProgress(progress Progress, offset, duration time.Duration) Progress {
	t := time.Duration(progress.OutTimeUS) * time.Microsecond
	if t < 0 {
		t = 0
	}
	if duration > 0 && t > duration {
		t = duration
	}
	progress.OutTimeUS = ((offset + t) * 9 / 10).Microseconds()
	return progress
}
