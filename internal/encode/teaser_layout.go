package encode

import (
	"context"
	"fmt"
	"math"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/utils/crops"
)

func encoderLayout(layout *stitch.TeaserLayout) *ffmpeg.Layout {
	if layout == nil {
		return nil
	}
	out := &ffmpeg.Layout{Mode: layout.Mode, Split: layout.Split, Fit: layout.Fit, Crops: encoderLayoutCrops(layout.Crops)}
	if len(layout.Keyframes) == 0 {
		return out
	}
	out.Keyframes = make([]ffmpeg.LayoutKeyframe, len(layout.Keyframes))
	for i, key := range layout.Keyframes {
		out.Keyframes[i] = ffmpeg.LayoutKeyframe{At: key.At, Split: key.Split, Crops: encoderLayoutCrops(key.Crops)}
	}
	return out
}

func resolveCamTopPIP(ctx context.Context, input string, canvasWidth, canvasHeight int, layout *ffmpeg.Layout) (*ffmpeg.Layout, error) {
	if layout == nil {
		return nil, nil
	}
	needsProbe := layout.Split == "cam_top_pip"
	for _, key := range layout.Keyframes {
		needsProbe = needsProbe || key.Split == "cam_top_pip"
	}
	if !needsProbe {
		return layout, nil
	}
	probe, err := ffmpeg.Probe(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("probe source for cam_top_pip layout: %w", err)
	}
	if probe.Width <= 0 || probe.Height <= 0 {
		return nil, fmt.Errorf("cam_top_pip source has no video dimensions")
	}
	if canvasWidth <= 0 || canvasHeight <= 0 {
		return nil, fmt.Errorf("cam_top_pip requires valid canvas dimensions")
	}
	resolved := *layout
	resolved.Crops = append([]ffmpeg.LayoutCrop(nil), layout.Crops...)
	resolved.Keyframes = append([]ffmpeg.LayoutKeyframe(nil), layout.Keyframes...)
	resolve := func(split string, crops []ffmpeg.LayoutCrop) (string, error) {
		if split != "cam_top_pip" {
			return split, nil
		}
		if len(crops) != 2 {
			return "", fmt.Errorf("cam_top_pip requires a two_speakers layout with a top crop")
		}
		crop := stitch.TeaserCrop{Width: crops[0].Width, Height: crops[0].Height}
		return stitch.CamTopPIPSplit(crop, probe.Width, probe.Height, canvasWidth, canvasHeight)
	}
	resolved.Split, err = resolve(layout.Split, resolved.Crops)
	if err != nil {
		return nil, err
	}
	for i := range resolved.Keyframes {
		resolved.Keyframes[i].Crops = append([]ffmpeg.LayoutCrop(nil), layout.Keyframes[i].Crops...)
		keySplit := layout.Keyframes[i].Split
		if keySplit == "" {
			keySplit = layout.Split
		}
		resolved.Keyframes[i].Split, err = resolve(keySplit, resolved.Keyframes[i].Crops)
		if err != nil {
			return nil, fmt.Errorf("keyframe %d: %w", i, err)
		}
	}
	return &resolved, nil
}

func encoderLayoutCrops(crops []stitch.TeaserCrop) []ffmpeg.LayoutCrop {
	out := make([]ffmpeg.LayoutCrop, len(crops))
	for i, crop := range crops {
		out[i] = ffmpeg.LayoutCrop{X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height}
	}
	return out
}

func encoderCrops(in []stitch.CameraCrop) crops.CropArray {
	if len(in) == 0 {
		return nil
	}
	out := make(crops.CropArray, len(in))
	for i, c := range in {
		// Stitch stores the top-left corner. Cut's encoder crop uses its center.
		out[i] = crops.Crop{ID: c.ID, Name: c.Name, AspectRatio: c.AspectRatio,
			X: c.X + c.Width/2, Y: c.Y + c.Height/2, Width: c.Width, Height: c.Height}
	}
	return out
}

func encoderShots(in []stitch.CameraShot) crops.ShotList {
	if len(in) == 0 {
		return nil
	}
	out := make(crops.ShotList, len(in))
	for i, s := range in {
		shot := crops.Shot{CropID: s.CropID, Start: s.Start, End: s.End}
		if s.TransitionOut != nil {
			tr := crops.ShotTransition{Type: s.TransitionOut.Type, Duration: s.TransitionOut.Duration}
			shot.TransitionOut = &tr
		}
		out[i] = shot
	}
	return out
}

// inputRelativeShots converts clip-relative shot times to the already-trimmed
// stitch input (0 = segment -ss / SourceIn). Shots before the in-point or
// past duration are dropped; transitions are clamped below shot duration.
func inputRelativeShots(shots crops.ShotList, clipStartUS int64, sourceInSec, durationSec float64) (crops.ShotList, error) {
	if len(shots) == 0 || durationSec <= 0 {
		return nil, nil
	}
	cameraShots := make([]stitch.CameraShot, len(shots))
	cropList := make([]stitch.CameraCrop, 0, len(shots))
	for i, shot := range shots {
		cameraShots[i] = stitch.CameraShot{CropID: shot.CropID, Start: shot.Start, End: shot.End}
		if shot.TransitionOut != nil {
			tr := stitch.CameraShotTransition{Type: shot.TransitionOut.Type, Duration: shot.TransitionOut.Duration}
			cameraShots[i].TransitionOut = &tr
		}
		cropList = append(cropList, stitch.CameraCrop{ID: shot.CropID})
	}
	spans, err := stitch.ResolveCameraSpans(cameraShots, cropList, clipStartUS, int64(math.Round(sourceInSec*1e6)), int64(math.Round(durationSec*1e6)), 0)
	if err != nil {
		return nil, err
	}
	out := make(crops.ShotList, 0, len(spans))
	for _, span := range spans {
		s := crops.Shot{CropID: span.Crop.ID, Start: float64(span.StartUS) / 1e6, End: float64(span.EndUS) / 1e6}
		if span.TransitionOut != nil {
			s.TransitionOut = &crops.ShotTransition{Type: span.TransitionOut.Type, Duration: span.TransitionOut.Duration}
		}
		out = append(out, s)
	}
	return out, nil
}

// encoderMulticam returns crops/shots for ffmpeg.Segment. Multicam wins over
// teaser Layout: when any visible shot remains, layout is cleared.
func encoderMulticam(raw stitchSegmentJSON, sourceInSec, durationSec float64) (crops.CropArray, crops.ShotList, *ffmpeg.Layout, error) {
	layout := encoderLayout(raw.Layout)
	if len(raw.Shots) == 0 || len(raw.Crops) == 0 {
		return nil, nil, layout, nil
	}
	if rate := segmentPlaybackSpeed(raw); rate > 0 {
		durationSec *= rate
	}
	shots, err := inputRelativeShots(raw.Shots, raw.ClipStartUS, sourceInSec, durationSec)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resolve multicam shots: %w", err)
	}
	if len(shots) == 0 {
		return nil, nil, layout, nil
	}
	return append(crops.CropArray(nil), raw.Crops...), shots, nil, nil
}

// layoutPieces splits one stitch segment at layout keyframes.
// Each piece carries a static layout. A nil layout or a layout with no
// keyframes stays one piece. Shot lists still clear the layout before this runs.
func layoutPieces(base ffmpeg.Segment, layout *ffmpeg.Layout) []ffmpeg.Segment {
	copyFilters := func(s ffmpeg.Segment) ffmpeg.Segment {
		s.VideoFilters = append([]string(nil), s.VideoFilters...)
		s.AudioFilters = append([]string(nil), s.AudioFilters...)
		return s
	}
	if layout == nil || len(layout.Keyframes) == 0 {
		piece := copyFilters(base)
		if layout != nil {
			l := *layout
			l.Keyframes = nil
			l.Crops = append([]ffmpeg.LayoutCrop(nil), layout.Crops...)
			piece.Layout = &l
		}
		return []ffmpeg.Segment{piece}
	}
	spans := ffmpeg.SplitLayout(layout, base.Duration.Seconds())
	if len(spans) <= 1 {
		piece := copyFilters(base)
		if len(spans) == 1 {
			l := spans[0].Layout
			piece.Layout = &l
		}
		return []ffmpeg.Segment{piece}
	}
	out := make([]ffmpeg.Segment, 0, len(spans))
	for _, span := range spans {
		piece := copyFilters(base)
		piece.Start = base.Start + time.Duration(span.At*float64(time.Second))
		piece.Duration = time.Duration(span.Duration * float64(time.Second))
		l := span.Layout
		piece.Layout = &l
		out = append(out, piece)
	}
	used := time.Duration(0)
	for i := 0; i < len(out)-1; i++ {
		used += out[i].Duration
	}
	if tail := base.Duration - used; tail > 0 {
		out[len(out)-1].Duration = tail
	}
	return out
}
