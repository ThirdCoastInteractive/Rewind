package ffmpeg

import (
	"fmt"
	"math"
	"strings"
	"time"

	"thirdcoast.systems/rewind/pkg/utils/crops"
)

// MultiCropCommand builds a single-input ffmpeg command that switches between
// different crop regions with xfade transitions. Uses split→trim→crop→xfade
// with a single decode pass. Audio is trimmed continuously (no crossfade needed
// since it's the same source).
func MultiCropCommand(
	input string,
	shots crops.ShotList,
	cropMap map[string]crops.Crop,
	outputWidth, outputHeight int,
	output string,
	opts ...Option,
) *Command {
	const outputFPS float64 = 30

	if outputWidth <= 0 || outputHeight <= 0 {
		outputWidth, outputHeight = InferMulticamDimensions(shots, cropMap, 0, 0)
	}

	n := len(shots)
	args := []string{"-hide_banner", "-y"}

	// Single input — seek to the earliest shot start for efficiency
	earliest := shots[0].Start
	latest := shots[n-1].End
	totalSourceDur := latest - earliest

	scratch := &Command{}
	for _, opt := range opts {
		opt.Apply(scratch)
	}
	postScale := "lanczos"
	if scratch.scaleFlags != "" {
		postScale = scratch.scaleFlags
	}

	args = append(args,
		"-ss", formatDuration(time.Duration(earliest*float64(time.Second))),
		"-t", formatDuration(time.Duration(totalSourceDur*float64(time.Second))),
		"-i", input,
	)
	if scratch.censorBed != "" {
		args = append(args, "-i", scratch.censorBed)
	}

	// All shot timestamps are now relative to the -ss seek point
	var chains []string

	// Normalization applied after crop: scale UP to fill output, pad any rounding remainder, fps, format.
	// Uses force_original_aspect_ratio=increase so the cropped region fills the frame (upscale).
	// lanczos gives sharper upscaling than the default bilinear.
	fpsExpr := fmt.Sprintf("%g", outputFPS)
	postCropNorm := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=%s,crop=%d:%d,fps=%s,format=yuv420p,setsar=1,settb=expr=1/%s,setpts=PTS-STARTPTS",
		outputWidth, outputHeight, postScale, outputWidth, outputHeight, fpsExpr, fpsExpr)

	// Pre-compute quantized durations for xfade offset accuracy
	qDurs := make([]float64, n)
	for i, shot := range shots {
		raw := shot.End - shot.Start
		frames := math.Floor(raw * outputFPS)
		qDurs[i] = frames / outputFPS
	}

	// Split the video stream into N copies
	splitLabels := make([]string, n)
	for i := range shots {
		splitLabels[i] = fmt.Sprintf("[s%d]", i)
	}
	chains = append(chains,
		fmt.Sprintf("[0:v]split=%d%s", n, strings.Join(splitLabels, "")),
	)

	// Per-shot: trim → crop → normalize to output dimensions
	for i, shot := range shots {
		relStart := shot.Start - earliest
		relEnd := shot.End - earliest

		cr := cropMap[shot.CropID]
		cropFilter := crops.FFmpegCropFilter(cr.X, cr.Y, cr.Width, cr.Height)

		trimChain := fmt.Sprintf("trim=start=%.6f:end=%.6f,setpts=PTS-STARTPTS", relStart, relEnd)
		if cropFilter != "" {
			trimChain += "," + cropFilter
		}
		trimChain += "," + postCropNorm

		chains = append(chains,
			fmt.Sprintf("[s%d]%s[v%d]", i, trimChain, i),
		)
	}

	// Audio: single continuous trim from the source (no crossfade needed)
	totalOutputDur := 0.0
	for i := range shots {
		totalOutputDur += qDurs[i]
	}
	// Subtract transition overlaps
	for i := 1; i < n; i++ {
		prevShot := shots[i-1]
		if prevShot.TransitionOut != nil && prevShot.TransitionOut.Duration > 0 {
			totalOutputDur -= prevShot.TransitionOut.Duration
		} else {
			totalOutputDur -= 2.0 / outputFPS // hard cut: 2-frame overlap
		}
	}

	audioNorm := "aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo"
	audioTail := ""
	if filteredAudio := RemoveLoudnormFilters(scratch.audioFilters); len(filteredAudio) > 0 {
		audioTail = "," + strings.Join(filteredAudio, ",")
	}
	if scratch.censorBed != "" && scratch.censorEnable != "" {
		chains = append(chains,
			fmt.Sprintf("[0:a]atrim=0:%.6f,asetpts=PTS-STARTPTS,%s%s,%s[ducked]", totalOutputDur, audioNorm, audioTail, censorDuck(scratch.censorEnable)),
			fmt.Sprintf("[1:a]atrim=0:%.6f,asetpts=PTS-STARTPTS,%s[censorbed]", totalOutputDur, audioNorm),
			"[ducked][censorbed]amix=inputs=2:duration=first:normalize=0:dropout_transition=0[mixed];[mixed]"+ExportAudioTail()+"[audio]",
		)
	} else {
		chains = append(chains,
			fmt.Sprintf("[0:a]atrim=0:%.6f,asetpts=PTS-STARTPTS,%s%s[audio]", totalOutputDur, audioNorm, ","+strings.Join(FinalExportAudioFilters(scratch.audioFilters), ",")),
		)
	}

	// Pairwise xfade chain (video only — audio is continuous)
	prevV := "v0"
	accDur := qDurs[0]

	for i := 1; i < n; i++ {
		nextV := fmt.Sprintf("v%d", i)
		outV := fmt.Sprintf("xv%d", i)

		prevShot := shots[i-1]
		var trType string
		var trDurSec float64
		if prevShot.TransitionOut != nil && prevShot.TransitionOut.Duration > 0 {
			trType = prevShot.TransitionOut.Type
			trDurSec = prevShot.TransitionOut.Duration
		} else {
			trType = "fade"
			trDurSec = 2.0 / outputFPS
		}
		if trType == "fade_black" {
			trType = "fadeblack"
		}

		offset := accDur - trDurSec
		normalizedPrev := fmt.Sprintf("mxn%d", i)
		normalizedNext := fmt.Sprintf("myn%d", i)
		normForXfade := fmt.Sprintf("scale=%d:%d:flags=%s:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,fps=%s,format=yuv420p,setsar=1,settb=expr=1/%s,setpts=PTS-STARTPTS",
			outputWidth, outputHeight, postScale, outputWidth, outputHeight, fpsExpr, fpsExpr)

		chains = append(chains,
			fmt.Sprintf("[%s]%s[%s]", prevV, normForXfade, normalizedPrev),
			fmt.Sprintf("[%s]%s[%s]", nextV, normForXfade, normalizedNext),
			fmt.Sprintf("[%s][%s]xfade=transition=%s:duration=%.6f:offset=%.6f[%s]",
				normalizedPrev, normalizedNext, trType, trDurSec, offset, outV),
		)

		accDur = accDur + qDurs[i] - trDurSec
		prevV = outV
	}

	filterComplex := strings.Join(chains, ";\n    ")
	args = appendFilterComplex(args, filterComplex, scratch.exportThreads)

	// Map final video and audio streams
	args = append(args, "-map", "["+prevV+"]", "-map", "[audio]")

	// Codec options. -threads sits beside libx264 / libvpx-vp9.
	args = append(args, withCodecThreads(scratch.postInput, scratch.exportThreads)...)

	if strings.HasSuffix(strings.ToLower(output), ".mp4") ||
		strings.HasSuffix(strings.ToLower(output), ".mov") {
		args = append(args, "-movflags", "+faststart")
	}

	args = append(args, output)
	return &Command{rawArgs: args, exportThreads: scratch.exportThreads}
}

// InferMulticamDimensions picks output dimensions based on the crop aspect
// ratios and an optional target long-edge resolution. sourceAspect is the
// source video's width/height ratio (e.g., 16.0/9.0 for a 2560x1440 source),
// needed because crop Width/Height are normalized 0-1 fractions of the source
// frame, not absolute pixel dimensions. targetLongEdge of 0 defaults to 1920.
func InferMulticamDimensions(shots crops.ShotList, cropMap map[string]crops.Crop, sourceAspect float64, targetLongEdge int) (int, int) {
	if targetLongEdge <= 0 {
		targetLongEdge = 1920
	}
	if sourceAspect <= 0 {
		sourceAspect = 16.0 / 9.0
	}
	if len(shots) == 0 {
		return targetLongEdge, targetLongEdge * 9 / 16
	}
	cr, ok := cropMap[shots[0].CropID]
	if !ok || cr.Width <= 0 || cr.Height <= 0 {
		return targetLongEdge, targetLongEdge * 9 / 16
	}

	// Convert normalized crop dimensions to actual pixel aspect ratio.
	// crop.Width/Height are fractions of source frame, so multiply by
	// source dimensions to get pixel dimensions.
	cropPixelAspect := (cr.Width / cr.Height) * sourceAspect

	if cropPixelAspect >= 1.0 {
		w := targetLongEdge
		h := int(math.Round(float64(w)/cropPixelAspect/2.0)) * 2
		return w, h
	}
	h := targetLongEdge
	w := int(math.Round(float64(h)*cropPixelAspect/2.0)) * 2
	return w, h
}
