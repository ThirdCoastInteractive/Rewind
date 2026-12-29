package stitch

import (
	"context"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/pkg/censor"
)

// ExportSourceCuts returns frame-snapped source cuts in the exported timebase.
func ExportSourceCuts(doc Document, options RenderOptions) []censor.Cut {
	cuts := resolvedCensorCuts(doc)
	if options.Scope != "range" {
		return cuts
	}
	lo, hi := float64(options.StartUS)/1e6, float64(options.EndUS)/1e6
	out := make([]censor.Cut, 0, len(cuts))
	for _, cut := range cuts {
		start, end := math.Max(lo, cut.ExportStart), math.Min(hi, cut.ExportStart+cut.Duration)
		if end <= start {
			continue
		}
		// A sped cut hears Duration*Speed of source. Clipping export time
		// moves the source in-point by that rate, not by one second per second.
		if scale := cut.ExportScale(); scale > 0 {
			cut.SourceStart += (start - cut.ExportStart) / scale
		}
		cut.ExportStart, cut.Duration = start-lo, end-start
		out = append(out, cut)
	}
	return out
}

// PublishCensorSpans derives required intervals from current source evidence.
// It never repairs or trusts an export's own requested beep windows.
// Upload does not call this. The finished file keeps the beeps stored at render.
func (s *Store) PublishCensorSpans(ctx context.Context, doc Document, options RenderOptions) ([]censor.Span, error) {
	if options.Censor == nil || !options.Censor.Enabled {
		return nil, fmt.Errorf("export again with censor enabled")
	}
	for _, seg := range doc.Segments {
		if seg.Type != "gap" && seg.Type != "title" && seg.VideoID == "" {
			return nil, fmt.Errorf("segment %s has no original source evidence; export from its source project", seg.ID)
		}
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	transcripts, err := loadAlignmentTranscripts(ctx, tx, doc)
	if err != nil {
		return nil, err
	}
	if err = tx.Rollback(ctx); err != nil {
		return nil, err
	}
	var spans []censor.Span
	opt := *options.Censor
	for _, cut := range ExportSourceCuts(doc, options) {
		tr := transcripts[cut.VideoID]
		if tr == nil || tr.mediaStamp == "" || len(tr.cues) == 0 {
			return nil, fmt.Errorf("source evidence is unavailable for %s", cut.VideoID)
		}
		resolution, err := ResolveCensorCut(tr.cues, opt, cut)
		if err != nil {
			return nil, err
		}
		if len(resolution.Unaligned) > 0 {
			return nil, fmt.Errorf("source has unaligned censor words; re-export")
		}
		for _, interval := range resolution.Intervals {
			spans = append(spans, censor.Span{Start: float64(interval.StartUS) / 1e6, End: float64(interval.EndUS) / 1e6, Word: interval.Word})
		}
	}
	return spans, nil
}
