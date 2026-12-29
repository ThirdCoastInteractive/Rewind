package stitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

type cueAligner interface {
	Align(context.Context, alignment.Request) (alignment.Result, error)
}

// censorExportAligner is the playback cache. Export alignment and the later
// render pass share one result for the same cue window.
func censorExportAligner() cueAligner {
	return playbackCensorAligner()
}

// CensorTimingKeepsExport is stored on a ready export when source word times
// change. The finished file stays on disk. superseded_at only stops a later
// identical render from reusing it.
const CensorTimingKeepsExport = "censor timing changed; finished file kept"

// KeepsFinishedCensorExport reports whether superseded-export cleanup must
// leave the file in place. Ordinary duplicate supersession still deletes.
func KeepsFinishedCensorExport(reason string) bool {
	return strings.HasPrefix(reason, "censor timing changed;")
}

type alignmentTranscript struct {
	videoID    string
	path       string
	lang       string
	id         pgtype.UUID
	baseRaw    []byte
	aligned    []byte
	cues       []censor.RichCue
	align      map[int]struct{}
	mediaStamp string
}

// AlignExportCensorCues aligns flagged source cues for a frozen export document.
// Queueing does not call this. The export job is inserted first, and the
// worker runs this before ffmpeg, so a long source is not bound to the
// caller's request deadline. A matching receipt is left unchanged.
// Alignment runs outside database transactions; updates use a JSONB CAS so
// concurrent transcript repairs cannot be overwritten.
func (s *Store) AlignExportCensorCues(ctx context.Context, document Document, options RenderOptions) error {
	if s == nil || s.db == nil || options.Censor == nil || !options.Censor.Enabled {
		return nil
	}
	censoring := *options.Censor
	censoring.Normalize()
	readTx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	transcripts, err := loadAlignmentTranscripts(ctx, readTx, document)
	if err != nil {
		_ = readTx.Rollback(ctx)
		return err
	}
	if err = readTx.Commit(ctx); err != nil {
		return err
	}

	needed := false
	for _, cut := range resolvedCensorCuts(document) {
		t := transcripts[cut.VideoID]
		if t == nil {
			continue
		}
		if err := selectCensorAlignmentCues(t, censoring, cut); err != nil {
			return err
		}
		needed = needed || len(t.align) > 0
	}
	if !needed {
		return nil
	}

	ready := alignment.FromEnv()
	if err := ready.WaitReady(ctx); err != nil {
		return fmt.Errorf("censor alignment service is not ready: %w", err)
	}
	aligner := censorExportAligner()
	for _, transcript := range transcripts {
		if len(transcript.align) == 0 {
			continue
		}
		if err := alignTranscriptCues(ctx, aligner, transcript, censoring); err != nil {
			return err
		}
	}

	writeTx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer writeTx.Rollback(ctx)
	for _, transcript := range transcripts {
		if len(transcript.align) == 0 {
			continue
		}
		aligned, err := mergeCueWords(transcript.baseRaw, transcript.aligned, transcript.align)
		if err != nil {
			return fmt.Errorf("censor alignment: merge transcript %s: %w", transcript.id.String(), err)
		}
		command, err := sqlcQueries(writeTx).CensorAlignmentAlignExportCensorCuesArgs(ctx, transcript.id, aligned, transcript.baseRaw)
		if err != nil {
			return fmt.Errorf("censor alignment: persist transcript %s: %w", transcript.id.String(), err)
		}
		if command != 1 {
			var fresh []byte
			if err := func() error {
				v, err := sqlcQueries(writeTx).CensorAlignmentAlignExportCensorCues2Args(ctx, transcript.id)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&fresh, v); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				return fmt.Errorf("censor alignment: reread transcript %s: %w", transcript.id.String(), err)
			}
			freshCues, err := censor.LoadRich(fresh)
			if err != nil {
				return fmt.Errorf("censor alignment: reread transcript %s: %w", transcript.id.String(), err)
			}
			probe := &alignmentTranscript{
				videoID: transcript.videoID, path: transcript.path, lang: transcript.lang,
				baseRaw: fresh, cues: freshCues, align: map[int]struct{}{}, mediaStamp: transcript.mediaStamp,
			}
			for _, cut := range resolvedCensorCuts(document) {
				if cut.VideoID != transcript.videoID {
					continue
				}
				if err := selectCensorAlignmentCues(probe, censoring, cut); err != nil {
					return err
				}
			}
			if len(probe.align) > 0 {
				return fmt.Errorf("censor alignment: transcript %s changed during alignment; retry export", transcript.id.String())
			}
			continue
		}
	}
	return writeTx.Commit(ctx)
}

// resolvedCensorCuts returns the audible cuts after the same frame snapping
// that ProjectTimeline uses. Raw source boundaries can fall between frames,
// so checking them directly can miss a boundary cue that the renderer includes.
func SourceCuts(document Document, videoID string) []censor.Cut {
	var cuts []censor.Cut
	for _, cut := range resolvedCensorCuts(document) {
		if cut.VideoID == videoID {
			cuts = append(cuts, cut)
		}
	}
	return cuts
}

func resolvedCensorCuts(document Document) []censor.Cut {
	var cuts []censor.Cut
	for _, resolved := range Resolve(document) {
		segment := resolved.Segment
		if segment.VideoID == "" || segment.Type == "gap" {
			continue
		}
		cut := censorCutForSegment(segment)
		if cut.Duration > 0 {
			cuts = append(cuts, cut)
		}
	}
	return cuts
}

func censorCutForSegment(segment Segment) censor.Cut {
	sourceIn, sourceOut, start := segment.SourceInUS, segment.SourceInUS+segment.DurationUS, segment.StartUS
	if segment.AudioSplit && segment.AudioOutUS > segment.AudioInUS {
		sourceIn, sourceOut = segment.AudioInUS, segment.AudioOutUS
		// The encoder places split audio independently and clamps its delay at zero.
		start = max(0, segment.SoundTimelineStartUS())
	}
	speed := 0.0
	// Layout-only segments keep the output span. Split audio already stored its window.
	if !(segment.AudioSplit && segment.AudioOutUS > segment.AudioInUS) {
		speed = segment.sourceRate()
	}
	return censor.Cut{
		SegmentID:   segment.ID,
		VideoID:     segment.VideoID,
		SourceStart: float64(sourceIn) / 1e6,
		ExportStart: float64(start) / 1e6,
		Duration:    float64(sourceOut-sourceIn) / 1e6,
		Speed:       speed,
	}
}

func alignTranscriptCues(ctx context.Context, aligner cueAligner, transcript *alignmentTranscript, options censor.Options) error {
	set := &wordalign.Transcript{
		VideoID: transcript.videoID, Path: transcript.path, Lang: transcript.lang,
		MediaStamp: transcript.mediaStamp, BaseRaw: transcript.baseRaw,
		Cues: transcript.cues, Align: transcript.align,
	}
	if err := wordalign.AlignCues(ctx, aligner, set, options); err != nil {
		return err
	}
	transcript.aligned = set.Aligned
	return nil
}

func loadAlignmentTranscripts(ctx context.Context, tx pgx.Tx, document Document) (map[string]*alignmentTranscript, error) {
	loaded := make(map[string]*alignmentTranscript)
	for _, seg := range document.Segments {
		if seg.VideoID == "" || seg.Type == "gap" || loaded[seg.VideoID] != nil {
			continue
		}
		one, err := wordalign.Load(ctx, tx, seg.VideoID)
		if err != nil {
			return nil, err
		}
		loaded[seg.VideoID] = &alignmentTranscript{
			videoID: one.VideoID, path: one.Path, lang: one.Lang, id: one.ID,
			baseRaw: one.BaseRaw, cues: one.Cues, align: one.Align, mediaStamp: one.MediaStamp,
		}
	}
	return loaded, nil
}

func replaceCueWords(raw []byte, cueIndex int, words []alignment.Word) ([]byte, error) {
	return wordalign.ReplaceCueWords(raw, cueIndex, words)
}

// mergeCueWords applies only cue word arrays from aligned onto the original
// latest payload, preserving unrelated concurrent cue metadata while the SQL
// CAS below still rejects any concurrent timestamp update.
func mergeCueWords(original, aligned []byte, indexes map[int]struct{}) ([]byte, error) {
	var src, dst []json.RawMessage
	if err := json.Unmarshal(original, &src); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(aligned, &dst); err != nil {
		return nil, err
	}
	if len(src) != len(dst) {
		return nil, errors.New("cue count changed")
	}
	for index := range indexes {
		var alignedCue map[string]json.RawMessage
		if err := json.Unmarshal(dst[index], &alignedCue); err != nil {
			return nil, err
		}
		var currentCue map[string]json.RawMessage
		if err := json.Unmarshal(src[index], &currentCue); err != nil {
			return nil, err
		}
		for _, key := range []string{"words", "start", "end", "censor_alignment"} {
			if value, ok := alignedCue[key]; ok {
				currentCue[key] = value
			}
		}
		encoded, err := json.Marshal(currentCue)
		if err != nil {
			return nil, err
		}
		src[index] = encoded
	}
	return json.Marshal(src)
}
