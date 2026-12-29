package stitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

type alignmentWordResult struct {
	Text  string   `json:"text"`
	Start *float64 `json:"start"`
	End   *float64 `json:"end"`
}
type alignmentResult struct {
	Group       *captionAlignmentGroup `json:"group,omitempty"`
	SourceWords []Word                 `json:"source_words,omitempty"`
	State       string                 `json:"state"`
	Words       []alignmentWordResult  `json:"words"`
	Error       string                 `json:"error"`
}

// ApplyAlignmentResult persists a runtime result and applies it only to its unchanged caption.
func (s *Store) ApplyAlignmentResult(ctx context.Context, claim AlignmentClaim, raw json.RawMessage) (Result, error) {
	for attempt := 0; attempt < 3; attempt++ {
		r, err := s.applyAlignmentResultOnce(ctx, claim, raw)
		if !errors.Is(err, ErrConflict) {
			return r, err
		}
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
	}
	return Result{}, ErrConflict
}

func (s *Store) applyAlignmentResultOnce(ctx context.Context, claim AlignmentClaim, raw json.RawMessage) (Result, error) {
	var rr alignmentResult
	if e := json.Unmarshal(raw, &rr); e != nil {
		return Result{}, e
	}
	owner, e := parseUUID(claim.OwnerID)
	if e != nil {
		return Result{}, e
	}
	project, e := parseUUID(claim.ProjectID)
	if e != nil {
		return Result{}, e
	}
	snap, e := s.Get(ctx, owner, project)
	if e != nil {
		return Result{}, e
	}
	var eid pgtype.UUID
	var erev int64
	var eraw, echanged []byte
	if e = func() error {
		v, err := sqlcQueries(s.db).AlignmentApplyApplyAlignmentResultOnceArgs(ctx, project, "alignment:"+claim.ID.String())
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&eid, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&erev, v.Revision); err != nil {
			return err
		}
		if err = sqlcAssign(&eraw, v.AfterDocument); err != nil {
			return err
		}
		if err = sqlcAssign(&echanged, v.ChangedIds); err != nil {
			return err
		}
		return nil
	}(); e == nil {
		doc, e2 := decodeDocument(eraw)
		if e2 != nil {
			return Result{}, e2
		}
		var ids []string
		_ = json.Unmarshal(echanged, &ids)
		if rr.Group != nil {
			if e = s.completeCaptionAlignmentGroup(ctx, project, *rr.Group); e != nil {
				return Result{}, e
			}
		}
		return Result{Snapshot: Snapshot{ID: project, Revision: erev, Enabled: true, Document: doc}, ChangedIDs: ids, EditID: eid}, nil
	}
	var c *Caption
	for i := range snap.Document.Captions {
		if snap.Document.Captions[i].ID == claim.CaptionID {
			c = &snap.Document.Captions[i]
		}
	}
	if c == nil {
		_ = sqlcQueries(s.db).AlignmentApplyApplyAlignmentResultOnce2Args(ctx, claim.ID, raw)
		return Result{}, errors.New("caption missing")
	}
	if c.AlignmentKey != claim.AlignmentKey || c.Text != claim.Text || c.StartUS != claim.StartUS || c.EndUS != claim.EndUS || c.SourceVideoID != claim.SourceVideoID || c.SourceStartUS != claim.SourceStartUS || c.SourceEndUS != claim.SourceEndUS {
		_ = sqlcQueries(s.db).AlignmentApplyApplyAlignmentResultOnce3Args(ctx, claim.ID, raw)
		return Result{}, fmt.Errorf("stale alignment result")
	}
	if rr.Group != nil {
		if rr.State != "valid" {
			return s.failCaptionAlignmentGroup(ctx, owner, project, *rr.Group, rr.Error)
		}
		return s.applyCaptionAlignmentGroup(ctx, owner, project, snap, claim, *rr.Group)
	}
	if e = sqlcQueries(s.db).AlignmentApplyApplyAlignmentResultOnce4Args(ctx, claim.ID, raw); e != nil {
		return Result{}, e
	}
	if rr.State != "valid" {
		cap := *c
		cap.Alignment = rr.State
		cap.Words = nil
		if _, e = s.Commit(ctx, owner, project, snap.Revision, "alignment:"+claim.ID.String(), Actor{Kind: "alignment", ID: claim.ID.String()}, "Store caption alignment result", []Operation{{Type: "upsert_caption", Caption: &cap}}); e != nil {
			return Result{}, e
		}
		e = sqlcQueries(s.db).AlignmentApplyApplyAlignmentResultOnce5Args(ctx, claim.ID, rr.State, rr.Error)
		return Result{}, e
	}
	cap := *c
	if len(rr.SourceWords) > 0 {
		cap, e = captionFromSourceWords(snap.Document, *c, rr.SourceWords)
		if e != nil {
			return Result{}, e
		}
	} else {
		if len(rr.Words) == 0 {
			return Result{}, errors.New("valid alignment has no words")
		}
		cap = *c
		cap.Words = nil
		for _, w := range rr.Words {
			if w.Start == nil || w.End == nil || *w.End <= *w.Start {
				return Result{}, errors.New("invalid alignment word")
			}
			ws := cap.StartUS + int64(*w.Start*1e6)
			we := cap.StartUS + int64(*w.End*1e6)
			if ws < cap.StartUS || we > cap.EndUS {
				return Result{}, errors.New("alignment word out of bounds")
			}
			cap.Words = append(cap.Words, Word{Text: w.Text, StartUS: ws, EndUS: we})
		}
	}
	cap.Alignment = "valid"
	ops := []Operation{{Type: "upsert_caption", Caption: &cap}}
	if len(rr.SourceWords) > 0 {
		// A timing-changing upsert invalidates old words. The second upsert attaches
		// the newly verified words to those exact bounds, within the same commit.
		ops = append(ops, Operation{Type: "upsert_caption", Caption: &cap})
	}
	r, e := s.Commit(ctx, owner, project, snap.Revision, "alignment:"+claim.ID.String(), Actor{Kind: "alignment", ID: claim.ID.String()}, "Apply caption alignment", ops)
	if e != nil {
		return Result{}, e
	}
	e = sqlcQueries(s.db).AlignmentApplyApplyAlignmentResultOnce6Args(ctx, claim.ID)
	return r, e
}

// captionFromSourceWords maps verified source timestamps into the owning segment.
// Context padding may move words beyond estimated caption bounds, never the cut.
func captionFromSourceWords(doc Document, before Caption, sourceWords []Word) (Caption, error) {
	return captionFromSegmentWords(doc, before, sourceWords, true)
}

func captionFromSegmentWords(doc Document, before Caption, sourceWords []Word, requirePriorMapping bool) (Caption, error) {
	var segment *Segment
	for i := range doc.Segments {
		if doc.Segments[i].ID == before.SegmentID {
			segment = &doc.Segments[i]
			break
		}
	}
	if segment == nil || segment.VideoID != before.SourceVideoID || (requirePriorMapping && before.SourceStartUS-before.StartUS != segment.SourceInUS-segment.StartUS) {
		return Caption{}, fmt.Errorf("alignment source mapping changed")
	}
	if len(sourceWords) == 0 {
		return Caption{}, fmt.Errorf("alignment has no source words")
	}
	cap := before
	cap.Words = nil
	prev := segment.SourceInUS
	for _, word := range sourceWords {
		if word.StartUS < prev || word.EndUS <= word.StartUS || word.EndUS > segment.SourceInUS+segment.DurationUS {
			return Caption{}, fmt.Errorf("aligned word outside source segment or out of order")
		}
		cap.Words = append(cap.Words, Word{Text: word.Text, StartUS: segment.StartUS + word.StartUS - segment.SourceInUS, EndUS: segment.StartUS + word.EndUS - segment.SourceInUS})
		prev = word.EndUS
	}
	cap.StartUS, cap.EndUS = cap.Words[0].StartUS, cap.Words[len(cap.Words)-1].EndUS
	cap.SourceStartUS, cap.SourceEndUS = sourceWords[0].StartUS, sourceWords[len(sourceWords)-1].EndUS
	// Never let newly verified words cross a previously verified neighboring cue.
	for _, other := range doc.Captions {
		if other.ID == before.ID || other.SegmentID != before.SegmentID || other.Language != before.Language || other.Alignment != "valid" || len(other.Words) == 0 {
			continue
		}
		if other.StartUS < before.StartUS && other.Words[len(other.Words)-1].EndUS > cap.StartUS {
			return Caption{}, fmt.Errorf("aligned words cross preceding verified caption")
		}
		if other.StartUS >= before.StartUS && other.Words[0].StartUS < cap.EndUS {
			return Caption{}, fmt.Errorf("aligned words cross following verified caption")
		}
	}
	cap.Alignment = "valid"
	return cap, nil
}
