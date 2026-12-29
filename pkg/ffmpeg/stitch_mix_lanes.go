package ffmpeg

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// MixLane is one extra audio or video input mixed onto the stitch.
// AudioFilters is a comma-joined ffmpeg chain in clip-local time.
// FullFrame fills the output. Otherwise X, Y, Width, and Height are output pixels.
// Opacity 1 is opaque.
type MixLane struct {
	Input        string
	SourceIn     time.Duration
	Duration     time.Duration
	At           time.Duration
	HasVideo     bool
	HasAudio     bool
	AudioFilters string
	X            float64
	Y            float64
	Width        float64
	Height       float64
	Opacity      float64
	FullFrame    bool
	// Duck sidechain-compresses this bed under the program. Nil leaves it unducked.
	Duck *MixDuck
}

// MixDuck is the ffmpeg sidechaincompress stage for one bed.
// Threshold is linear amplitude. Ratio is 10^(depth dB/20).
type MixDuck struct {
	Threshold float64
	Ratio     float64
	AttackMS  float64
	ReleaseMS float64
}

// WithMixLanes mixes extra lanes under and over the sequence.
// Audio is mixed before the export loudnorm. Video is composited before burned captions.
func WithMixLanes(lanes []MixLane) Option {
	copied := append([]MixLane(nil), lanes...)
	return OptionFunc(func(cmd *Command) {
		cmd.mixLanes = copied
	})
}

type mixLaneInput struct {
	Index int
	Lane  MixLane
}

func appendMixLaneInputs(args *[]string, next *int, lanes []MixLane, frameOnly bool) []mixLaneInput {
	var out []mixLaneInput
	for _, lane := range lanes {
		if frameOnly && !lane.HasVideo {
			continue
		}
		if !lane.HasVideo && !lane.HasAudio {
			continue
		}
		*args = append(*args,
			"-ss", formatDurationPrecise(lane.SourceIn),
			"-t", formatDurationPrecise(lane.Duration),
			"-i", lane.Input,
		)
		out = append(out, mixLaneInput{Index: *next, Lane: lane})
		*next++
	}
	return out
}

func programSeconds(durations []float64, transitions []*Transition) float64 {
	total := 0.0
	for i, duration := range durations {
		total += duration
		if i > 0 && i < len(transitions) {
			total -= transitionOverlapSeconds(transitions[i])
		}
	}
	return total
}

func mixLaneChains(prevV, prevA string, programEnd float64, inputs []mixLaneInput, width, height int, fps, scaleFlags string, frameOnly bool) (chains []string, videoLabel, audioLabel string) {
	videoLabel, audioLabel = prevV, prevA
	if len(inputs) == 0 {
		return nil, videoLabel, audioLabel
	}
	mixEnd := programEnd
	for _, input := range inputs {
		end := input.Lane.At.Seconds() + input.Lane.Duration.Seconds()
		if end > mixEnd {
			mixEnd = end
		}
	}
	if mixEnd < programEnd {
		mixEnd = programEnd
	}
	if mixEnd > programEnd+0.0005 {
		pad := mixEnd - programEnd
		chains = append(chains, fmt.Sprintf("[%s]tpad=stop_mode=clone:stop_duration=%.6f[mixbasev]", prevV, pad))
		videoLabel = "mixbasev"
		if !frameOnly {
			chains = append(chains, fmt.Sprintf("[%s]apad=pad_dur=%.6f[mixbasea]", prevA, pad))
			audioLabel = "mixbasea"
		}
	}
	videoN := 0
	type mixBed struct {
		label string
		duck  *MixDuck
	}
	var beds []mixBed
	for _, input := range inputs {
		lane := input.Lane
		if lane.HasVideo {
			label := fmt.Sprintf("mixv%d", videoN)
			out := fmt.Sprintf("mixout%d", videoN)
			videoN++
			chains = append(chains, fmt.Sprintf("[%d:v]%s[%s]", input.Index, mixVideoFilters(lane, width, height, fps, scaleFlags), label))
			chains = append(chains, fmt.Sprintf("[%s][%s]overlay=%s:eof_action=pass:enable='between(t\\,%.6f\\,%.6f)'[%s]",
				videoLabel, label, mixOverlayXY(lane), lane.At.Seconds(), lane.At.Seconds()+lane.Duration.Seconds(), out))
			videoLabel = out
		}
		if frameOnly || !lane.HasAudio {
			continue
		}
		bed := fmt.Sprintf("mixbed%d", len(beds))
		chains = append(chains, fmt.Sprintf("[%d:a]%s[%s]", input.Index, mixAudioFilters(lane, mixEnd), bed))
		beds = append(beds, mixBed{label: bed, duck: lane.Duck})
	}
	if len(beds) > 0 {
		program := audioLabel
		ducked := 0
		for _, bed := range beds {
			if bed.duck != nil {
				ducked++
			}
		}
		if ducked > 0 {
			labels := make([]string, 0, ducked+1)
			labels = append(labels, "[mixprog]")
			for i := 0; i < ducked; i++ {
				labels = append(labels, fmt.Sprintf("[mixkey%d]", i))
			}
			chains = append(chains, fmt.Sprintf("[%s]asplit=%d%s", audioLabel, ducked+1, strings.Join(labels, "")))
			program = "mixprog"
		}
		amix := []string{"[" + program + "]"}
		keyN := 0
		for _, bed := range beds {
			if bed.duck == nil {
				amix = append(amix, "["+bed.label+"]")
				continue
			}
			out := fmt.Sprintf("mixduck%d", keyN)
			duck := bed.duck
			chains = append(chains, fmt.Sprintf("[%s][mixkey%d]sidechaincompress=threshold=%.5f:ratio=%.3f:attack=%.1f:release=%.1f:makeup=1:knee=2.5:detection=rms:level_sc=1[%s]",
				bed.label, keyN, duck.Threshold, duck.Ratio, duck.AttackMS, duck.ReleaseMS, out))
			amix = append(amix, "["+out+"]")
			keyN++
		}
		chains = append(chains, fmt.Sprintf("%samix=inputs=%d:duration=longest:normalize=0:dropout_transition=0[mixa]", strings.Join(amix, ""), len(amix)))
		audioLabel = "mixa"
	}
	return chains, videoLabel, audioLabel
}

func mixVideoFilters(lane MixLane, width, height int, fps, scaleFlags string) string {
	if scaleFlags == "" {
		scaleFlags = "lanczos"
	}
	delay := lane.At.Seconds()
	filters := []string{fmt.Sprintf("setpts=PTS-STARTPTS+%.6f/TB", delay), "fps=" + fps}
	if lane.FullFrame || (lane.Width <= 0 && lane.Height <= 0) {
		filters = append(filters, fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=%s,crop=%d:%d,setsar=1", width, height, scaleFlags, width, height))
	} else {
		boxW := mixPixels(lane.Width, width)
		boxH := mixPixels(lane.Height, height)
		filters = append(filters, fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:flags=%s,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1", boxW, boxH, scaleFlags, boxW, boxH))
	}
	if lane.Opacity < 0.999 {
		filters = append(filters, fmt.Sprintf("format=yuva420p,colorchannelmixer=aa=%.4f", lane.Opacity))
	} else {
		filters = append(filters, "format=yuv420p")
	}
	return strings.Join(filters, ",")
}

func mixPixels(value float64, limit int) int {
	pixels := int(math.Round(value))
	if pixels < 2 {
		pixels = 2
	}
	if limit > 0 && pixels > limit {
		pixels = limit
	}
	return pixels
}

func mixOverlayXY(lane MixLane) string {
	if lane.FullFrame || (lane.Width <= 0 && lane.Height <= 0) {
		return "x=0:y=0"
	}
	return fmt.Sprintf("x=%.3f:y=%.3f", lane.X, lane.Y)
}

func mixAudioFilters(lane MixLane, mixEnd float64) string {
	ms := int(math.Round(lane.At.Seconds() * 1000))
	if ms < 0 {
		ms = 0
	}
	pad := mixEnd - (lane.At.Seconds() + lane.Duration.Seconds())
	if pad < 0 {
		pad = 0
	}
	filters := []string{
		fmt.Sprintf("atrim=end=%.6f", lane.Duration.Seconds()),
		"asetpts=PTS-STARTPTS",
		"aresample=48000",
		"aformat=sample_fmts=fltp:channel_layouts=stereo",
	}
	if lane.AudioFilters != "" {
		filters = append(filters, lane.AudioFilters)
	}
	filters = append(filters,
		fmt.Sprintf("adelay=%d|%d", ms, ms),
		fmt.Sprintf("apad=pad_dur=%.6f", pad),
		fmt.Sprintf("atrim=end=%.6f", mixEnd),
	)
	return strings.Join(filters, ",")
}
