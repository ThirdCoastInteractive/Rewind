package ffmpeg

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/scratch"
)

// Keep full-resolution source decoders and their frame buffers bounded. The
// number of batches is unrestricted. The manifest references job-local names.
const stitchBatchSize = 16

// RunStitchExport uses the regular composition graph inside each lossless
// batch. Captions, mix lanes, the master audio pass and delivery codecs are
// applied once on the assembled program.
func RunStitchExport(ctx context.Context, segments []Segment, transitions []*Transition, output string, video, audio []string, w, h int, fps float64, strict bool, onStart func(*Process) error, progress func(Progress), opts ...Option) error {
	if len(segments) == 0 || fps <= 0 {
		return fmt.Errorf("stitch needs segments and a positive frame rate")
	}
	build := StitchCommandFPS
	if strict {
		build = StitchCommandFPSStrict
	}
	run := func(cmd *Command, report func(Progress)) error {
		args, removeTransitions, err := spillStitchTransitions(ctx, cmd.Build(), filepath.Dir(output), onStart)
		if err != nil {
			return err
		}
		defer removeTransitions()
		args, cleanup, err := packStitchInputs(ctx, args, filepath.Dir(output), onStart)
		if err != nil {
			return err
		}
		defer cleanup()
		args, cpuArgs := ResolveEncoderArgs(args)
		return RunWithEncoderRetry(ctx, args, cpuArgs, onStart, report)
	}
	// Canonical hard cuts can be composed independently. Leave each overlap
	// on the final graph so fractional-frame transitions use one program clock.
	hardCuts := stitchHardCuts(transitions, len(segments))
	batchable := hardCuts || strict
	for _, segment := range segments {
		if segment.AudioSplit && segment.AudioDuration > 0 {
			batchable = false
			break
		}
	}
	if len(segments) <= stitchBatchSize || !batchable {
		return run(build(segments, transitions, output, video, audio, w, h, fps, opts...), progress)
	}
	dir, err := os.MkdirTemp(filepath.Dir(output), ".stitch-parts-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	defer scratch.KeepAlive(dir)()
	settings := &Command{}
	for _, opt := range opts {
		opt.Apply(settings)
	}
	partOpts := []Option{VideoCodec("libx264"), Preset("ultrafast"), CRF(0), AudioCodec("pcm_f32le"), ExportThreads(settings.exportThreads), OptionFunc(func(cmd *Command) {
		cmd.skipMasterLoudnorm = true
		cmd.scaleFlags = settings.scaleFlags
	})}
	total := stitchBatchDuration(segments, fps)
	var elapsed time.Duration
	var list strings.Builder
	var parts []Segment
	var joins []*Transition
	list.WriteString("ffconcat version 1.0\n")
	atTransition := func(i int) bool {
		return i > 0 && i < len(transitions) && transitionOverlapSeconds(transitions[i]) > 0
	}
	for first := 0; first < len(segments); {
		// Keep both original sides of a crossfade, including their native
		// pixel format and audio packet boundaries, on the finishing graph.
		if atTransition(first) || atTransition(first+1) {
			parts = append(parts, segments[first])
			var join *Transition
			if first < len(transitions) {
				join = transitions[first]
			}
			joins = append(joins, join)
			elapsed += stitchBatchDuration(segments[first:first+1], fps)
			first++
			continue
		}
		end := min(first+stitchBatchSize, len(segments))
		for i := first + 1; i < end; i++ {
			if atTransition(i) || atTransition(i+1) {
				end = i
				break
			}
		}
		group := segments[first:end]
		dur := stitchBatchDuration(group, fps)
		path := filepath.Join(dir, fmt.Sprintf("part-%d.nut", first))
		var leading []*Transition
		if first == 0 && len(transitions) > 0 {
			leading = transitions[:1]
		}
		cmd := build(group, leading, path, nil, nil, w, h, fps, partOpts...)
		err := run(cmd, func(p Progress) {
			if progress != nil {
				p.OutTimeUS = min(total.Microseconds(), elapsed.Microseconds()+p.OutTimeUS) / 2
				progress(p)
			}
		})
		if err != nil {
			return fmt.Errorf("stitch batch %d-%d: %w", first+1, end, err)
		}
		elapsed += dur
		fmt.Fprintf(&list, "file %s\nduration %s\n", filepath.Base(path), formatDurationPrecise(dur))
		parts = append(parts, Segment{Type: SegmentClip, Input: path, Duration: dur, HasAudio: true})
		joins = append(joins, nil)
		first = end
	}
	if hardCuts {
		manifest := filepath.Join(dir, "timeline.ffconcat")
		if err := os.WriteFile(manifest, []byte(list.String()), 0600); err != nil {
			return err
		}
		// The concat demuxer resolves relative paths with URL separators.
		parts = []Segment{{Type: SegmentClip, Input: filepath.ToSlash(manifest), Duration: total, HasAudio: true}}
		joins = nil
	}
	if !stitchHasAudio(segments) {
		opts = append(opts, OptionFunc(func(cmd *Command) { cmd.skipMasterLoudnorm = true }))
	}
	return run(build(parts, joins, output, video, audio, w, h, fps, opts...), func(p Progress) {
		if progress != nil {
			p.OutTimeUS = (total.Microseconds() + p.OutTimeUS) / 2
			progress(p)
		}
	})
}

func stitchBatchDuration(segments []Segment, fps float64) time.Duration {
	var frames int
	for _, seg := range segments {
		frames += stitchFrames(seg.segDuration(), fps)
	}
	return time.Duration(math.Round(float64(frames) / fps * float64(time.Second)))
}
