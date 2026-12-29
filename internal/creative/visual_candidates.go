package creative

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/poster"
)

func init() {
	register("visual_candidates", "Contact sheet of up to 12 indexed detections from archive video_id. Optional person_id, start_us, duration_us (default 60s, up to 600s). Feed a returned source_id, at_us and crop to visual_capture after review.", false, visualCandidates)
}

func visualFaceCrop(row *db.ListVideoFacesRow) []float64 {
	w, h := int(row.Width), int(row.Height)
	if w <= 0 || h <= 0 {
		return nil
	}
	box, ok := poster.ParseFaceBox(row.Box, w, h)
	if !ok || box.W < 1 || box.H < 1 {
		return nil
	}
	// Keep some context for expressions and hair.
	x0, y0 := max(0, box.X-box.W/3), max(0, box.Y-box.H/2)
	x1, y1 := min(w, box.X+box.W+box.W/3), min(h, box.Y+box.H+box.H/3)
	if x1 <= x0 || y1 <= y0 {
		return nil
	}
	return []float64{float64(x0) / float64(w), float64(y0) / float64(h), float64(x1-x0) / float64(w), float64(y1-y0) / float64(h)}
}

func visualCandidates(ctx context.Context, s Service, _ Project, a map[string]any) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	id := vstr(a, "video_id")
	path, err := s.Source(ctx, Project{}, id)
	if err != nil {
		return Result{}, err
	}
	video, err := projectID(id)
	if err != nil {
		return Result{}, err
	}
	start, duration := vnum(a, "start_us")/1e6, vnum(a, "duration_us")/1e6
	if duration == 0 {
		duration = 60
	}
	if start < 0 || start > 1e7 || duration <= 0 || duration > 600 {
		return Result{}, errors.New("use a nonnegative start and up to 600 seconds")
	}
	end := start + duration
	params := &db.ListVideoFacesParams{VideoID: video, StartTs: &start, EndTs: &end, PageLimit: 96}
	if person := vstr(a, "person_id"); person != "" {
		params.PersonID, err = projectID(person)
		if err != nil {
			return Result{}, errors.New("invalid person ID")
		}
	}
	rows, err := s.DB.Queries(ctx).ListVideoFaces(ctx, params)
	if err != nil {
		return Result{}, err
	}
	var times []float64
	var chosen []*db.ListVideoFacesRow
	for _, row := range rows {
		if row == nil || !row.Eligible || visualFaceCrop(row) == nil {
			continue
		}
		times = append(times, row.SampleTs)
		chosen = append(chosen, row)
		if len(chosen) == 12 {
			break
		}
	}
	if len(times) == 0 {
		return Result{}, errors.New("no eligible indexed detections in this range, try another time or draw a crop")
	}
	batch, err := frames.Default.Get(ctx, frames.Asset{ID: id, File: path, Directory: filepath.Dir(path)}, times, "detail", 1280)
	if err != nil {
		return Result{}, err
	}
	var cells []frames.Frame
	var candidates []map[string]any
	for n, frame := range batch {
		if frame.Error != "" {
			continue
		}
		row := chosen[n]
		c := visualFaceCrop(row)
		img, e := frames.CropJPEG(frame.JPEG, c[0], c[1], c[2], c[3])
		if e != nil {
			continue
		}
		frame.JPEG = img
		frame.Source = fmt.Sprint(n)
		cells = append(cells, frame)
		candidate := map[string]any{"source_id": id, "at_us": int64(math.Round(row.SampleTs * 1e6)), "crop": c, "observation_id": row.ID.String(), "detection_score": row.Score}
		if row.PersonID.Valid {
			candidate["person_id"] = row.PersonID.String()
		}
		candidates = append(candidates, candidate)
	}
	if len(cells) == 0 {
		return Result{}, errors.New("could not extract candidate frames")
	}
	sheet, _, err := frames.ContactSheet(cells, true)
	return Result{Value: candidates, Media: sheet, MIME: "image/jpeg"}, err
}
