package encode

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Audit one failed preflight at a time. A missing measurement goes
// through the bounded background queue, never a blocking inference on a DB
// connection. A successful recovery is recorded durably in the job history.
func watchStoppedTimings(ctx context.Context, dbc *db.DatabaseConnection) {
	cooling := map[pgtype.UUID]time.Time{}
	tick := time.NewTimer(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			before := len(cooling)
			if err := checkStoppedTiming(ctx, dbc, cooling); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "check stopped export timings", "error", err)
			}
			if len(cooling) > before {
				tick.Reset(15 * time.Second)
			} else {
				// Complete the pass before revisiting a pending export.
				// Otherwise eight large projects can starve the ninth.
				for id, until := range cooling {
					if !now.Before(until) {
						delete(cooling, id)
					}
				}
				if len(cooling) < before {
					tick.Reset(time.Second)
				} else {
					tick.Reset(time.Minute)
				}
			}
		}
	}
}

func checkStoppedTiming(parent context.Context, dbc *db.DatabaseConnection, cooling map[pgtype.UUID]time.Time) (err error) {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	ctx, end := observability.Start(ctx, "export.timing.catchup")
	defer func() { end(err) }()
	conn, err := dbc.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	q := db.New(conn)
	const key int64 = 0x65787074696d65
	ok, err := q.TryAdvisoryLock(ctx, key)
	if err != nil || !ok {
		return err
	}
	defer func() { _, _ = q.AdvisoryUnlock(context.Background(), key) }()
	skip := make([]pgtype.UUID, 0, len(cooling))
	for id := range cooling {
		skip = append(skip, id)
	}
	row, err := q.NextStoppedTimingExport(ctx, &db.NextStoppedTimingExportParams{Cooling: skip})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	cooling[row.ID] = time.Now().Add(15 * time.Minute)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(attribute.String("job.id", row.ID.String()), attribute.String("job.video_id", row.VideoID.String()))
	var r CensorResult
	var opt censor.Options
	if json.Unmarshal(row.CensorResult, &r) != nil || json.Unmarshal([]byte(row.CensorOptions), &opt) != nil || !opt.Enabled {
		return nil
	}
	words := disputedTimings(r, row.VideoID.String())
	if len(words) == 0 {
		return nil
	}
	span.SetAttributes(attribute.Int("timing.disputed", len(words)))
	transcript, err := q.GetVideoTranscript(ctx, row.VideoID)
	if err != nil {
		return err
	}
	if transcript.ID != row.TranscriptID || !transcript.UpdatedAt.Time.Equal(row.TranscriptAt.Time) {
		return nil
	}
	source := wordalign.OpenMeasurements(row.VideoPath, language.Tag(transcript.Lang).String())
	if source == nil {
		return nil
	}
	cues, err := censor.LoadRich(transcript.Cues)
	if err != nil {
		return err
	}
	opt.Normalize()
	var evidence, original []censor.RichCue
	ctx = wordalign.ExportMeasurements(ctx)
	pending := false
	cold := 0
	// Bound inference per pass, not the number of disputes on an episode.
	// Keep the original order and occurrence IDs for the final all-word check.
	times := make([]float64, len(words))
	for i, w := range words {
		times[i] = w.SourceTime
	}
	slices.Sort(times)
	for i, c := range cues {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		at, _ := slices.BinarySearch(times, c.Start-1)
		if at == len(times) || times[at] > c.End+1 || len(censor.WordHits([]censor.RichCue{c}, opt)) == 0 {
			continue
		}
		measured, waiting, err := source.Apply(ctx, cues, i, opt, false)
		if err != nil {
			return err
		}
		pending = pending || waiting
		evidence = append(evidence, measured)
		original = append(original, c)
		if waiting {
			cold++
			// A long show must not monopolize the verifier ahead of
			// several projects that only need one measurement each.
			if cold >= 3 {
				break
			}
		}
	}
	span.SetAttributes(attribute.Bool("timing.pending", pending), attribute.Int("timing.cold", cold))
	if pending {
		cooling[row.ID] = time.Now().Add(2 * time.Minute)
		return nil
	}
	hits := censor.WordHits(evidence, opt)
	bindOriginalTimings(words, censor.WordHits(original, opt))
	confirmed := confirmedTimings(words, hits)
	span.SetAttributes(attribute.Bool("timing.confirmed", confirmed))
	if !confirmed {
		return nil
	}
	requeued, err := retryConfirmedExport(ctx, q, row)
	span.SetAttributes(attribute.Bool("timing.requeued", requeued))
	if requeued {
		slog.InfoContext(ctx, "restored export after source timing verification", "job_id", row.ID.String(), "confirmed", len(words))
	}
	return err
}

// Legacy reports can regain an identity only from a unique, exact native
// interval before applying measurements. Never infer the original from the
// nearest corrected timestamp or from a missing-token anchor.
func bindOriginalTimings(words []FailedWord, native []censor.Hit) {
	for i, w := range words {
		if w.Occurrence != nil {
			continue
		}
		var match *censor.Occurrence
		for _, h := range native {
			if !strings.EqualFold(w.Word, h.Word) || w.SourceTime < h.CueStart-1 || w.SourceTime > h.CueEnd+1 {
				continue
			}
			if match != nil || !h.Aligned || h.SourceMeasured || h.Occurrence == nil || math.Abs(h.Start-w.SourceTime) > .000002 {
				match = nil
				break
			}
			match = h.Occurrence
		}
		words[i].Occurrence = match
	}
}

func disputedTimings(r CensorResult, videoID string) []FailedWord {
	if !r.Enabled || r.Status != "failed" || len(r.FailedWords) != 0 || r.AudioVerification != nil {
		return nil
	}
	words := append(append([]FailedWord(nil), r.UnalignedWords...), r.UnconfirmedWords...)
	for _, w := range words {
		if w.VideoID != videoID || strings.TrimSpace(w.Word) == "" || w.SourceTime < 0 || math.IsNaN(w.SourceTime) || math.IsInf(w.SourceTime, 0) {
			return nil
		}
	}
	return words
}

// Changed text, a nearby repeat, or one acoustic match for two distinct
// source occurrences cannot establish that the original dispute is gone.
func confirmedTimings(words []FailedWord, hits []censor.Hit) bool {
	for _, outcome := range censor.ResolveTimingTargets(words, hits) {
		if !outcome.Resolved {
			return false
		}
	}
	return len(words) > 0
}

func retryConfirmedExport(ctx context.Context, q *db.Queries, row *db.NextStoppedTimingExportRow) (bool, error) {
	write, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = write.ServiceReorder(ctx); err != nil {
		return false, err
	}
	current, err := write.NextStoppedTimingExport(ctx, &db.NextStoppedTimingExportParams{JobID: row.ID, Cooling: []pgtype.UUID{}})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || !reflect.DeepEqual(row, current) {
		return false, err
	}
	if blocked, err := write.ExportJobNeedsAttention(ctx, row.ID.String()); err != nil || blocked {
		return false, err
	}
	n, err := write.ResumeMeasuredPreflight(ctx, row.ID)
	if err != nil || n != 1 {
		return false, err
	}
	if err = write.InsertStitchJobEvent(ctx, &db.InsertStitchJobEventParams{JobID: row.ID, Kind: "timing_recovered", Detail: "New source measurements confirmed all disputed words. Requeued for full verification.", AuthorKind: "bot"}); err != nil {
		return false, err
	}
	err = tx.Commit(ctx)
	return err == nil, err
}
