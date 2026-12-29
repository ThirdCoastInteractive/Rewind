package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/observability"
)

// The open capture has no final media fingerprint. Only read this interval
// of transcript evidence and speaker turns belonging to its recording.
func liveContextTimeline(ctx context.Context, q *db.Queries, window contextwindow.LiveChunk, job *db.MlJob, v *db.Video, tr *db.VideoTranscript) (*analysistimeline.Timeline, error) {
	cues, _, hash, err := window.Evidence(v, tr)
	if err != nil {
		return nil, err
	}
	if hash == "" || hash != job.TranscriptHash {
		return nil, mlcore.ErrSuperseded
	}
	tl := &analysistimeline.Timeline{Fingerprint: window.Input()}
	if diarize.Enabled(ctx) && v.VideoPath != nil {
		row, err := q.GetSpeakerTurns(ctx, v.ID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if row != nil && row.SourceFingerprint == diarize.LiveFingerprint(*v.VideoPath) {
			var turns []diarize.Turn
			if err = json.Unmarshal(row.Turns, &turns); err != nil {
				return nil, err
			}
			for _, t := range turns {
				if t.End > float64(window.Start) && t.Start < float64(window.End) {
					tl.Turns = append(tl.Turns, analysistimeline.Turn{Start: t.Start, End: t.End, Speaker: t.Speaker, Pooled: t.Pooled})
				}
			}
		}
	}
	index := analysistimeline.NewSpeakerIndex(tl.Turns)
	for i, cue := range cues {
		c := index.Attribute(cue)
		// Local IDs are independent of missing earlier transcript ranges.
		// Convert to recording-wide IDs under the publication lock.
		c.ID = i + 1
		tl.Cues = append(tl.Cues, c)
	}
	return tl, analysistimeline.Validate(tl)
}

// Only cue-backed windows belong to this interval. A timestamp supplied by
// the model without a valid cue could otherwise land in another live batch.
func liveWindows(windows []mlcore.Window, cues []analysistimeline.Cue, ids []int) []mlcore.Window {
	out := make([]mlcore.Window, 0, len(windows))
	for _, w := range windows {
		if w.CueStart < 1 || w.CueStart > len(cues) {
			continue
		}
		if w.CueEnd < w.CueStart || w.CueEnd > len(cues) {
			w.CueEnd = w.CueStart
		}
		w.Start, w.End = cues[w.CueStart-1].Start, cues[w.CueEnd-1].End
		w.CueStart, w.CueEnd = ids[w.CueStart-1], ids[w.CueEnd-1]
		w.Shorts = liveWindows(w.Shorts, cues, ids)
		out = append(out, w)
	}
	return out
}

func publishLiveContext(ctx context.Context, window contextwindow.LiveChunk, b contextChunkBatch) (err error) {
	ctx, end := observability.Start(ctx, "dvr.context.publish", attribute.String("video.id", uuidString(b.video.ID)),
		attribute.Int("dvr.start_s", window.Start), attribute.Int("dvr.end_s", window.End), attribute.Int("dvr.turns", len(b.timeline.Turns)))
	defer func() { end(err) }()
	q, tx, err := b.dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: b.job.ID, LeaseToken: b.job.LeaseToken}); err != nil {
		return leaseLost(err)
	}
	if _, err = q.LockVideoForContext(ctx, b.video.ID); err != nil {
		return err
	}
	if err = q.LockTranscriptForContext(ctx, b.video.ID); err != nil {
		return err
	}
	v, err := q.GetVideoByID(ctx, b.video.ID)
	if err != nil {
		return err
	}
	tr, err := q.GetVideoTranscript(ctx, b.video.ID)
	if err != nil {
		return err
	}
	_, ids, hash, err := window.Evidence(v, tr)
	if err != nil {
		return err
	}
	if hash != b.transcriptHash || len(ids) != len(b.timeline.Cues) {
		return mlcore.ErrSuperseded
	}

	skip, err := deadzone.Spans(ctx, q, b.video.ID)
	if err != nil {
		return err
	}
	b.windows = clipReconciledWindows(liveWindows(b.windows, b.timeline.Cues, ids), skip)
	if len(b.windows) == 0 {
		return fmt.Errorf("no grounded live windows for %d-%d", window.Start, window.End)
	}
	if err = q.MarkReplacedLiveContextStale(ctx, &db.MarkReplacedLiveContextStaleParams{
		VideoID: b.video.ID, ExceptSetID: b.setID, InputHash: window.Input(), StartTs: float64(window.Start), EndTs: float64(window.End),
	}); err != nil {
		return err
	}
	parents, shorts, err := insertContextChunkWindows(ctx, q, b)
	if err != nil {
		return err
	}
	if len(parents) == 0 {
		return fmt.Errorf("live context yielded no usable windows")
	}
	metrics := mustJSON(map[string]any{"live": true, "start": window.Start, "end": window.End, "model": b.modelName,
		"windows": len(parents), "shorts": len(shorts), "turns": len(b.timeline.Turns), "cues": len(ids)})
	if err = q.UpdateContextWindowSet(ctx, &db.UpdateContextWindowSetParams{ID: b.setID, Status: "succeeded", Metrics: metrics}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("dvr.windows", len(parents)), attribute.Int("dvr.shorts", len(shorts)))
	slog.Info("published live context", "video_id", uuidString(b.video.ID), "start", window.Start, "end", window.End,
		"windows", len(parents), "shorts", len(shorts), "turns", len(b.timeline.Turns))
	return nil
}
