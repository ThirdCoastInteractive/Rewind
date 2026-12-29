package stitch

import (
	"context"
	"math"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// faceIndexInterval is how often the face index writer stores a sample.
// ListVideoFaces does not return that interval, so coverage uses the same
// five-second spacing the writer uses.
const faceIndexInterval = 5.0

// faceObservationWindow is half that spacing. A sample at the midpoint of
// two stored observations is 2.5 seconds from each, and that sample counts.
// A farther sample stays unchecked. It is missing evidence, not a framing failure.
const faceObservationWindow = faceIndexInterval / 2

// Cached coverage is conservative: a missing sample is unchecked, not a pass.
// A face outside a non-screen crop is a framing failure. Frames remain scoped
// to their source interval and rendered layout span. A pass means stored
// source-frame boxes at indexed times fall inside the crop. It does not
// identify the speaker and it does not prove the encoded picture.
func VisualCoverage(ctx context.Context, q *db.Queries, doc Document, analyze bool) map[string]any {
	out := map[string]any{"status": "unchecked", "spans": []map[string]any{}, "method": "cached_face_observations"}
	if q == nil {
		return out
	}
	timeline, err := ProjectTimeline(doc, nil)
	if err != nil {
		out["status"] = "failed"
		return out
	}
	results := []map[string]any{}
	overall := "passed"
	for _, seg := range timeline.Segments {
		if seg.VideoID == "" {
			continue
		}
		var id pgtype.UUID
		err := id.Scan(seg.VideoID)
		if err != nil {
			overall = "failed"
			continue
		}
		start, end := float64(seg.SourceInUS)/1e6, float64(seg.SourceOutUS)/1e6
		queryStart, queryEnd := faceLookupWindow(start, end)
		rows, err := q.ListVideoFaces(ctx, &db.ListVideoFacesParams{VideoID: id, StartTs: &queryStart, EndTs: &queryEnd, PageLimit: 512})
		if err != nil {
			rows = nil
		}
		spans := seg.LayoutSpans
		if len(seg.CameraSpans) > 0 {
			spans = nil
			for _, camera := range seg.CameraSpans {
				spans = append(spans, TimelineLayoutSpan{StartUS: camera.StartUS, EndUS: camera.EndUS, SourceStartUS: seg.SourceInUS + camera.StartUS - seg.StartUS, SourceEndUS: seg.SourceInUS + camera.EndUS - seg.StartUS, Panes: camera.Panes})
			}
		}
		if len(spans) == 0 {
			spans = []TimelineLayoutSpan{{StartUS: seg.StartUS, EndUS: seg.EndUS, SourceStartUS: seg.SourceInUS, SourceEndUS: seg.SourceOutUS}}
		}
		for _, span := range spans {
			status := "passed"
			fit := "cover"
			if span.Layout != nil && span.Layout.Fit != "" {
				fit = span.Layout.Fit
			}
			lo, hi := float64(span.SourceStartUS)/1e6, float64(span.SourceEndUS)/1e6
			samples := visualSampleTimes(lo, hi, analyze)
			if len(span.Panes) == 0 || len(samples) == 0 {
				status = "unchecked"
			}
			for _, at := range samples {
				nearest := math.Inf(1)
				sample := []*db.ListVideoFacesRow{}
				for _, r := range rows {
					if r == nil || r.Score < .7 {
						continue
					}
					distance := math.Abs(r.SampleTs - at)
					if distance < nearest-0.0001 {
						nearest = distance
						sample = nil
					}
					if math.Abs(distance-nearest) < .0001 {
						sample = append(sample, r)
					}
				}
				if !faceObservationCovers(nearest) || len(sample) == 0 {
					if status != "failed" {
						status = "unchecked"
					}
					continue
				}
				used := map[int]bool{}
				for _, pane := range span.Panes {
					if pane.Crop.Name == "screen" {
						continue
					}
					visible := false
					for faceIndex, r := range sample {
						if !used[faceIndex] && FaceVisibleInPane(r, pane, fit, doc.Width, doc.Height) {
							used[faceIndex] = true
							visible = true
							break
						}
					}
					if !visible {
						status = "failed"
					}
				}
			}
			if status == "failed" {
				overall = "failed"
			} else if status == "unchecked" && overall != "failed" {
				overall = "unchecked"
			}
			results = append(results, map[string]any{"segment_id": seg.ID, "start_us": span.StartUS, "end_us": span.EndUS, "status": status, "samples_required": len(samples)})
		}
	}
	if len(results) == 0 {
		overall = "unchecked"
	}
	out["status"] = overall
	out["spans"] = results
	if note := visualCoverageNote(overall); note != "" {
		out["note"] = note
	}
	return out
}

// faceLookupWindow includes the stored samples just outside a cut. The face
// index lands on a five-second grid, and a cut often starts a fraction of a
// second after one of those samples. A query clipped to the cut hides that
// sample, so the opening frame looks unchecked even though the observation
// is within 2.5 seconds.
func faceLookupWindow(start, end float64) (float64, float64) {
	lo := start - faceObservationWindow
	if math.IsNaN(lo) || lo < 0 {
		lo = 0
	}
	hi := end + faceObservationWindow
	if math.IsNaN(hi) {
		hi = end
	}
	return lo, hi
}

// faceObservationCovers reports whether the nearest stored face observation
// is close enough to stand in for this sample. Exactly 2.5 seconds counts.
func faceObservationCovers(nearest float64) bool {
	return !math.IsNaN(nearest) && !math.IsInf(nearest, 0) && nearest <= faceObservationWindow
}

// visualCoverageNote distinguishes a confirmed framing problem from missing
// stored evidence. Passed coverage has no note.
func visualCoverageNote(status string) string {
	switch status {
	case "failed":
		return "A stored face box falls outside a non-screen crop. That is a framing failure, not missing evidence. Change the layout, then export. This check reads stored face observations and does not create observations. A pass means indexed source-frame boxes fall inside the crop. It does not identify the speaker or prove the encoded picture."
	case "passed":
		return ""
	default:
		return "No stored face observation is within 2.5 seconds of a layout sample. That is missing evidence, not a framing failure. The face index stores samples about every 5 seconds. Export again repeats this stored check and does not create observations. Check the same export again after an observation exists within 2.5 seconds. A pass means indexed source-frame boxes fall inside the crop. It does not identify the speaker or prove the encoded picture."
	}
}

// visualSampleTimes is one observation per second, plus a sample at the end
// of the span. A long analyzed span steps up so the span stays near 180
// samples. A stored face counts when it is within half of the five-second
// face index of the sample.
func visualSampleTimes(lo, hi float64, analyze bool) []float64 {
	if !(hi > lo) || math.IsNaN(lo) || math.IsNaN(hi) || math.IsInf(lo, 0) || math.IsInf(hi, 0) {
		return nil
	}
	step := 1.0
	if analyze {
		const maxSamples = 180
		if span := hi - lo; span > float64(maxSamples) {
			step = span / float64(maxSamples)
		}
	}
	samples := make([]float64, 0, int((hi-lo)/step)+2)
	for at := lo; at < hi; at += step {
		samples = append(samples, at)
	}
	return append(samples, math.Max(lo, hi-0.04))
}

func FaceVisibleInPane(face *db.ListVideoFacesRow, pane TimelinePane, fit string, width, height int) bool {
	if pane.Fit != "" {
		fit = pane.Fit
	}
	if face == nil || face.Width <= 0 || face.Height <= 0 || pane.Width <= 0 || pane.Height <= 0 {
		return false
	}
	box, ok := poster.ParseFaceBox(face.Box, int(face.Width), int(face.Height))
	if !ok {
		return false
	}
	crop := pane.Crop
	placement, err := ffmpeg.ResolveCropPlacement(int(face.Width), int(face.Height), crop.X, crop.Y, crop.Width, crop.Height, float64(width)*pane.Width/(float64(height)*pane.Height), fit)
	if err != nil {
		return false
	}
	x1, y1 := float64(box.X)/float64(face.Width), float64(box.Y)/float64(face.Height)
	x2, y2 := float64(box.X+box.W)/float64(face.Width), float64(box.Y+box.H)/float64(face.Height)
	return x1 >= crop.X && x2 <= crop.X+crop.Width && y1 >= crop.Y && y2 <= crop.Y+crop.Height && placement.Left+x1*placement.Width >= -1e-6 && placement.Left+x2*placement.Width <= 1+1e-6 && placement.Top+y1*placement.Height >= -1e-6 && placement.Top+y2*placement.Height <= 1+1e-6
}
