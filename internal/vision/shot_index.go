package vision

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/frames"
)

type shotSlot struct {
	index    int
	time     float64
	copyFrom int
}

func classifyShotBatch(base int, times []float64, outside []int, actions []SampleAction) (detects, copies []shotSlot) {
	live := make([]bool, len(times))
	for _, idx := range outside {
		if idx >= 0 && idx < len(live) {
			live[idx] = true
		}
	}
	for i, t := range times {
		if !live[i] {
			continue
		}
		grid := base + i
		slot := shotSlot{index: grid, time: t, copyFrom: -1}
		if grid >= 0 && grid < len(actions) {
			switch actions[grid].Kind {
			case ActionSkip:
				continue
			case ActionCopy:
				if actions[grid].Source >= 0 && actions[grid].Source < grid {
					slot.copyFrom = actions[grid].Source
					copies = append(copies, slot)
					continue
				}
			}
		}
		detects = append(detects, slot)
	}
	return detects, copies
}

func shotCursor(start, end, interval float64, base, batch, total int, zones []deadzone.Span) (int32, bool) {
	cursor := deadzone.NextGridOutside(start, end, interval, base+batch, zones)
	done := cursor >= total || len(sampleTimes(start, end, interval, cursor, 1)) == 0
	return int32(cursor), done
}

func indexFaceScenes(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, c *Client, asset frames.Asset, fingerprint string, setID pgtype.UUID, samples []faceSceneSample, cursor int, done bool) error {
	var fs []frames.Frame
	var ids []string
	var images [][]byte
	var indexes []int
	times := make([]float64, len(samples))
	for i, sample := range samples {
		times[i] = sample.time
	}
	shots, err := frames.Default.SampleShots(ctx, asset, times)
	if err != nil {
		return err
	}
	for i, sample := range samples {
		frame := shots[i]
		if frame.Error != "" {
			return fmt.Errorf("waiting_assets: no usable face frame at %.3fs", sample.time)
		}
		// On variable-frame-rate media the next decoded PTS can land beyond the shot or in a skip range.
		if frame.Sample >= sample.end {
			continue
		}
		fs = append(fs, frame)
		ids = append(ids, strconv.Itoa(sample.index))
		images = append(images, frame.JPEG)
		indexes = append(indexes, sample.index)
	}
	var results []BatchItem
	if len(images) > 0 {
		var err error
		results, err = c.BatchFaces(ctx, ids, images)
		if err != nil {
			return err
		}
		if len(results) != len(fs) {
			return fmt.Errorf("vision returned %d face results for %d frames", len(results), len(fs))
		}
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return err
	}
	if frames.MediaFingerprint(asset) != fingerprint {
		return fmt.Errorf("media changed during face indexing; retry against the current asset")
	}
	for i, result := range results {
		if err = saveFaceDetect(ctx, q, asset, fingerprint, setID, indexes[i], fs[i], result, ids[i]); err != nil {
			return err
		}
	}
	status := "processing"
	if done {
		status = "succeeded"
	}
	if err = publishFaceProgress(ctx, q, setID, int32(cursor), status); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if !done {
		return ErrYield
	}
	return finishFaceIndex(ctx, dbc, job, setID, job.ModelDigest)
}

func saveFaceDetect(ctx context.Context, q *db.Queries, asset frames.Asset, fingerprint string, setID pgtype.UUID, grid int, f frames.Frame, result BatchItem, id string) error {
	if result.ID != id {
		return fmt.Errorf("vision returned mismatched face sample ID %q", result.ID)
	}
	if len(result.Error) > 0 && string(result.Error) != "null" {
		return fmt.Errorf("face sample %s: %s", result.ID, result.Error)
	}
	if result.Result.Width != 0 && result.Result.Width != f.Width || result.Result.Height != 0 && result.Result.Height != f.Height {
		return fmt.Errorf("face sample %s dimensions differ from extracted frame", result.ID)
	}
	for j, det := range result.Result.Faces {
		b := det.Box
		x1, ok1 := b["x1"]
		y1, ok2 := b["y1"]
		x2, ok3 := b["x2"]
		y2, ok4 := b["y2"]
		if !ok1 || !ok2 || !ok3 || !ok4 || math.IsNaN(det.Score) || math.IsInf(det.Score, 0) || det.Score < .7 || det.Score > 1 || x1 < 0 || y1 < 0 || x2 <= x1 || y2 <= y1 || x2 > f.Width || y2 > f.Height {
			return fmt.Errorf("invalid face detection geometry or score")
		}
		vector, err := Normalize(det.Embedding)
		if err != nil {
			return err
		}
		box, err := json.Marshal(b)
		if err != nil {
			return err
		}
		eligible := x2-x1 >= 32 && y2-y1 >= 32
		if err = q.SaveFaceObservation(ctx, &db.SaveFaceObservationParams{SetID: setID, SampleIndex: int32(grid), FaceIndex: int32(j), SampleTs: f.Sample, FrameRef: f.Reference, Width: int32(f.Width), Height: int32(f.Height), Box: box, Score: det.Score, Eligible: eligible, Embedding: vector}); err != nil {
			return err
		}
		if err = frames.StoreFacePreview(asset, fingerprint, setID.String(), int32(grid), int32(j), box, f.Width, f.Height, f.JPEG); err != nil {
			return fmt.Errorf("prepare face preview: %w", err)
		}
	}
	return nil
}

func indexVisualShots(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, c *Client, asset frames.Asset, fingerprint string, setID pgtype.UUID, start, end, interval float64, zones []deadzone.Span, base int, times []float64, outside []int, total int, actions []SampleAction) error {
	detects, copies := classifyShotBatch(base, times, outside, actions)
	fs, err := sampleVisualDetects(ctx, asset, interval, detects)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(fs))
	images := make([][]byte, 0, len(fs))
	kept := make([]int, 0, len(fs))
	assetError := ""
	for i, frame := range fs {
		if frame.Error != "" {
			if assetError == "" {
				assetError = frame.Error
			}
			continue
		}
		ids = append(ids, strconv.Itoa(detects[i].index))
		images = append(images, frame.JPEG)
		kept = append(kept, i)
	}
	if len(detects) > 0 && len(images) == 0 && len(copies) == 0 {
		if assetError == "" {
			assetError = "no usable frames in this batch"
		}
		return fmt.Errorf("waiting_assets: %s", assetError)
	}
	var results []BatchItem
	if len(images) > 0 {
		results, err = c.Batch(ctx, ids, images)
		if err != nil {
			return err
		}
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return err
	}
	if frames.Fingerprint(asset) != fingerprint {
		return fmt.Errorf("assets changed during indexing; retry against the new assets")
	}
	for i, result := range results {
		if len(result.Error) > 0 && string(result.Error) != "null" {
			return fmt.Errorf("vision sample %s: %s", result.ID, result.Error)
		}
		frame := fs[kept[i]]
		vector, normErr := Normalize(result.Result.CLIP)
		if normErr != nil {
			return normErr
		}
		if err = q.SaveVisualEmbedding(ctx, &db.SaveVisualEmbeddingParams{SetID: setID, SampleIndex: int32(detects[kept[i]].index), SampleTs: frame.Sample, FrameRef: frame.Reference, Embedding: vector}); err != nil {
			return err
		}
	}
	for _, slot := range copies {
		if err = q.CopyVisualEmbedding(ctx, &db.CopyVisualEmbeddingParams{SetID: setID, SampleIndex: int32(slot.index), SampleTs: slot.time, SourceIndex: int32(slot.copyFrom)}); err != nil {
			return err
		}
	}
	cursor, done := shotCursor(start, end, interval, base, len(times), total, zones)
	status := "processing"
	if done {
		status = "succeeded"
		assetError = ""
	}
	if status == "succeeded" {
		if err = q.RetireVisualIndexes(ctx, setID); err != nil {
			return err
		}
	}
	if err = q.AdvanceVisualIndex(ctx, &db.AdvanceVisualIndexParams{ID: setID, NextSample: cursor, Status: status, Error: assetError}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if status != "succeeded" {
		return ErrYield
	}
	return nil
}

func sampleVisualDetects(ctx context.Context, asset frames.Asset, interval float64, slots []shotSlot) ([]frames.Frame, error) {
	out := make([]frames.Frame, 0, len(slots))
	for _, slot := range slots {
		part, err := extractIndexFrames(ctx, asset, []float64{slot.time}, interval)
		if err != nil {
			return nil, err
		}
		if len(part) == 0 {
			return nil, fmt.Errorf("waiting_assets: visual sample count 0, want 1")
		}
		out = append(out, part[0])
	}
	return out, nil
}
