package ffmpeg

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/utils/crops"
)

// SegmentType discriminates clip vs generated title card segments.
type SegmentType string

const (
	// SegmentClip indicates a segment sourced from an existing video file.
	SegmentClip SegmentType = "clip"
	// SegmentTitle indicates a generated title card with text over a solid background.
	SegmentTitle SegmentType = "title"
)

// Segment describes one element in a stitch sequence.
type Segment struct {
	Type SegmentType

	// --- Clip fields (Type == "clip") ---
	Input    string        // absolute path to source video file
	Start    time.Duration // clip start offset in source video
	Duration time.Duration // output duration
	// Speed is the playback rate. Zero and one keep today's source trim.
	// Any other rate reads Duration*Speed of source, then retimes that read
	// so the output is still Duration.
	Speed        float64
	HasAudio     bool     // false when source has no audio stream
	VideoFilters []string // per-segment video filter strings
	AudioFilters []string // per-segment audio filter strings
	// CensorBed is a prebuilt replacement WAV in segment-local time.
	// CensorEnable ducks the source while that bed plays.
	CensorBed    string
	CensorEnable string
	// CensorControl contains the prepared source-gain and tone channels.
	CensorControl string
	// CensorGraph is an in-memory amovie/concat graph for bounded previews.
	// CensorGraphOutput is its unique audio label.
	CensorGraph       string
	CensorGraphOutput string
	Layout            *Layout // optional portrait teaser composition
	// Multicam: input-relative shots (0 = this segment's -ss) + crop definitions.
	// When Shots is nonempty, multicam wins over Layout.
	Crops crops.CropArray
	Shots crops.ShotList

	// --- Title card fields (Type == "title") ---
	TitleDuration time.Duration // card display duration
	BgColor       string        // background hex color, e.g. "#000000"
	Text          string        // main title text
	Subtitle      string        // optional second line (empty = omit)
	TextColor     string        // hex color for text, e.g. "#ffffff"
	Font          string        // optional installed family; empty uses gothic/Tomorrow
	FontSize      int           // base font size in points
	Position      string        // "center", "top-center", "bottom-center"
	Audio         string        // optional music-bed path for intro/outro cards

	// AudioSplit plays Sound from AudioStart for AudioDuration.
	// AudioAt is where that sound begins on the output timeline.
	// The picture input stays on Start and Duration.
	AudioSplit    bool
	AudioStart    time.Duration
	AudioDuration time.Duration
	AudioAt       time.Duration
	// ManualSpans are hand-placed bleeps in this segment's audio time.
	// Clip mode merges them into the censor bed. Tone and silence are filters.
	ManualSpans []censor.Span
}

// LayoutKeyframe changes split and crops at At, in seconds from this segment's -ss.
type LayoutKeyframe struct {
	At    float64
	Split string
	Crops []LayoutCrop
}

// Layout describes a portrait composition without importing the editor model.
// Split is "", "50/50", or "60/40". Fit is "", "cover", or "contain".
// Keyframes are expanded by SplitLayout before the filter graph is built.
type Layout struct {
	Mode      string
	Split     string
	Fit       string
	Crops     []LayoutCrop
	Keyframes []LayoutKeyframe
}

// LayoutSpan is one static composition over a segment-relative range.
type LayoutSpan struct {
	At       float64
	Duration float64
	Layout   Layout
}

// SplitLayout divides durationSec at keyframe times. At is segment-relative.
// A keyframe at 0 replaces the opening layout. Keyframes before 0 or at or past
// the duration are dropped. The returned layouts have no keyframes.
// censorDuck turns a censor enable string into audio filters.
// A raw between() expression is wrapped once. A chunked volume chain is used as-is,
// because wrapping it again makes ffmpeg parse the chain as one expression.
func censorDuck(enable string) string {
	enable = strings.TrimSpace(enable)
	if strings.HasPrefix(enable, "volume=") || strings.HasPrefix(enable, "asetnsamples=") {
		return enable
	}
	return "volume=0:enable='" + enable + "'"
}

func SplitLayout(layout *Layout, durationSec float64) []LayoutSpan {
	if layout == nil || durationSec <= 0 {
		return nil
	}
	base := *layout
	base.Keyframes = nil
	base.Crops = append([]LayoutCrop(nil), layout.Crops...)
	if len(layout.Keyframes) == 0 {
		return []LayoutSpan{{At: 0, Duration: durationSec, Layout: base}}
	}
	cursor := 0.0
	current := base
	spans := make([]LayoutSpan, 0, len(layout.Keyframes)+1)
	for _, key := range layout.Keyframes {
		if key.At < cursor || key.At >= durationSec {
			continue
		}
		if key.At > cursor {
			spans = append(spans, LayoutSpan{At: cursor, Duration: key.At - cursor, Layout: current})
		}
		current = base
		if key.Split != "" {
			current.Split = key.Split
		}
		current.Crops = append([]LayoutCrop(nil), key.Crops...)
		cursor = key.At
	}
	if cursor < durationSec {
		spans = append(spans, LayoutSpan{At: cursor, Duration: durationSec - cursor, Layout: current})
	}
	if len(spans) == 0 {
		return []LayoutSpan{{At: 0, Duration: durationSec, Layout: base}}
	}
	return spans
}

// LayoutCrop is a normalized top-left crop rectangle in source coordinates.
type LayoutCrop struct {
	X, Y, Width, Height float64
}

func (s Segment) segDuration() time.Duration {
	if s.Type == SegmentTitle {
		return s.TitleDuration
	}
	return s.Duration
}

// Transition describes the transition INTO a segment from the previous one.
// nil means hard cut.
// Duration is the overlap the graph consumes. It is zero for a leading
// fade-in, which uses In and does not overlap a previous segment.
// Out and In are the fade_black halves. Equal halves use xfade fadeblack
// with duration Out+In, so each visual half lasts the full requested length.
// Unequal halves are built as a fade-out, black, then a fade-in.
// A legacy fade_black leaves Out and In unset and keeps xfade duration at Duration.
type Transition struct {
	Type     string        // xfade transition name: "fade", "dissolve", "fade_black", etc.
	Duration time.Duration // overlap the graph consumes
	Out      time.Duration // fade_black fade-out
	In       time.Duration // fade_black fade-in, or leading fade-in length
}

// CompileFilterStrings converts a FilterSpec slice into raw ffmpeg video and
// audio filter strings. These are used by the stitch builder to embed per-segment
// filters inline in the filter_complex chain.
func CompileFilterStrings(specs []FilterSpec, clipCrops crops.CropArray) (video, audio []string, err error) {
	opts, err := CompileFilters(specs, clipCrops)
	if err != nil {
		return nil, nil, err
	}
	// Run options against a scratch Command to collect the filter strings.
	scratch := &Command{}
	for _, opt := range opts {
		opt.Apply(scratch)
	}
	return scratch.VideoFilterStrings(), scratch.AudioFilterStrings(), nil
}

// StitchCommand builds a single ffmpeg command that concatenates multiple
// segments with optional xfade transitions using filter_complex.
//
// transitions must have the same length as segments. transitions[0] is a
// fade-in from black when In or Duration is set; it does not overlap and it
// does not use xfade. A later nil entry or zero Duration is a hard cut.
//
// opts are applied after the filter_complex (e.g. codec presets).
func StitchCommand(
	segments []Segment,
	transitions []*Transition,
	output string,
	globalVideoFilters, globalAudioFilters []string,
	outputWidth, outputHeight int,
	opts ...Option,
) *Command {
	return stitchCommandFPS(segments, transitions, output, globalVideoFilters, globalAudioFilters, outputWidth, outputHeight, 30, false, nil, opts...)
}

// StitchCommandFPS is StitchCommand with an explicit output frame rate.
// fps <= 0 defaults to 30. Hard cuts concat; timed transitions still xfade.
func StitchCommandFPS(
	segments []Segment,
	transitions []*Transition,
	output string,
	globalVideoFilters, globalAudioFilters []string,
	outputWidth, outputHeight int,
	outputFPS float64,
	opts ...Option,
) *Command {
	return stitchCommandFPS(segments, transitions, output, globalVideoFilters, globalAudioFilters, outputWidth, outputHeight, outputFPS, false, nil, opts...)
}

// StitchCommandFPSStrict preserves hard cuts after an explicit transition.
func StitchCommandFPSStrict(segments []Segment, transitions []*Transition, output string, globalVideoFilters, globalAudioFilters []string, outputWidth, outputHeight int, outputFPS float64, opts ...Option) *Command {
	return stitchCommandFPS(segments, transitions, output, globalVideoFilters, globalAudioFilters, outputWidth, outputHeight, outputFPS, true, nil, opts...)
}

// StitchFrameCommandFPSStrict renders one PNG from the composed video graph.
// frameAt is relative to the beginning of the supplied segment sequence.
func StitchFrameCommandFPSStrict(segments []Segment, transitions []*Transition, output string, globalVideoFilters []string, outputWidth, outputHeight int, outputFPS float64, frameAt time.Duration, opts ...Option) *Command {
	return stitchCommandFPS(segments, transitions, output, globalVideoFilters, nil, outputWidth, outputHeight, outputFPS, true, &frameAt, opts...)
}

func stitchCommandFPS(
	segments []Segment,
	transitions []*Transition,
	output string,
	globalVideoFilters, globalAudioFilters []string,
	outputWidth, outputHeight int,
	outputFPS float64,
	strictCuts bool,
	frameAt *time.Duration,
	opts ...Option,
) *Command {
	args := []string{"-hide_banner", "-y"}
	frameOnly := frameAt != nil

	if outputWidth <= 0 {
		outputWidth = 1920
	}
	if outputHeight <= 0 {
		outputHeight = 1080
	}
	if outputFPS <= 0 {
		outputFPS = 30
	}

	scratch := &Command{}
	for _, opt := range opts {
		opt.Apply(scratch)
	}
	scaleFlags := "lanczos"
	accurateScaleFlags := "lanczos+accurate_rnd"
	if scratch.scaleFlags != "" {
		scaleFlags = scratch.scaleFlags
		accurateScaleFlags = scratch.scaleFlags
	}

	// ------------------------------------------------------------------ //
	// 1. Build input list
	// ------------------------------------------------------------------ //
	// segVideoIdx[i] = ffmpeg input index for segment i's video stream.
	// segAudioIdx[i] = ffmpeg input index for segment i's audio stream
	// (only differs from segVideoIdx for title cards which need 2 inputs).
	segVideoIdx := make([]int, len(segments))
	segAudioIdx := make([]int, len(segments))
	bedIdx := make([]int, len(segments))
	for i := range bedIdx {
		bedIdx[i] = -1
	}
	nextIdx := 0

	for i, seg := range segments {
		segVideoIdx[i] = nextIdx
		if seg.Type == SegmentTitle {
			if !frameOnly {
				segAudioIdx[i] = nextIdx + 1
			}

			bgColor := seg.BgColor
			if bgColor == "" {
				bgColor = "black"
			}
			textColor := seg.TextColor
			if textColor == "" {
				textColor = "white"
			}
			dur := seg.TitleDuration.Seconds()
			lavfi := titleCardLavfi(seg, bgColor, textColor, outputWidth, outputHeight, outputFPS, dur)

			args = append(args, "-f", "lavfi", "-i", lavfi)
			if frameOnly {
				nextIdx++
			} else {
				args = append(args, titleAudioInput(seg, dur, 48000)...)
				nextIdx += 2
			}
		} else {
			audioSplitInput := !frameOnly && seg.HasAudio && seg.AudioSplit && seg.AudioDuration > 0
			readDur := formatDurationPrecise(seg.readDuration())
			if frameOnly {
				args = append(args, "-ss", formatDurationPrecise(seg.Start), "-t", readDur, "-i", seg.Input)
				nextIdx++
			} else if audioSplitInput {
				args = append(args,
					"-ss", formatDurationPrecise(seg.Start),
					"-t", readDur,
					"-i", seg.Input,
				)
				nextIdx++
				segAudioIdx[i] = nextIdx
				args = append(args,
					"-ss", formatDurationPrecise(seg.AudioStart),
					"-t", formatDurationPrecise(seg.AudioDuration),
					"-i", seg.Input,
				)
				nextIdx++
			} else if seg.HasAudio {
				segAudioIdx[i] = nextIdx
				args = append(args,
					"-ss", formatDurationPrecise(seg.Start),
					"-t", readDur,
					"-i", seg.Input,
				)
				nextIdx++
			} else {
				segAudioIdx[i] = nextIdx + 1
				args = append(args,
					"-ss", formatDurationPrecise(seg.Start),
					"-t", readDur,
					"-i", seg.Input,
				)
				args = append(args, "-f", "lavfi", "-t", formatDurationPrecise(max(seg.Duration, seg.AudioDuration)), "-i", "anullsrc=r=48000:cl=stereo")
				nextIdx += 2
			}
			if !frameOnly && (seg.CensorBed != "" || seg.CensorControl != "") {
				bedIdx[i] = nextIdx
				bed := seg.CensorBed
				if seg.CensorControl != "" {
					bed = seg.CensorControl
				}
				args = append(args, "-i", bed)
				nextIdx++
			}
		}
	}
	laneInputs := appendMixLaneInputs(&args, &nextIdx, scratch.mixLanes, frameOnly)

	// ------------------------------------------------------------------ //
	// 2. Build filter_complex
	// ------------------------------------------------------------------ //
	var chains []string

	// Normalization filters to ensure all segments have matching properties
	// for xfade compatibility (resolution, fps, pixel format, SAR).
	// setpts/asetpts reset PTS to 0 — critical for xfade offset accuracy.
	fpsExpr := fmt.Sprintf("%g", outputFPS)
	audioNorm := "aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo"
	leadingFade := 0.0
	if len(transitions) > 0 {
		leadingFade = leadingFadeSeconds(transitions[0])
	}

	// Pre-compute quantized (frame-accurate) durations for each segment.
	// xfade offsets and the audio trim use this duration. The fps filter does
	// not: it keeps a frame that merely starts inside the cut, so the picture
	// is often one frame longer than the audio. videoDurationLock forces the
	// same count before concat, or those extra frames walk the picture behind
	// the sound.
	qDurs := make([]float64, len(segments))
	qFrames := make([]int, len(segments))
	for i, seg := range segments {
		qFrames[i] = stitchFrames(seg.segDuration(), outputFPS)
		qDurs[i] = float64(qFrames[i]) / outputFPS
	}
	audioSplitMix := false
	if !frameOnly {
		for _, seg := range segments {
			if seg.AudioSplit && seg.AudioDuration > 0 {
				audioSplitMix = true
				break
			}
		}
	}

	// Per-segment filter chains → [vN] and [aN]
	for i, seg := range segments {
		vidIdx := segVideoIdx[i]
		audIdx := segAudioIdx[i]
		extra := append([]string(nil), seg.VideoFilters...)
		if i == 0 && leadingFade > 0 {
			extra = append(extra, fmt.Sprintf("fade=t=in:st=0:d=%.6f", leadingFade))
		}

		if seg.Type == SegmentTitle {
			titleVideo := []string{fmt.Sprintf("fps=%s", fpsExpr), "format=yuv420p", "setsar=1"}
			titleVideo = append(titleVideo, extra...)
			chains = append(chains, fmt.Sprintf("[%d:v]%s[v%d]", vidIdx, strings.Join(titleVideo, ","), i))
			if !frameOnly {
				titleFilters := titleAudioFilters(qDurs[i])
				if len(seg.AudioFilters) > 0 {
					titleFilters += "," + strings.Join(RemoveLoudnormFilters(seg.AudioFilters), ",")
				}
				if i == 0 && leadingFade > 0 {
					titleFilters += fmt.Sprintf(",afade=t=in:st=0:d=%.6f", leadingFade)
				}
				chains = append(chains, fmt.Sprintf("[%d:a]%s[a%d]", audIdx, titleFilters, i))
			}
		} else {
			// Build video chain: multicam camera switches win over teaser layout,
			// then full-frame normalize. Per-segment filters, including the look,
			// apply to this segment only, before concat or xfade.
			if mc := multicamChains(seg.Shots, seg.Crops, vidIdx, i, outputWidth, outputHeight, fpsExpr, outputFPS, seg.Speed, extra, scaleFlags); len(mc) > 0 {
				chains = append(chains, mc...)
			} else if seg.Layout != nil {
				chains = append(chains, layoutChains(seg.Layout, vidIdx, i, outputWidth, outputHeight, fpsExpr, extra, scaleFlags)...)
			} else {
				vFilters := []string{clipVideoNorm(outputWidth, outputHeight, accurateScaleFlags, fpsExpr, seg.Speed)}
				vFilters = append(vFilters, extra...)
				chains = append(chains,
					fmt.Sprintf("[%d:v]%s[v%d]", vidIdx, strings.Join(vFilters, ","), i),
				)
			}
			if !frameOnly {
				// Build audio chain: atrim to quantized video duration + normalize + per-segment filters.
				// The atrim ensures audio duration matches the fps-quantized video duration.
				// A split edit atrim's the separate sound range instead. The timeline mix places it.
				// Multicam keeps continuous source audio (no acrossfade) — same as non-multicam stitch.
				// Speed reads the longer or shorter source, then atempo returns it to the output length.
				trimEnd := qDurs[i]
				speedAudio := speedActive(seg.Speed) && !(seg.AudioSplit && seg.AudioDuration > 0) && seg.Layout == nil
				if seg.AudioSplit && seg.AudioDuration > 0 {
					trimEnd = seg.AudioDuration.Seconds()
				} else if speedAudio {
					trimEnd = qDurs[i] * seg.Speed
				}
				aFilters := []string{
					fmt.Sprintf("atrim=end=%.9f", trimEnd),
					"asetpts=PTS-STARTPTS",
				}
				if speedAudio {
					if tempo := playbackAtempo(seg.Speed); tempo != "" {
						aFilters = append(aFilters, tempo)
					}
				}
				aFilters = append(aFilters, audioNorm)
				aFilters = append(aFilters, RemoveLoudnormFilters(seg.AudioFilters)...)
				if i == 0 && leadingFade > 0 {
					aFilters = append(aFilters, fmt.Sprintf("afade=t=in:st=0:d=%.6f", leadingFade))
				}
				if seg.CensorControl != "" && bedIdx[i] >= 0 {
					toneFade := ""
					if i == 0 && leadingFade > 0 {
						toneFade = fmt.Sprintf(",afade=t=in:st=0:d=%.6f", leadingFade)
					}
					chains = append(chains,
						fmt.Sprintf("[%d:a]%s[cs%d]", audIdx, strings.Join(aFilters, ","), i),
						fmt.Sprintf("[%d:a]asetpts=PTS-STARTPTS,asplit=2[cm%d][ct%d]", bedIdx[i], i, i),
						fmt.Sprintf("[cm%d]pan=stereo|c0=-1*c0|c1=-1*c0[mask%d]", i, i),
						fmt.Sprintf("[ct%d]pan=stereo|c0=c1|c1=c1%s[tone%d]", i, toneFade, i),
						fmt.Sprintf("[cs%d][mask%d]amultiply[duck%d]", i, i, i),
						fmt.Sprintf("[duck%d][tone%d]amix=inputs=2:duration=first:normalize=0:dropout_transition=0[a%d]", i, i, i),
					)
				} else if seg.CensorGraph != "" && seg.CensorEnable != "" && seg.CensorGraphOutput != "" {
					ducked := fmt.Sprintf("ad%d", i)
					aFilters = append(aFilters, censorDuck(seg.CensorEnable))
					chains = append(chains,
						fmt.Sprintf("[%d:a]%s[%s]", audIdx, strings.Join(aFilters, ","), ducked),
						seg.CensorGraph,
						fmt.Sprintf("[%s][%s]amix=inputs=2:duration=first:normalize=0:dropout_transition=0[a%d]", ducked, seg.CensorGraphOutput, i),
					)
				} else if seg.CensorBed != "" && seg.CensorEnable != "" && bedIdx[i] >= 0 {
					ducked := fmt.Sprintf("ad%d", i)
					bedLab := fmt.Sprintf("ab%d", i)
					aFilters = append(aFilters, censorDuck(seg.CensorEnable))
					chains = append(chains,
						fmt.Sprintf("[%d:a]%s[%s]", audIdx, strings.Join(aFilters, ","), ducked),
						fmt.Sprintf("[%d:a]atrim=end=%.6f,asetpts=PTS-STARTPTS,%s[%s]", bedIdx[i], trimEnd, audioNorm, bedLab),
						fmt.Sprintf("[%s][%s]amix=inputs=2:duration=first:normalize=0:dropout_transition=0[a%d]", ducked, bedLab, i),
					)
				} else {
					chains = append(chains,
						fmt.Sprintf("[%d:a]%s[a%d]", audIdx, strings.Join(aFilters, ","), i),
					)
				}
			}
		}
		chains = lockFilterLabel(chains, fmt.Sprintf("v%d", i), videoDurationLock(qFrames[i], outputFPS))
		if !frameOnly {
			audioDur := qDurs[i]
			if seg.AudioSplit && seg.AudioDuration > 0 {
				audioDur = seg.AudioDuration.Seconds()
			}
			chains = lockFilterLabel(chains, fmt.Sprintf("a%d", i), audioDurationLock(audioDur))
		}
	}

	prevV := "v0"
	prevA := "a0"
	if len(segments) > 1 && stitchHardCuts(transitions, len(segments)) {
		var parts []string
		for i := range segments {
			if frameOnly || audioSplitMix {
				parts = append(parts, fmt.Sprintf("[v%d]", i))
			} else {
				parts = append(parts, fmt.Sprintf("[v%d][a%d]", i, i))
			}
		}
		if frameOnly || audioSplitMix {
			chains = append(chains, strings.Join(parts, "")+fmt.Sprintf("concat=n=%d:v=1:a=0[xv]", len(segments)))
			prevV = "xv"
		} else {
			chains = append(chains, strings.Join(parts, "")+fmt.Sprintf("concat=n=%d:v=1:a=1[xv][xa]", len(segments)))
			prevV, prevA = "xv", "xa"
		}
	} else {
		accDur := qDurs[0]
		for i := 1; i < len(segments); i++ {
			nextV := fmt.Sprintf("v%d", i)
			nextA := fmt.Sprintf("a%d", i)
			outV := fmt.Sprintf("xv%d", i)
			outA := fmt.Sprintf("xa%d", i)
			var tr *Transition
			if i < len(transitions) {
				tr = transitions[i]
			}
			if strictCuts && transitionOverlapSeconds(tr) <= 0 {
				chains = append(chains, fmt.Sprintf("[%s][%s]concat=n=2:v=1:a=0[%s]", prevV, nextV, outV))
				if !frameOnly && !audioSplitMix {
					chains = append(chains, fmt.Sprintf("[%s][%s]concat=n=2:v=0:a=1[%s]", prevA, nextA, outA))
				}
				accDur += qDurs[i]
				prevV = outV
				if !frameOnly && !audioSplitMix {
					prevA = outA
				}
				continue
			}
			mode, trDurSec, outSec, inSec := fadeBlackMode(tr)
			missingDuration := false
			if trDurSec <= 0 {
				// A missing duration still uses a two-frame dissolve. A provided
				// fade_black duration keeps its own length.
				missingDuration = true
				mode = "xfade"
				trDurSec = 2.0 / outputFPS
			}
			if mode == "dip" {
				chains, accDur = appendDipToBlack(chains, prevV, nextV, prevA, nextA, outV, outA, accDur, qDurs[i], outSec, inSec, outputWidth, outputHeight, fpsExpr, scaleFlags, frameOnly, audioSplitMix)
				prevV = outV
				if !frameOnly && !audioSplitMix {
					prevA = outA
				}
				continue
			}
			trType := "fade"
			if !missingDuration {
				trType = xfadeTransitionName(tr)
			}
			offset := accDur - trDurSec
			// xfade requires identical time bases and canvas formats on both inputs,
			// including title/layout chains that bypass the per-segment normalizer.
			normalizedPrev := fmt.Sprintf("xn%d", i)
			normalizedNext := fmt.Sprintf("yn%d", i)
			// setpts can clear the frame-rate metadata required by xfade.
			// Let fps establish both the final time base and the rate.
			normForXfade := fmt.Sprintf("scale=%d:%d:flags=%s:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,format=yuv420p,setsar=1,settb=expr=1/%s,setpts=PTS-STARTPTS,fps=%s",
				outputWidth, outputHeight, scaleFlags, outputWidth, outputHeight, fpsExpr, fpsExpr)
			chains = append(chains,
				fmt.Sprintf("[%s]%s[%s]", prevV, normForXfade, normalizedPrev),
				fmt.Sprintf("[%s]%s[%s]", nextV, normForXfade, normalizedNext),
			)
			chains = append(chains, fmt.Sprintf("[%s][%s]xfade=transition=%s:duration=%.6f:offset=%.6f[%s]",
				normalizedPrev, normalizedNext, trType, trDurSec, offset, outV))
			if !frameOnly && !audioSplitMix {
				// FFmpeg 5 can drop a short incoming clip when its demuxer
				// delivers uneven audio frames. p=0 preserves the last sample.
				incoming := fmt.Sprintf("fadeaudio%d", i)
				chains = append(chains, fmt.Sprintf("[%s]asetnsamples=n=1024:p=0[%s]", nextA, incoming),
					fmt.Sprintf("[%s][%s]acrossfade=d=%.6f[%s]", prevA, incoming, trDurSec, outA))
			}
			accDur = accDur + qDurs[i] - trDurSec
			prevV = outV
			if !frameOnly && !audioSplitMix {
				prevA = outA
			}
		}
	}
	if !frameOnly && audioSplitMix {
		chains = append(chains, splitAudioMix(segments, qDurs, transitions))
		prevA = "xa"
	}
	if strictCuts {
		total := programSeconds(qDurs, transitions)
		chains = append(chains, fmt.Sprintf("[%s]trim=duration=%.6f,setpts=PTS-STARTPTS[canonicalv]", prevV, total))
		if !frameOnly {
			chains = append(chains, fmt.Sprintf("[%s]atrim=duration=%.6f,asetpts=PTS-STARTPTS[canonicala]", prevA, total))
		}
		prevV = "canonicalv"
		if !frameOnly {
			prevA = "canonicala"
		}
	}
	if len(laneInputs) > 0 {
		mixed, mixV, mixA := mixLaneChains(prevV, prevA, programSeconds(qDurs, transitions), laneInputs, outputWidth, outputHeight, fpsExpr, scaleFlags, frameOnly)
		chains = append(chains, mixed...)
		prevV = mixV
		if !frameOnly {
			prevA = mixA
		}
	}

	if len(scratch.effects) > 0 {
		end := programSeconds(qDurs, transitions)
		for _, input := range laneInputs {
			end = max(end, (input.Lane.At + input.Lane.Duration).Seconds())
		}
		effects, picture := timedEffectChains(prevV, scratch.effects, outputWidth, outputHeight, outputFPS, int(math.Round(end*outputFPS)))
		chains = append(chains, effects...)
		prevV = picture
	}
	if scratch.effectTrimDurationUS > 0 {
		window := fmt.Sprintf("start=%.6f:duration=%.6f", float64(scratch.effectTrimStartUS)/1e6, float64(scratch.effectTrimDurationUS)/1e6)
		chains = append(chains, fmt.Sprintf("[%s]trim=%s,setpts=PTS-STARTPTS[fxrange]", prevV, window))
		prevV = "fxrange"
		if !frameOnly {
			chains = append(chains, fmt.Sprintf("[%s]atrim=%s,asetpts=PTS-STARTPTS[fxsound]", prevA, window))
			prevA = "fxsound"
		}
	}
	// prevV / prevA now point to the final combined stream labels.
	// Apply global filters if any.
	finalV := prevV
	finalA := prevA

	if len(globalVideoFilters) > 0 {
		chains = append(chains,
			fmt.Sprintf("[%s]%s[finalv]", prevV, strings.Join(globalVideoFilters, ",")),
		)
		finalV = "finalv"
	}
	if !frameOnly {
		if !scratch.skipMasterLoudnorm && stitchHasAudio(segments) {
			if strictCuts {
				// Feed loudnorm whole 100 ms blocks at 48 kHz. Its last
				// partial block can otherwise lose samples during resampling.
				globalAudioFilters = append(append([]string(nil), globalAudioFilters...), "aresample=48000,asetnsamples=n=4800:p=1")
			}
			globalAudioFilters = ExportAudioFiltersFor(globalAudioFilters, scratch.exportLoudnorm)
			// FFmpeg 7 can flush a partial loudnorm block past the last
			// picture. Bound the mastered track on the same delivery clock.
			if strictCuts {
				end := programSeconds(qDurs, transitions)
				for _, input := range laneInputs {
					end = max(end, (input.Lane.At + input.Lane.Duration).Seconds())
				}
				if scratch.effectTrimDurationUS > 0 {
					end = float64(scratch.effectTrimDurationUS) / 1e6
				}
				globalAudioFilters = append(globalAudioFilters, fmt.Sprintf("atrim=duration=%.6f", end))
			}
		} else {
			globalAudioFilters = RemoveLoudnormFilters(globalAudioFilters)
		}
		if len(globalAudioFilters) > 0 {
			chains = append(chains,
				fmt.Sprintf("[%s]%s[finala]", prevA, strings.Join(globalAudioFilters, ",")),
			)
			finalA = "finala"
		}
	}

	filterComplex := strings.Join(chains, ";\n    ")
	args = appendFilterComplex(args, filterComplex, scratch.exportThreads)

	// Map final streams
	args = append(args, "-map", "["+finalV+"]")
	if frameOnly {
		args = append(args, "-ss", formatDuration(*frameAt), "-frames:v", "1", "-an", "-c:v", "png")
	} else {
		args = append(args, "-map", "["+finalA+"]")
		// Concat uses a microsecond time base. Supply the already-selected
		// frame rate to the muxer so the last video packet has a duration.
		if strictCuts && !hasFlag(scratch.postInput, "-r") && !hasFlag(scratch.postInput, "-r:v") {
			args = append(args, "-r:v", fpsExpr)
		}
	}

	// Codec options were applied up front so filter_complex_threads can
	// precede the graph. -threads is inserted beside libx264 / libvpx-vp9.
	args = append(args, withCodecThreads(scratch.postInput, scratch.exportThreads)...)

	// movflags for mp4/mov
	if strings.HasSuffix(strings.ToLower(output), ".mp4") ||
		strings.HasSuffix(strings.ToLower(output), ".mov") {
		args = append(args, "-movflags", "+faststart")
	}

	args = append(args, output)

	// Hard-cut concat consumes source inputs sequentially. Keep a small
	// decoder pool per source instead of dividing the export budget across all
	// inputs; this avoids serializing decode on long multi-segment stitches.
	// Transitions and frame-only previews retain the shared decoder budget.
	if !frameOnly && scratch.exportThreads > 1 && stitchHardCuts(transitions, len(segments)) && countInputs(args) > 1 {
		decoderThreads := exportDecoderThreads(scratch.exportThreads, countInputs(args))
		decoderThreads = max(decoderThreads, 2)
		// Long hard cuts decode sequentially. An end card must not take
		// half the active decoder's budget for the entire main program.
		if countInputs(args) <= 8 && hasVideoCodec(scratch.postInput, "h264_nvenc") {
			decoderThreads = max(decoderThreads, min(scratch.exportThreads, 4))
		}
		args = withDecoderThreads(args, decoderThreads)
	}

	return &Command{rawArgs: args, exportThreads: scratch.exportThreads}
}

func stitchHasAudio(segments []Segment) bool {
	for _, seg := range segments {
		if seg.HasAudio {
			return true
		}
	}
	return false
}

// Snapped frame boundaries are stored in integer microseconds. Recover the
// nearest frame when only that truncation separates it from the cut.
func stitchFrames(duration time.Duration, fps float64) int {
	count := duration.Seconds() * fps
	if nearest := math.Round(count); math.Abs(count-nearest) < fps/1e6 {
		return int(nearest)
	}
	return int(math.Floor(count))
}

// multicamChains builds per-segment camera-switch filter chains for an already
// trimmed stitch input. Shot times must be input-relative (0 = segment -ss).
// Returns nil when no visible shots remain (caller falls back to layout/full-frame).
func multicamChains(shots crops.ShotList, cropList crops.CropArray, input, segment, width, height int, fps string, outputFPS, speed float64, filters []string, scaleFlags string) []string {
	if len(shots) == 0 || len(cropList) == 0 {
		return nil
	}
	cropMap := make(map[string]crops.Crop, len(cropList))
	for _, c := range cropList {
		cropMap[c.ID] = c
	}
	visible := make(crops.ShotList, 0, len(shots))
	for _, shot := range shots {
		if _, ok := cropMap[shot.CropID]; ok {
			visible = append(visible, shot)
		}
	}
	if len(visible) == 0 {
		return nil
	}

	final := fmt.Sprintf("v%d", segment)
	if scaleFlags == "" {
		scaleFlags = "lanczos"
	}
	rate := 1.0
	retime := ""
	if speedActive(speed) {
		rate = speed
		retime = fmt.Sprintf("settb=AVTB,setpts=(PTS-STARTPTS)/%.9f,", rate)
	}
	postCropNorm := retime + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=%s,crop=%d:%d,fps=%s,format=yuv420p,setsar=1,settb=expr=1/%s,setpts=PTS-STARTPTS",
		width, height, scaleFlags, width, height, fps, fps)

	if len(visible) == 1 {
		shot := visible[0]
		cr := cropMap[shot.CropID]
		parts := []string{"setpts=PTS-STARTPTS"}
		if shot.Start > 0 || shot.End > shot.Start {
			parts = append(parts, fmt.Sprintf("trim=start=%.6f:end=%.6f,setpts=PTS-STARTPTS", shot.Start, shot.End))
		}
		if cropFilter := crops.FFmpegCropFilter(cr.X, cr.Y, cr.Width, cr.Height); cropFilter != "" {
			parts = append(parts, cropFilter)
		}
		parts = append(parts, postCropNorm)
		parts = append(parts, filters...)
		return []string{fmt.Sprintf("[%d:v]%s[%s]", input, strings.Join(parts, ","), final)}
	}

	n := len(visible)
	splitLabels := make([]string, n)
	for i := range visible {
		splitLabels[i] = fmt.Sprintf("[mcs%d_%d]", segment, i)
	}
	chains := []string{
		fmt.Sprintf("[%d:v]split=%d%s", input, n, strings.Join(splitLabels, "")),
	}

	qDurs := make([]float64, n)
	for i, shot := range visible {
		raw := (shot.End - shot.Start) / rate
		frames := math.Floor(raw * outputFPS)
		qDurs[i] = frames / outputFPS

		cr := cropMap[shot.CropID]
		trimChain := fmt.Sprintf("trim=start=%.6f:end=%.6f,setpts=PTS-STARTPTS", shot.Start, shot.End)
		if cropFilter := crops.FFmpegCropFilter(cr.X, cr.Y, cr.Width, cr.Height); cropFilter != "" {
			trimChain += "," + cropFilter
		}
		trimChain += "," + postCropNorm
		chains = append(chains, fmt.Sprintf("[mcs%d_%d]%s[mcv%d_%d]", segment, i, trimChain, segment, i))
	}

	prevV := fmt.Sprintf("mcv%d_0", segment)
	accDur := qDurs[0]
	for i := 1; i < n; i++ {
		nextV := fmt.Sprintf("mcv%d_%d", segment, i)
		outV := fmt.Sprintf("mcx%d_%d", segment, i)
		if i == n-1 && len(filters) == 0 {
			outV = final
		}
		prevShot := visible[i-1]
		trType := "fade"
		trDurSec := 2.0 / outputFPS
		if prevShot.TransitionOut != nil && prevShot.TransitionOut.Duration > 0 {
			if prevShot.TransitionOut.Type != "" {
				trType = prevShot.TransitionOut.Type
			}
			trDurSec = prevShot.TransitionOut.Duration / rate
		}
		if trType == "fade_black" {
			trType = "fadeblack"
		}
		offset := accDur - trDurSec
		normalizedPrev := fmt.Sprintf("mxn%d_%d", segment, i)
		normalizedNext := fmt.Sprintf("myn%d_%d", segment, i)
		normForXfade := fmt.Sprintf("scale=%d:%d:flags=%s:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,fps=%s,format=yuv420p,setsar=1,settb=expr=1/%s,setpts=PTS-STARTPTS",
			width, height, scaleFlags, width, height, fps, fps)
		chains = append(chains,
			fmt.Sprintf("[%s]%s[%s]", prevV, normForXfade, normalizedPrev),
			fmt.Sprintf("[%s]%s[%s]", nextV, normForXfade, normalizedNext),
			fmt.Sprintf("[%s][%s]xfade=transition=%s:duration=%.6f:offset=%.6f[%s]",
				normalizedPrev, normalizedNext, trType, trDurSec, offset, outV),
		)
		accDur = accDur + qDurs[i] - trDurSec
		prevV = outV
	}
	if len(filters) > 0 {
		chains = append(chains, fmt.Sprintf("[%s]%s[%s]", prevV, strings.Join(filters, ","), final))
	}
	return chains
}

func layoutChains(layout *Layout, input, segment, width, height int, fps string, filters []string, scaleFlags string) []string {
	if layout == nil {
		return nil
	}
	if scaleFlags == "" {
		scaleFlags = "lanczos"
	}
	final := fmt.Sprintf("v%d", segment)
	finish := func(chain string) string {
		if len(filters) > 0 {
			chain += "," + strings.Join(filters, ",")
		}
		return chain + "[" + final + "]"
	}
	base := fmt.Sprintf("[%d:v]setpts=PTS-STARTPTS", input)
	// cover (and empty) centre-crops: scale up, then crop to the pane.
	// contain letterboxes that same source crop with pad instead of the second crop.
	fill := func(c LayoutCrop, w, h int) string {
		region := CropRegionFilter(c.X, c.Y, c.Width, c.Height)
		if layout.Fit == "contain" {
			return fmt.Sprintf("%s,scale=%d:%d:force_original_aspect_ratio=decrease:flags=%s,pad=%d:%d:(ow-iw)/2:(oh-ih)/2", region, w, h, scaleFlags, w, h)
		}
		return fmt.Sprintf("%s,scale=%d:%d:force_original_aspect_ratio=increase:flags=%s,crop=%d:%d", region, w, h, scaleFlags, w, h)
	}
	normal := fmt.Sprintf("fps=%s,format=yuv420p,setsar=1", fps)
	switch layout.Mode {
	case "single_speaker":
		if len(layout.Crops) != 1 {
			return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
		}
		return []string{base + fmt.Sprintf(",fps=%s,", fps) + fill(layout.Crops[0], width, height) + "," + normal + finish("")}
	case "two_speakers":
		panes, paneErr := ResolveLayoutPanes(layout, width, height)
		if paneErr != nil {
			return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
		}
		topH, botH := panes[0].Height, panes[1].Height
		if len(layout.Crops) != 2 || height < 2 || topH < 2 || botH < 2 {
			return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
		}
		// Normalize cadence before crop/scale so discarded source frames do not enter expensive layout filters.
		// Keep the final normalizer after the layout operation to preserve the segment output contract.
		srcTop, srcBottom := fmt.Sprintf("lay%dtop", segment), fmt.Sprintf("lay%dbottom", segment)
		top, bottom := fmt.Sprintf("lay%dt", segment), fmt.Sprintf("lay%db", segment)
		return []string{
			base + fmt.Sprintf(",fps=%s,split=2[%s][%s]", fps, srcTop, srcBottom),
			fmt.Sprintf("[%s]%s,format=yuv420p,setsar=1[%s]", srcTop, fill(layout.Crops[0], width, topH), top),
			fmt.Sprintf("[%s]%s,format=yuv420p,setsar=1[%s]", srcBottom, fill(layout.Crops[1], width, botH), bottom),
			fmt.Sprintf("[%s][%s]vstack=inputs=2,%s%s", top, bottom, normal, finish("")),
		}
	case "screen_hosts":
		panes, paneErr := ResolveLayoutPanes(layout, width, height)
		if paneErr != nil {
			return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
		}
		screenH, hostH, leftW := panes[0].Height, panes[1].Height, panes[1].Width
		if len(layout.Crops) != 3 || screenH < 2 || hostH < 2 || leftW < 2 || width-leftW < 2 {
			return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
		}
		srcS, srcL, srcR := fmt.Sprintf("sh%ds", segment), fmt.Sprintf("sh%dl", segment), fmt.Sprintf("sh%dr", segment)
		outS, outL, outR := fmt.Sprintf("sh%dsv", segment), fmt.Sprintf("sh%dlv", segment), fmt.Sprintf("sh%drv", segment)
		hosts := fmt.Sprintf("sh%dh", segment)
		return []string{
			base + fmt.Sprintf(",split=3[%s][%s][%s]", srcS, srcL, srcR),
			fmt.Sprintf("[%s]%s,%s[%s]", srcS, fill(layout.Crops[0], width, screenH), normal, outS),
			fmt.Sprintf("[%s]%s,%s[%s]", srcL, fill(layout.Crops[1], leftW, hostH), normal, outL),
			fmt.Sprintf("[%s]%s,%s[%s]", srcR, fill(layout.Crops[2], width-leftW, hostH), normal, outR),
			fmt.Sprintf("[%s][%s]hstack=inputs=2[%s]", outL, outR, hosts),
			fmt.Sprintf("[%s][%s]vstack=inputs=2,%s%s", outS, hosts, normal, finish("")),
		}
	case "picture_in_picture":
		panes, paneErr := ResolveLayoutPanes(layout, width, height)
		if paneErr != nil {
			return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
		}
		insetW := panes[1].Width
		if len(layout.Crops) != 2 || width < 2 || height < 2 || insetW < 2 {
			return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
		}
		srcBG, srcFG := fmt.Sprintf("pip%dbg", segment), fmt.Sprintf("pip%dfg", segment)
		bg, fg := fmt.Sprintf("pip%dv", segment), fmt.Sprintf("pip%di", segment)
		c := layout.Crops[1]
		// Width is 32% of the canvas. -2 keeps the crop's aspect and an even height.
		inset := fmt.Sprintf("crop=iw*%.6f:ih*%.6f:iw*%.6f:ih*%.6f,scale=%d:-2:flags=%s,format=yuv420p", c.Width, c.Height, c.X, c.Y, insetW, scaleFlags)
		return []string{
			base + fmt.Sprintf(",split=2[%s][%s]", srcBG, srcFG),
			fmt.Sprintf("[%s]%s,%s[%s]", srcBG, fill(layout.Crops[0], width, height), normal, bg),
			fmt.Sprintf("[%s]%s[%s]", srcFG, inset, fg),
			fmt.Sprintf("[%s][%s]overlay=W-w:H-h,%s%s", bg, fg, normal, finish("")),
		}
	case "preserve_scene":
		srcBG, srcFG := fmt.Sprintf("lay%dsbg", segment), fmt.Sprintf("lay%dsfg", segment)
		bg, fg := fmt.Sprintf("lay%dbg", segment), fmt.Sprintf("lay%dfg", segment)
		fgChain := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:flags=%s", width, height, scaleFlags)
		if len(layout.Crops) == 1 {
			c := layout.Crops[0]
			fgChain = fmt.Sprintf("%s,scale=%d:%d:force_original_aspect_ratio=decrease:flags=%s", CropRegionFilter(c.X, c.Y, c.Width, c.Height), width, height, scaleFlags)
		}
		return []string{
			base + fmt.Sprintf(",split=2[%s][%s]", srcBG, srcFG),
			fmt.Sprintf("[%s]%s[%s]", srcBG, preserveSceneBackgroundFilterWithScale(width, height, scaleFlags), bg),
			fmt.Sprintf("[%s]%s[%s]", srcFG, fgChain, fg),
			fmt.Sprintf("[%s][%s]overlay=(W-w)/2:(H-h)/2,%s%s", bg, fg, normal, finish("")),
		}
	default:
		return []string{base + "," + fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,%s", width, height, width, height, normal) + finish("")}
	}
}

func preserveSceneBackgroundFilter(width, height int) string {
	return preserveSceneBackgroundFilterWithScale(width, height, "lanczos")
}

func preserveSceneBackgroundFilterWithScale(width, height int, scaleFlags string) string {
	if scaleFlags == "" {
		scaleFlags = "lanczos"
	}
	workWidth := max(2, (width/2)&^1)
	workHeight := max(2, (height/2)&^1)
	blurRadius := min(20*workWidth/max(1, width), min(workWidth, workHeight)/2)
	blurRadius = max(1, blurRadius)
	chromaRadius := min(blurRadius, min(workWidth, workHeight)/4)
	if chromaRadius != blurRadius {
		return fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=%s,crop=%d:%d,boxblur=%d:10:%d:10,scale=%d:%d:flags=%s", workWidth, workHeight, scaleFlags, workWidth, workHeight, blurRadius, chromaRadius, width, height, scaleFlags)
	}
	// Match the repeated box blur's variance: ten passes of radius r have variance 10*r*(r+1)/3.
	// Six gblur steps approximate that Gaussian while keeping the existing half-resolution work surface.
	sigma := math.Sqrt(float64(10*blurRadius*(blurRadius+1)) / 3)
	return fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=%s,crop=%d:%d,gblur=sigma=%.6f:steps=6,scale=%d:%d:flags=%s", workWidth, workHeight, scaleFlags, workWidth, workHeight, sigma, width, height, scaleFlags)
}

// layoutSplitPercent reads a computed pane split. Typed shorthand is still
// limited to 20/80 before it is saved. A resolved cam_top_pip split can be
// outside that range, and the encoder has to use it instead of falling back
// to half the frame.
func layoutSplitPercent(split string) (float64, bool) {
	parts := strings.Split(strings.TrimSpace(split), "/")
	if len(parts) != 2 {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value >= 100 {
		return 0, false
	}
	other, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	return value, err == nil && !math.IsNaN(other) && !math.IsInf(other, 0) && math.Abs(value+other-100) <= 0.00001
}

func titleDrawtext(fontfile, text string, fontsize int, fontcolor, x, y string) string {
	opts := fmt.Sprintf("fontsize=%d:fontcolor=%s:x=%s:y=%s:expansion=none:line_spacing=%d", fontsize, fontcolor, x, y, fontsize/6+4)
	if fontfile != "" {
		opts = "fontfile='" + escapeDrawtextPath(fontfile) + "':" + opts
	}
	if path, err := writeTitleTextFile(text); err == nil {
		return "drawtext=" + opts + ":textfile='" + escapeDrawtextPath(path) + "'"
	}
	return "drawtext=" + opts + ":text='" + escapeDrawtext(text) + "'"
}

func withAlpha(color string, alpha float64) string {
	if color == "" || strings.Contains(color, "@") {
		return color
	}
	return fmt.Sprintf("%s@%.2f", color, alpha)
}

// escapeDrawtext escapes a value wrapped in single quotes inside a lavfi graph.
// ffmpeg-utils: a `'` inside a quoted string is escaped with a backslash.
func escapeDrawtext(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `%%`)
	s = strings.ReplaceAll(s, `:`, `\:`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return s
}

func escapeDrawtextPath(p string) string {
	p = strings.ReplaceAll(p, `\`, `/`)
	p = strings.ReplaceAll(p, `:`, `\:`)
	p = strings.ReplaceAll(p, `'`, `'\''`)
	return p
}

// splitAudioMix places each segment's sound on the picture timeline.
// A split segment uses AudioAt. Every other segment stays at the running picture cursor.
func splitAudioMix(segments []Segment, qDurs []float64, transitions []*Transition) string {
	total := 0.0
	for i, d := range qDurs {
		total += d
		if i > 0 && i < len(transitions) {
			total -= transitionOverlapSeconds(transitions[i])
		}
	}
	if total <= 0 {
		total = 0.001
	}
	cursor := 0.0
	chains := make([]string, 0, len(segments)+1)
	labels := make([]string, 0, len(segments))
	for i, seg := range segments {
		at := cursor
		if seg.AudioSplit {
			at = seg.AudioAt.Seconds()
		}
		if at < 0 {
			at = 0
		}
		ms := int64(math.Round(at * 1000))
		label := fmt.Sprintf("am%d", i)
		// Give each displaced sound a finite silence prefix. With adelay,
		// FFmpeg 7 mixed some split inputs early after the first 2048
		// samples when the same edit was fed from independent demuxers.
		prefix := fmt.Sprintf("[a%d]", i)
		if ms > 0 {
			prefix = fmt.Sprintf("anullsrc=r=48000:cl=stereo:d=%.3f,aformat=sample_fmts=fltp[delay%d];[delay%d][a%d]concat=n=2:v=0:a=1,", float64(ms)/1000, i, i, i)
		}
		chains = append(chains, fmt.Sprintf("%sapad=whole_dur=%.6f,atrim=end=%.6f,asetpts=PTS-STARTPTS[%s]", prefix, total, total, label))
		labels = append(labels, "["+label+"]")
		cursor += qDurs[i]
		if i+1 < len(segments) && i+1 < len(transitions) {
			cursor -= transitionOverlapSeconds(transitions[i+1])
		}
	}
	chains = append(chains, fmt.Sprintf("%samix=inputs=%d:duration=longest:normalize=0:dropout_transition=0,atrim=end=%.6f,asetpts=PTS-STARTPTS[xa]", strings.Join(labels, ""), len(segments), total))
	return strings.Join(chains, ";\n    ")
}

func stitchHardCuts(transitions []*Transition, n int) bool {
	for i := 1; i < n; i++ {
		if i < len(transitions) && transitionOverlapSeconds(transitions[i]) > 0 {
			return false
		}
	}
	return true
}

func speedActive(speed float64) bool {
	return speed != 0 && speed != 1 && !math.IsNaN(speed) && !math.IsInf(speed, 0)
}

// readDuration is the source span ffmpeg must demux. Output duration stays
// on Segment.Duration. Layout pieces use the output span.
func (s Segment) readDuration() time.Duration {
	d := s.segDuration()
	if s.Type == SegmentTitle || !speedActive(s.Speed) || s.Layout != nil {
		return d
	}
	return time.Duration(math.Round(float64(d) * s.Speed))
}

// videoDurationLock makes one segment's picture exactly frames long.
// The fps filter keeps any frame that starts inside the cut, so a segment is
// often one frame longer than its audio. Joining those cuts walks the picture
// behind the sound by that frame at every cut.
func videoDurationLock(frames int, fps float64) string {
	if frames < 1 || fps <= 0 {
		return ""
	}
	pad := 2 / fps
	// end_frame is the first frame dropped, counted from 0, so this keeps `frames` frames.
	return fmt.Sprintf("tpad=stop_mode=clone:stop_duration=%.6f,trim=end_frame=%d,setpts=PTS-STARTPTS", pad, frames)
}

// audioDurationLock pads or trims one segment's sound to the picture duration.
func audioDurationLock(seconds float64) string {
	if seconds <= 0 {
		return ""
	}
	return fmt.Sprintf("apad=whole_dur=%.9f,atrim=end=%.9f,asetpts=PTS-STARTPTS", seconds, seconds)
}

// lockFilterLabel appends lock to the chain that produces label.
// A filter cannot read and write the same label, so the lock has to live on
// the chain that already ends with that label.
func lockFilterLabel(chains []string, label, lock string) []string {
	if lock == "" {
		return chains
	}
	suffix := "[" + label + "]"
	for i := len(chains) - 1; i >= 0; i-- {
		if !strings.HasSuffix(chains[i], suffix) {
			continue
		}
		body := strings.TrimSuffix(chains[i], suffix)
		if strings.HasSuffix(body, "]") {
			chains[i] = body + lock + suffix
		} else {
			chains[i] = body + "," + lock + suffix
		}
		return chains
	}
	return chains
}

func clipVideoNorm(width, height int, scaleFlags, fpsExpr string, speed float64) string {
	setpts := "setpts=PTS-STARTPTS"
	if speedActive(speed) {
		setpts = fmt.Sprintf("setpts=(PTS-STARTPTS)/%.6f", speed)
	}
	// Select the delivery frames before spatial work. For a 60 fps source
	// on a 30 fps timeline this avoids scaling and padding discarded frames.
	return fmt.Sprintf("%s,fps=%s,scale=%d:%d:flags=%s:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,format=yuv420p,setsar=1,settb=expr=1/%s",
		setpts, fpsExpr, width, height, scaleFlags, width, height, fpsExpr)
}

// playbackAtempo stays inside the 0.5–2 range ffmpeg accepts for one atempo.
func playbackAtempo(speed float64) string {
	if !speedActive(speed) {
		return ""
	}
	var parts []string
	for speed > 2+1e-9 {
		parts = append(parts, "atempo=2.0")
		speed /= 2
	}
	for speed < 0.5-1e-9 {
		parts = append(parts, "atempo=0.5")
		speed /= 0.5
	}
	parts = append(parts, fmt.Sprintf("atempo=%.6f", speed))
	return strings.Join(parts, ",")
}

// leadingFadeSeconds is the fade-in from black on the first segment.
// It is not an overlap and it must not become an xfade.
func leadingFadeSeconds(tr *Transition) float64 {
	if tr == nil {
		return 0
	}
	if tr.In > 0 {
		return tr.In.Seconds()
	}
	if tr.Out > 0 {
		return 0
	}
	if tr.Duration > 0 {
		return tr.Duration.Seconds()
	}
	return 0
}

// fadeBlackMode reports how a transition is drawn.
// mode "dip" is an unequal fade through black. mode "xfade" uses xfade.
// visual is the overlap consumed. For equal fade_black halves it is Out+In,
// not half of that and not two frames. Legacy fade_black keeps Duration.
func fadeBlackMode(tr *Transition) (mode string, visual, outSec, inSec float64) {
	if tr == nil {
		return "xfade", 0, 0, 0
	}
	kind := tr.Type
	if kind == "fade_black" || kind == "fadeblack" {
		if tr.Out > 0 && tr.In > 0 && tr.Out != tr.In {
			outSec, inSec = tr.Out.Seconds(), tr.In.Seconds()
			return "dip", outSec + inSec, outSec, inSec
		}
		if tr.Out > 0 && tr.In > 0 {
			return "xfade", tr.Out.Seconds() + tr.In.Seconds(), tr.Out.Seconds(), tr.In.Seconds()
		}
		if tr.Duration > 0 {
			return "xfade", tr.Duration.Seconds(), 0, 0
		}
		return "xfade", 0, 0, 0
	}
	if tr.Duration > 0 {
		return "xfade", tr.Duration.Seconds(), 0, 0
	}
	return "xfade", 0, 0, 0
}

func transitionOverlapSeconds(tr *Transition) float64 {
	_, visual, _, _ := fadeBlackMode(tr)
	return visual
}

func xfadeTransitionName(tr *Transition) string {
	if tr == nil || tr.Type == "" {
		return "fade"
	}
	if tr.Type == "fade_black" || tr.Type == "fadeblack" {
		return "fadeblack"
	}
	return tr.Type
}

// StitchNeedsRetimedGraph reports speed or a leading fade-in. Those cannot
// stream-copy because the source span and the output span are different, or
// the first picture fades up from black.
func StitchNeedsRetimedGraph(segments []Segment, transitions []*Transition) bool {
	if len(transitions) > 0 && leadingFadeSeconds(transitions[0]) > 0 {
		return true
	}
	for _, segment := range segments {
		if speedActive(segment.Speed) {
			return true
		}
	}
	return false
}

// appendDipToBlack fades the outgoing picture to black, then fades the
// incoming picture up. The two fades do not run at the same time. Their
// lengths add up to the overlap.
func appendDipToBlack(chains []string, prevV, nextV, prevA, nextA, outV, outA string, accDur, nextDur, outSec, inSec float64, width, height int, fpsExpr, scaleFlags string, frameOnly, audioSplitMix bool) ([]string, float64) {
	span := outSec + inSec
	prevKeep := accDur - inSec
	if prevKeep < outSec {
		prevKeep = outSec
	}
	fadeStart := prevKeep - outSec
	if fadeStart < 0 {
		fadeStart = 0
	}
	norm := fmt.Sprintf("scale=%d:%d:flags=%s:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,fps=%s,format=yuv420p,setsar=1,settb=expr=1/%s,setpts=PTS-STARTPTS",
		width, height, scaleFlags, width, height, fpsExpr, fpsExpr)
	pv, nv := outV+"p", outV+"n"
	chains = append(chains,
		fmt.Sprintf("[%s]%s,fade=t=out:st=%.6f:d=%.6f,trim=end=%.6f,setpts=PTS-STARTPTS[%s]", prevV, norm, fadeStart, outSec, prevKeep, pv),
		fmt.Sprintf("[%s]%s,trim=start=%.6f,setpts=PTS-STARTPTS,fade=t=in:st=0:d=%.6f[%s]", nextV, norm, outSec, inSec, nv),
		fmt.Sprintf("[%s][%s]concat=n=2:v=1:a=0[%s]", pv, nv, outV),
	)
	if !frameOnly && !audioSplitMix {
		pa, na := outA+"p", outA+"n"
		chains = append(chains,
			fmt.Sprintf("[%s]afade=t=out:st=%.6f:d=%.6f,atrim=end=%.6f,asetpts=PTS-STARTPTS[%s]", prevA, fadeStart, outSec, prevKeep, pa),
			fmt.Sprintf("[%s]atrim=start=%.6f,asetpts=PTS-STARTPTS,afade=t=in:st=0:d=%.6f[%s]", nextA, outSec, inSec, na),
			fmt.Sprintf("[%s][%s]concat=n=2:v=0:a=1[%s]", pa, na, outA),
		)
	}
	return chains, accDur + nextDur - span
}

func titleCardLavfi(seg Segment, bgColor, textColor string, w, h int, fps, dur float64) string {
	fpsN := fps
	if fpsN <= 0 {
		fpsN = 30
	}
	bgColor = ffmpegColor(bgColor)
	textColor = ffmpegColor(textColor)
	lavfi := fmt.Sprintf("color=c=%s:s=%dx%d:d=%.6f:r=%g", bgColor, w, h, dur, fpsN)
	kicker, main := splitChapterTitle(seg.Text)
	sub := strings.TrimSpace(seg.Subtitle)
	fontSize := seg.FontSize
	if fontSize <= 0 {
		fontSize = 96
	}
	mainFont, regularFont := titleCardFontFiles(seg.Font)
	kickerSize := fontSize / 3
	if kickerSize < 22 {
		kickerSize = 22
	}
	subSize := fontSize / 3
	if subSize < 20 {
		subSize = 20
	}
	main = wrapTitleLine(main, 28)
	mainLines := strings.Count(main, "\n") + 1
	if kicker != "" {
		lavfi += "," + titleDrawtext(regularFont, strings.ToUpper(kicker), kickerSize, withAlpha(textColor, 0.55), "(w-text_w)/2", "(h-text_h)/2-"+fmt.Sprintf("%d", fontSize*mainLines/2+kickerSize+24))
		lavfi += "," + titleDrawtext(mainFont, main, fontSize, textColor, "(w-text_w)/2", "(h-text_h)/2")
	} else if main != "" {
		shift := 0
		if sub != "" {
			shift = fontSize / 3
		}
		lavfi += "," + titleDrawtext(mainFont, main, fontSize, textColor, "(w-text_w)/2", fmt.Sprintf("(h-text_h)/2-%d", shift))
	}
	if sub != "" {
		lavfi += "," + titleDrawtext(regularFont, sub, subSize, withAlpha(textColor, 0.55), "(w-text_w)/2", "(h-text_h)/2+"+fmt.Sprintf("%d", fontSize*mainLines/2+24))
	}
	return lavfi
}

func splitChapterTitle(text string) (kicker, main string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ""
	}
	if i := strings.Index(text, ": "); i >= 0 {
		return strings.TrimSpace(text[:i]), strings.TrimSpace(text[i+2:])
	}
	if i := strings.Index(text, ":"); i >= 0 {
		left, right := strings.TrimSpace(text[:i]), strings.TrimSpace(text[i+1:])
		if right != "" {
			return left, right
		}
	}
	return "", text
}

func wrapTitleLine(s string, width int) string {
	s = strings.TrimSpace(s)
	if width < 8 || len(s) <= width {
		return s
	}
	var lines []string
	for s != "" {
		if len(s) <= width {
			lines = append(lines, s)
			break
		}
		cut := strings.LastIndex(s[:width], " ")
		if cut <= 0 {
			cut = width
		}
		lines = append(lines, strings.TrimSpace(s[:cut]))
		s = strings.TrimSpace(s[cut:])
	}
	return strings.Join(lines, "\n")
}

// PreviewQuality reports the fast 480p stitch export preset.
// It is an export quality, separate from the bounded preview render kind.
func PreviewQuality(quality string) bool {
	return strings.EqualFold(strings.TrimSpace(quality), "preview")
}

// PreviewCanvasSize fits w×h into 480p. The shorter side becomes 480 when it is
// larger, the other side is the nearest even length, and a smaller canvas is
// left unchanged.
func PreviewCanvasSize(w, h int) (int, int) {
	if w <= 0 || h <= 0 {
		return w, h
	}
	if w <= 480 && h <= 480 {
		return evenDim(w), evenDim(h)
	}
	short := h
	if w < h {
		short = w
	}
	if short <= 480 {
		return evenDim(w), evenDim(h)
	}
	if h <= w {
		width := evenNearest(float64(w) * 480 / float64(h))
		if width > 8192 {
			width = 8192
		}
		return width, 480
	}
	height := evenNearest(float64(h) * 480 / float64(w))
	if height > 8192 {
		height = 8192
	}
	return 480, height
}

func evenNearest(v float64) int {
	n := int(math.Round(v))
	if n%2 != 0 {
		if v >= float64(n) {
			n++
		} else {
			n--
		}
	}
	if n < 2 {
		return 2
	}
	return n
}

func evenDim(n int) int {
	if n < 2 {
		return 2
	}
	return n - n%2
}

// FitExportSize returns even WxH that fit in maxW x maxH without upscaling.
func FitExportSize(w, h, maxW, maxH int) (int, int) {
	if maxW <= 0 {
		maxW = 1920
	}
	if maxH <= 0 {
		maxH = 1080
	}
	w, h = evenDim(w), evenDim(h)
	if w <= 0 || h <= 0 {
		return maxW, maxH
	}
	if w <= maxW && h <= maxH {
		return w, h
	}
	rw := float64(maxW) / float64(w)
	rh := float64(maxH) / float64(h)
	r := rw
	if rh < rw {
		r = rh
	}
	return evenDim(int(float64(w) * r)), evenDim(int(float64(h) * r))
}
