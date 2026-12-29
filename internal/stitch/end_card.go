package stitch

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// BrandingRef is provenance, never a live lookup during playback or export.
// A past cut keeps its own archive IDs even when Creative makes a new version.
type BrandingRef struct {
	Role      string `json:"role"`
	ProjectID string `json:"project_id"`
	ItemID    string `json:"item_id"`
	Version   int64  `json:"version"`
	AudioMode string `json:"audio_mode"`
}

// EndCardMedia is resolved and checked by Creative, never decoded from a client.
type EndCardMedia struct {
	Ref                       BrandingRef
	VideoID, CueVideoID       string
	Width, Height             int
	DurationUS, CueDurationUS int64
}

type EndCardDiff struct {
	Mode          string     `json:"mode"`
	RemovedID     string     `json:"removed_id,omitempty"`
	Added         Segment    `json:"added"`
	Cue           *TrackClip `json:"cue,omitempty"`
	OldDurationUS int64      `json:"old_duration_us"`
	OldEndUS      int64      `json:"old_end_us"`
	NewEndUS      int64      `json:"new_end_us"`
	Warnings      []string   `json:"warnings"`
	Revision      int64      `json:"revision"`
	Saved         bool       `json:"saved"`
	Replayed      bool       `json:"replayed,omitempty"`
}

func endCardPlan(s Snapshot, media EndCardMedia, mode, target string) (EndCardDiff, []Operation, error) {
	d := s.Document
	out := EndCardDiff{Revision: s.Revision, Mode: mode, Warnings: []string{}}
	if mode != "append" && mode != "replace" || mode == "append" && target != "" {
		return out, nil, errors.New("choose append without a target or replace")
	}
	if media.Ref.Role != "end_card" || media.VideoID == "" || media.DurationUS <= 0 || media.DurationUS > maxDocumentUS {
		return out, nil, errors.New("choose a rendered end card with a duration")
	}
	if err := Validate(d); err != nil {
		return out, nil, err
	}
	// Use resolved start/end points, including a possible gap before the card.
	resolved := Resolve(d)
	for _, r := range resolved {
		out.OldEndUS = max(out.OldEndUS, r.EndUS)
	}
	for _, t := range d.Tracks {
		for _, c := range t.Clips {
			out.OldEndUS = max(out.OldEndUS, SnapFrame(c.StartUS+c.DurationUS, d.FPS))
		}
	}
	start := out.OldEndUS
	var ops []Operation
	warn := func(msg string) { out.Warnings = append(out.Warnings, msg) }
	if mode == "replace" {
		if len(resolved) == 0 {
			return out, nil, errors.New("no final segment to replace")
		}
		last := resolved[len(resolved)-1].Segment
		marked := last.Branding != nil && last.Branding.Role == "end_card"
		if target != "" && target != last.ID || target == "" && !marked {
			return out, nil, errors.New("select the final segment explicitly or append instead")
		}
		start = last.StartUS
		out.RemovedID = last.ID
		out.OldDurationUS = last.DurationUS
		if last.Transition != nil || last.AudioSplit || last.Look != nil || last.Layout != nil || len(last.Crops)+len(last.Shots) > 0 {
			warn("Resolve the final segment’s transition, split audio or picture edits in Stitch first.")
		}
		for _, g := range append(slices.Clone(d.TimingLinks), d.PositionGroups...) {
			if slices.Contains(g.Members, last.ID) {
				warn("Unlink group " + g.ID + " before replacing the end card.")
			}
		}
		ripple := false
		ops = append(ops, Operation{Type: "remove_segment", TargetID: last.ID, Ripple: &ripple})
	}
	out.NewEndUS = SnapFrame(start+media.DurationUS, d.FPS)
	duration := out.NewEndUS - start
	if duration <= 0 {
		return out, nil, errors.New("card is shorter than a frame")
	}
	if media.Width <= 0 || media.Height <= 0 || math.Abs(float64(media.Width)*float64(d.Height)/(float64(media.Height)*float64(d.Width))-1) > .005 {
		warn(fmt.Sprintf("Aspect mismatch. Card %d×%d, project %d×%d. Choose a matching version.", media.Width, media.Height, d.Width, d.Height))
	}
	// Never invoke remove_segment's cascading caption/link removal, or silently
	// mix other sound into the new card. Report the exact items for review.
	overlap := func(kind, id string) { warn("Resolve " + kind + " " + id + " at the end of the sequence first.") }
	for _, r := range resolved {
		seg := r.Segment
		if seg.ID != out.RemovedID && (r.EndUS > start || seg.AudioSplit && seg.SoundTimelineStartUS()+seg.SoundOutUS()-seg.SoundInUS() > start) {
			overlap("segment", seg.ID)
		}
	}
	for _, t := range d.Tracks {
		if t.Kind == TrackAudio && t.Solo && media.CueVideoID != "" {
			warn("Turn off solo to hear the paired cue.")
		}
		for _, c := range t.Clips {
			if SnapFrame(c.StartUS+c.DurationUS, d.FPS) > start {
				overlap("track clip", c.ID)
			}
		}
	}
	for _, c := range d.Captions {
		if c.EndUS > start || out.RemovedID != "" && c.SegmentID == out.RemovedID {
			overlap("caption", c.ID)
		}
	}
	for _, o := range d.Overlays {
		if o.EndUS > start {
			overlap("overlay", o.ID)
		}
	}
	for _, e := range d.Effects {
		if e.EndUS > start {
			overlap("effect", e.ID)
		}
	}
	for _, m := range d.CensorMarks {
		if m.EndUS > start {
			overlap("bleep", m.ID)
		}
	}
	// Stable IDs make dry run, commit and a lost-response retry identical.
	identity := fmt.Sprintf("end-card/%d/%s/%s/%s/%s/%d", s.Revision, mode, target, media.Ref.ProjectID, media.Ref.ItemID, media.Ref.Version)
	id := uuid.NewSHA1(s.ID.Bytes, []byte(identity)).String()
	// Raw microsecond validation precedes frame resolution. Respect any
	// sub-frame overhang without trimming the previous clip or changing the
	// first resolved frame. The card's full source duration stays intact.
	rawStart := start
	for _, seg := range d.Segments {
		if end := seg.StartUS + seg.DurationUS; seg.ID != out.RemovedID && SnapFrame(end, d.FPS) == start {
			rawStart = max(rawStart, end)
		}
	}
	out.Added = Segment{ID: id, Type: "video", VideoID: media.VideoID, StartUS: rawStart, DurationUS: duration, Branding: &media.Ref}
	ops = append(ops, Operation{Type: "insert_segment", Segment: &out.Added})
	switch media.Ref.AudioMode {
	case "included":
		// Embedded soundtrack is the only sound path. The WAV is for audition.
	case "paired":
		if media.CueVideoID == "" || math.Abs(float64(media.CueDurationUS-duration)) > 1e6/d.FPS {
			warn("Paired audio is missing or differs from the card by more than a frame.")
		} else {
			out.Cue = &TrackClip{ID: id + "-cue", VideoID: media.CueVideoID, StartUS: start, DurationUS: duration}
			ops = append(ops, Operation{Type: "add_track", TargetID: id + "-audio", Kind: TrackAudio, Title: "End card"}, Operation{Type: "add_track_clip", TrackID: id + "-audio", Clip: out.Cue})
		}
	default:
		warn("This video has no sound. Choose a finished version or pair a cue in Creative.")
	}
	return out, ops, nil
}

func checkEndCardReview(row *db.GetStitchReviewStateRow) error {
	if row.Archived || row.Uploaded || row.ReviewStatus != ReviewWorking {
		return errors.New("project locked for editing. Return it to working in Stitch first")
	}
	return nil
}

func (s *Store) PlaceEndCard(ctx context.Context, viewer, project pgtype.UUID, actor Actor, expected int64, key, mode, target string, dry bool, media EndCardMedia) (EndCardDiff, error) {
	var empty EndCardDiff
	if expected < 0 || strings.TrimSpace(key) == "" || len(key) > 200 {
		return empty, errors.New("expected revision and operation key required")
	}
	owner, err := s.ResolveOwner(ctx, viewer, project)
	if err != nil {
		return empty, err
	}
	if _, scoped, e := workspaceTenant(ctx, viewer); e != nil || scoped && !sameID(owner, viewer) && !sameWorkspaceCreator(ctx, viewer, owner.String()) {
		return empty, ErrNotFound
	}
	// Serialize review checks and the edit with Stitch's existing row lock.
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, !dry)
	if err != nil {
		return empty, err
	}
	if !snap.Enabled {
		return empty, ErrDisabled
	}
	q := db.New(tx)
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: project, UserID: viewer})
	if err != nil {
		return empty, err
	}
	if err = checkEndCardReview(row); err != nil {
		return empty, err
	}
	if snap.Revision != expected {
		if dry {
			return empty, &ConflictError{CurrentRevision: snap.Revision}
		}
		// Reconstruct the original plan, then let commit verify its request hash.
		edit, e := q.StoreCommitArgs(ctx, project, owner, key)
		if errors.Is(e, pgx.ErrNoRows) {
			return empty, &ConflictError{CurrentRevision: snap.Revision}
		}
		if e != nil {
			return empty, e
		}
		if edit.Revision != expected+1 {
			return empty, ErrIdempotency
		}
		saved, e := q.StoreHistoryMove2Args(ctx, edit.ID, project)
		if e != nil {
			return empty, e
		}
		snap.Document, e = decodeDocument(saved.BeforeDocument)
		if e != nil {
			return empty, e
		}
		snap.Revision = expected
	}
	diff, ops, err := endCardPlan(snap, media, mode, target)
	if err != nil {
		return empty, err
	}
	if len(diff.Warnings) != 0 {
		if dry {
			return diff, nil
		}
		return empty, errors.New(strings.Join(diff.Warnings, " "))
	}
	if dry {
		// Release the read connection before entering the normal dry run.
		if err = tx.Rollback(ctx); err != nil {
			return empty, err
		}
		_, err = s.DryRun(ctx, viewer, project, expected, ops)
		return diff, err
	}
	summary := "Append end card"
	if mode == "replace" {
		summary = "Replace end card"
	}
	result, err := s.commit(ctx, owner, project, expected, key, actor, summary, "edit", ops, nil, extensionCommit{tx: tx})
	if err != nil {
		return empty, err
	}
	if err = tx.Commit(ctx); err != nil {
		return empty, err
	}
	diff.Revision = result.Revision
	diff.Saved = true
	diff.Replayed = result.Replayed
	return diff, nil
}
