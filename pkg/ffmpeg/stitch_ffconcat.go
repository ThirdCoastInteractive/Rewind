package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strings"
)

// StitchArgvOverflows reports that one -i and one filter chain per segment
// would pass the Windows command-line limit. An ffconcat manifest stays one -i.
func StitchArgvOverflows(segments []Segment) bool {
	n := 64
	for _, seg := range segments {
		// Seek flags, the input path, and the per-clip filter chain.
		n += len(seg.Input) + 480
	}
	return n > 28000
}

// StitchFFConcatEligible reports a hard-cut timeline of media files.
// Titles, fades, layouts, per-clip filters, speed, and censor stay on the
// filter graph, which still lists one input per clip.
func StitchFFConcatEligible(segments []Segment, transitions []*Transition) bool {
	if len(segments) == 0 || !stitchHardCuts(transitions, len(segments)) {
		return false
	}
	for _, seg := range segments {
		if seg.Type != SegmentClip || seg.Input == "" || seg.Duration <= 0 || !seg.HasAudio {
			return false
		}
		if seg.Layout != nil || len(seg.Shots) > 0 || speedActive(seg.Speed) || seg.AudioSplit {
			return false
		}
		if len(seg.VideoFilters) > 0 || len(seg.AudioFilters) > 0 {
			return false
		}
		if seg.CensorBed != "" || seg.CensorControl != "" || seg.CensorGraph != "" || len(seg.ManualSpans) > 0 {
			return false
		}
	}
	return true
}

// StitchFFConcatManifest renders an ffconcat version 1.0 timeline.
// inpoint and outpoint are source timestamps. duration is the kept span.
func StitchFFConcatManifest(segments []Segment) string {
	var b strings.Builder
	b.WriteString("ffconcat version 1.0\n")
	for _, seg := range segments {
		b.WriteByte('\n')
		fmt.Fprintf(&b, "file '%s'\n", ffconcatQuote(seg.Input))
		fmt.Fprintf(&b, "inpoint %s\n", formatDurationPrecise(seg.Start))
		fmt.Fprintf(&b, "outpoint %s\n", formatDurationPrecise(seg.Start+seg.Duration))
		fmt.Fprintf(&b, "duration %s\n", formatDurationPrecise(seg.Duration))
	}
	return b.String()
}

func ffconcatQuote(path string) string {
	path = filepath.ToSlash(path)
	return strings.ReplaceAll(path, "'", `'\''`)
}

// StitchFFConcatCommand reads a manifest with the concat demuxer.
// One process seeks, decodes, scales to the export canvas, and encodes.
// -copyts plus concatdec_select keeps each cut on the source timestamps.
func StitchFFConcatCommand(manifest, output string, width, height int, globalVideo, globalAudio []string, opts ...Option) *Command {
	scratch := &Command{}
	for _, opt := range opts {
		opt.Apply(scratch)
	}
	flags := "lanczos"
	if scratch.scaleFlags != "" {
		flags = scratch.scaleFlags
	}
	video := "select=concatdec_select"
	if width > 0 && height > 0 {
		video += fmt.Sprintf(",scale=%d:%d:flags=%s:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1",
			width, height, flags, width, height)
	}
	if len(globalVideo) > 0 {
		video += "," + strings.Join(globalVideo, ",")
	}
	audio := "aselect=concatdec_select," + strings.Join(ExportAudioFiltersFor(globalAudio, scratch.exportLoudnorm), ",")
	args := []string{
		"-hide_banner", "-y",
		"-f", "concat", "-safe", "0", "-segment_time_metadata", "1", "-copyts",
		"-i", manifest,
		"-vf", video,
		"-af", audio,
		"-fps_mode", "passthrough",
	}
	args = append(args, withCodecThreads(scratch.postInput, scratch.exportThreads)...)
	if ext := strings.ToLower(filepath.Ext(output)); ext == ".mp4" || ext == ".mov" {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, output)
	return &Command{rawArgs: args, exportThreads: scratch.exportThreads}
}
