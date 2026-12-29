package encode

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

// WarmQueuedExportTimings runs beside the web enqueue path. It never claims a
// job, waits for inference, changes a transcript or signs off on an export.
func WarmQueuedExportTimings(ctx context.Context, dbc *db.DatabaseConnection) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-stitch.ExportTimingHints():
			if err := warmQueuedExport(ctx, dbc, id); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "warm queued export timings", "job_id", id.String(), "error", err)
			}
		}
	}
}

func warmQueuedExport(parent context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (err error) {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	ctx, end := observability.Start(ctx, "export.timing.warm", attribute.String("job.id", id.String()))
	defer func() { end(err) }()
	q := dbc.Queries(ctx)
	row, err := q.StitchExportHoldInput(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	cuts, opt, err := queuedTimingPlan(row)
	if err != nil || len(cuts) == 0 {
		return err
	}
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(attribute.Int64("project.revision", row.ProjectRevision), attribute.Int("timing.sources", len(cuts)))
	ctx = wordalign.QueuedExportMeasurements(ctx)
	pending := 0
	for video, spans := range cuts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Load a source once, even if it appears in both a teaser and the main
		// cut. Release its full transcript before loading the next recording.
		job := censorJob{q: q, cues: map[string][]storedCue{}, known: map[string]bool{}}
		rows, _, err := job.load(ctx, video)
		if err != nil {
			return err
		}
		media := job.media[video]
		source := wordalign.OpenMeasurements(media.path, media.lang)
		if source == nil {
			continue
		}
		cues := make([]censor.RichCue, len(rows))
		for i := range rows {
			cues[i] = rows[i].RichCue
		}
		waiting, err := stitch.ApplySourceTiming(ctx, nil, video, source, cues, opt, spans, false)
		if err != nil {
			return err
		}
		if waiting {
			pending++
		}
	}
	span.SetAttributes(attribute.Int("timing.pending_sources", pending))
	return nil
}

func queuedTimingPlan(row *db.StitchExportHoldInputRow) (map[string][]censor.Cut, censor.Options, error) {
	if row.Status != "queued" || row.HoldReason != "" || row.DependsOn.Valid || row.LockedAt.Valid || row.LockedBy != "" ||
		!row.HasProject || row.ProjectRevision != row.CurrentRevision ||
		(row.ReviewStatus != "" && (row.ReviewStatus != stitch.ReviewUpload || row.UploadReadyRevision == nil || *row.UploadReadyRevision != row.ProjectRevision)) {
		return nil, censor.Options{}, nil
	}
	var snap stitch.RenderSnapshot
	if err := json.Unmarshal(row.DocumentSnapshot, &snap); err != nil {
		return nil, censor.Options{}, err
	}
	if snap.Options.Censor == nil || !snap.Options.Censor.Enabled {
		return nil, censor.Options{}, nil
	}
	cuts := make(map[string][]censor.Cut)
	for _, cut := range stitch.ExportSourceCuts(snap.Document, snap.Options) {
		cuts[cut.VideoID] = append(cuts[cut.VideoID], cut)
	}
	opt := *snap.Options.Censor
	opt.Normalize()
	return cuts, opt, nil
}
