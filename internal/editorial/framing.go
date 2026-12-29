package editorial

import (
	"errors"
	"math"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// A single observation uses project time but coordinates on the original,
// uncropped recording. It never establishes visibility throughout a shot.
type observedBox struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
	Time    *int64  `json:"time_us,omitempty"`
	Segment string  `json:"segment_id,omitempty"`
	Pane    *int    `json:"pane,omitempty"`
}

func measureSubject(tl stitch.Timeline, box observedBox, start, end int64, dimensions func(string) (stitch.SourceDimensions, error)) (M, error) {
	at := start
	if box.Time != nil {
		at = *box.Time
	}
	if at < start || at >= end || box.X < 0 || box.Y < 0 || box.Width <= 0 || box.Height <= 0 || box.X+box.Width > 1+1e-9 || box.Y+box.Height > 1+1e-9 {
		return nil, errors.New("subject_box needs a normalized source rectangle and time_us inside the observation")
	}
	var seg *stitch.TimelineSegment
	for i := range tl.Segments {
		s := &tl.Segments[i]
		if s.StartUS <= at && at < s.EndUS && (box.Segment == "" || box.Segment == s.ID) {
			if seg != nil {
				return nil, errors.New("choose subject_box.segment_id for the transition")
			}
			seg = s
		}
	}
	if seg == nil || seg.VideoID == "" {
		return nil, errors.New("choose a frame mapped to a source video")
	}
	rate := seg.SourceRate
	if rate <= 0 {
		rate = 1
	}
	out := M{"scope": "source_frame", "classification": "unchecked", "subject_box": box, "time_us": at, "video_id": seg.VideoID, "segment_id": seg.ID, "source_time_us": seg.SourceInUS + int64(math.Round(float64(at-seg.StartUS)*rate))}
	var panes []stitch.TimelinePane
	fit := "cover"
	var lo, hi int64
	if len(seg.CameraSpans) > 0 {
		for _, span := range seg.CameraSpans {
			if at >= span.StartUS && at < span.EndUS {
				panes, lo, hi = span.Panes, span.StartUS, span.EndUS
				break
			}
		}
	} else if len(seg.LayoutSpans) > 0 {
		for _, span := range seg.LayoutSpans {
			if at >= span.StartUS && at < span.EndUS {
				panes, lo, hi = span.Panes, span.StartUS, span.EndUS
				if span.Layout != nil {
					if span.Layout.Fit == "contain" || span.Layout.Mode == "preserve_scene" {
						fit = "contain"
					}
					out["layout"] = span.Layout.Mode
				}
				break
			}
		}
	} else {
		panes = []stitch.TimelinePane{{Width: 1, Height: 1, Crop: stitch.TeaserCrop{Width: 1, Height: 1}}}
		lo, hi, fit = seg.StartUS, seg.EndUS, "contain"
	}
	if len(panes) == 0 {
		return out, nil
	}
	i := 0
	if box.Pane != nil {
		i = *box.Pane
	} else if len(panes) > 1 {
		return nil, errors.New("choose a zero-based subject_box.pane for the speaker")
	}
	if i < 0 || i >= len(panes) {
		return nil, errors.New("subject_box.pane is outside this layout")
	}
	pane := panes[i]
	crop := pane.Crop
	out["span_start_us"], out["span_end_us"], out["pane"], out["crop"], out["fit"] = lo, hi, i, crop, fit
	l, t, r, b := crop.X, crop.Y, crop.X+crop.Width, crop.Y+crop.Height
	exact := true
	if fit == "cover" {
		d, err := dimensions(seg.VideoID)
		if err != nil {
			return nil, err
		}
		if d.Width > 0 && d.Height > 0 {
			aspect := float64(tl.Width) * pane.Width / (float64(tl.Height) * pane.Height)
			if pane.Anchor == "bottom-right" {
				aspect = float64(d.Width) * crop.Width / (float64(d.Height) * crop.Height)
			}
			place, err := ffmpeg.ResolveCropPlacement(d.Width, d.Height, crop.X, crop.Y, crop.Width, crop.Height, aspect, fit)
			if err != nil {
				return nil, err
			}
			l, t = math.Max(l, -place.Left/place.Width), math.Max(t, -place.Top/place.Height)
			r, b = math.Min(r, (1-place.Left)/place.Width), math.Min(b, (1-place.Top)/place.Height)
		} else {
			exact = false
			out["limitation"] = "No source dimensions. The requested crop gives only an upper bound on visibility."
		}
	}
	frac := math.Max(0, math.Min(r, box.X+box.Width)-math.Max(l, box.X)) / box.Width * (math.Max(0, math.Min(b, box.Y+box.Height)-math.Max(t, box.Y)) / box.Height)
	if exact {
		out["visible_rect"] = stitch.TeaserCrop{X: l, Y: t, Width: r - l, Height: b - t}
		out["visible_fraction"] = math.Min(1, frac)
	} else {
		out["maximum_visible_fraction"] = math.Min(1, frac)
	}
	switch {
	case frac <= 1e-9:
		out["classification"] = "outside"
	case frac < 1-1e-9:
		out["classification"] = "clipped"
	case exact:
		out["classification"] = "inside"
	}
	return out, nil
}

func (r *request) sourceDimensions(video string) (stitch.SourceDimensions, error) {
	v, err := r.q.GetVideoByID(r, id(video))
	if err != nil {
		return stitch.SourceDimensions{}, err
	}
	if v.ProbeData != nil {
		if streams := v.ProbeData.VideoStreams(); len(streams) > 0 {
			return stitch.SourceDimensions{Width: int(streams[0].Width), Height: int(streams[0].Height)}, nil
		}
	}
	return stitch.SourceDimensions{}, nil
}
