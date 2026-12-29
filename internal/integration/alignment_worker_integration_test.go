//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchAlignmentClaimApplyAndStale(t *testing.T) {
	d, u, p := openStitchTest(t)
	ctx := context.Background()
	v := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := d.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'alignment source')`, v, "alignment-"+v.String(), u); err != nil {
		t.Fatal(err)
	}
	s := stitch.NewStore(d)
	if _, err := s.Enable(ctx, u, p); err != nil {
		t.Fatal(err)
	}
	a := stitch.Actor{Kind: "user", ID: u.String()}
	r, err := s.Commit(ctx, u, p, 0, "align-seg", a, "segment", []stitch.Operation{{Type: "insert_segment", Segment: &stitch.Segment{ID: "align-seg", Type: "video", VideoID: v.String(), DurationUS: 3_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "align-caption", a, "caption", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "align-cap", SegmentID: "align-seg", Text: "hello", StartUS: 0, EndUS: 2_000_000, SourceVideoID: v.String(), SourceStartUS: 0, SourceEndUS: 2_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "queue-align", a, "queue", []stitch.Operation{{Type: "request_alignment", TargetID: "align-cap", Language: "en", ModelVersion: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := stitch.ClaimAlignment(ctx, d, "integration-worker")
	if err != nil || claim == nil {
		t.Fatalf("claim: %v %+v", err, claim)
	}
	if err = stitch.FinishAlignmentJob(ctx, d, claim.ID, "error", map[string]any{"state": "error"}, "connection refused"); err != nil {
		t.Fatal(err)
	}
	r, err = s.QueueAlignment(ctx, u, p, r.Revision, "retry-failed-alignment", a, "align-cap", "en", "test")
	if err != nil {
		t.Fatal(err)
	}
	retried, err := s.AlignmentStatus(ctx, u, p, claim.ID)
	if err != nil || retried.Status != "pending" || retried.Error != "" {
		t.Fatalf("retry: %+v %v", retried, err)
	}
	reclaimed, err := stitch.ClaimAlignment(ctx, d, "retry-worker")
	if err != nil || reclaimed == nil || reclaimed.ID != claim.ID {
		t.Fatalf("same job retry: %+v %v", reclaimed, err)
	}
	claim = reclaimed
	r, err = s.QueueAlignment(ctx, u, p, r.Revision, "dedupe-processing-alignment", a, "align-cap", "en", "test")
	if err != nil {
		t.Fatal(err)
	}
	active, err := s.AlignmentStatus(ctx, u, p, claim.ID)
	if err != nil || active.Status != "processing" {
		t.Fatalf("active job changed: %+v %v", active, err)
	}
	r, err = s.ApplyAlignmentResult(ctx, *claim, json.RawMessage(`{"state":"valid","words":[{"text":"hello","start":0.2,"end":0.8}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Revision != 6 || r.Document.Captions[0].Alignment != "valid" || len(r.Document.Captions[0].Words) != 1 {
		t.Fatalf("apply: rev=%d doc=%+v", r.Revision, r.Document.Captions)
	}
	var state string
	if err := d.QueryRow(ctx, `SELECT status FROM stitch_alignment_jobs WHERE id=$1`, claim.ID).Scan(&state); err != nil || state != "completed" {
		t.Fatalf("completed state: %s %v", state, err)
	}
	// A new editor request with the same immutable fingerprint reuses the
	// completed runtime result in the same commit.
	r, err = s.Commit(ctx, u, p, r.Revision, "queue-align-cache", a, "queue", []stitch.Operation{{Type: "request_alignment", TargetID: "align-cap", Language: "en", ModelVersion: "test"}})
	if err != nil || r.Document.Captions[0].Alignment != "valid" || len(r.Document.Captions[0].Words) != 1 {
		t.Fatalf("cached result: rev=%d cap=%+v err=%v", r.Revision, r.Document.Captions[0], err)
	}
	// Edit then queue another job, then edit again. The old claim must become stale.
	r, err = s.Commit(ctx, u, p, r.Revision, "edit-caption", a, "edit", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "align-cap", SegmentID: "align-seg", Text: "changed", StartUS: 0, EndUS: 2_000_000, SourceVideoID: v.String(), SourceStartUS: 0, SourceEndUS: 2_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	// The same immutable request fingerprint reuses the existing job row.
	r, err = s.Commit(ctx, u, p, r.Revision, "queue-align-2-repeat", a, "queue", []stitch.Operation{{Type: "request_alignment", TargetID: "align-cap", Language: "en", ModelVersion: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	var jobs int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM stitch_alignment_jobs WHERE project_id=$1 AND caption_id='align-cap'`, p).Scan(&jobs); err != nil || jobs != 2 {
		t.Fatalf("job reuse count=%d err=%v", jobs, err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "queue-align-2", a, "queue", []stitch.Operation{{Type: "request_alignment", TargetID: "align-cap", Language: "en", ModelVersion: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	claim2, err := stitch.ClaimAlignment(ctx, d, "integration-worker-2")
	if err != nil || claim2 == nil {
		t.Fatalf("claim2: %v %+v", err, claim2)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "edit-caption-2", a, "edit", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "align-cap", SegmentID: "align-seg", Text: "changed again", StartUS: 0, EndUS: 2_000_000, SourceVideoID: v.String(), SourceStartUS: 0, SourceEndUS: 2_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ApplyAlignmentResult(ctx, *claim2, json.RawMessage(`{"state":"valid","words":[{"text":"hello","start":0,"end":1}]}`)); err == nil {
		t.Fatal("expected stale result")
	}
	latest, err := s.Get(ctx, u, p)
	if err != nil || latest.Document.Captions[0].Text != "changed again" || latest.Document.Captions[0].Alignment == "valid" {
		t.Fatalf("stale overwrite: %+v %v", latest.Document.Captions[0], err)
	}
}

func TestStitchAlignmentContextUpdatesCaptionBounds(t *testing.T) {
	d, u, p := openStitchTest(t)
	ctx := context.Background()
	v := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := d.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'alignment source')`, v, "alignment-"+v.String(), u); err != nil {
		t.Fatal(err)
	}
	s := stitch.NewStore(d)
	if _, err := s.Enable(ctx, u, p); err != nil {
		t.Fatal(err)
	}
	a := stitch.Actor{Kind: "user", ID: u.String()}
	r, err := s.Commit(ctx, u, p, 0, "align-seg", a, "segment", []stitch.Operation{{Type: "insert_segment", Segment: &stitch.Segment{ID: "align-seg", Type: "video", VideoID: v.String(), DurationUS: 3_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "align-caption", a, "caption", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "align-cap", SegmentID: "align-seg", Text: "hello", StartUS: 0, EndUS: 2_000_000, SourceVideoID: v.String(), SourceStartUS: 0, SourceEndUS: 2_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "queue-align", a, "queue", []stitch.Operation{{Type: "request_alignment", TargetID: "align-cap", Language: "en", ModelVersion: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := stitch.ClaimAlignment(ctx, d, "integration-worker")
	if err != nil || claim == nil {
		t.Fatalf("claim: %v %+v", err, claim)
	}
	raw := json.RawMessage(`{"state":"valid","source_words":[{"text":"hello","start_us":200000,"end_us":2200000}]}`)
	r, err = s.ApplyAlignmentResult(ctx, *claim, raw)
	if err != nil {
		t.Fatal(err)
	}
	c := r.Document.Captions[0]
	if c.StartUS != 200000 || c.EndUS != 2200000 || c.SourceStartUS != 200000 || c.SourceEndUS != 2200000 || c.Alignment != "valid" || len(c.Words) != 1 {
		t.Fatalf("verified context bounds lost: %+v", c)
	}
	replay, err := s.ApplyAlignmentResult(ctx, *claim, raw)
	if err != nil || replay.Revision != r.Revision {
		t.Fatalf("non-idempotent replay: %+v %v", replay, err)
	}
}

func TestStitchAlignmentPassageCompletesSiblingJobs(t *testing.T) {
	d, u, p := openStitchTest(t)
	ctx := context.Background()
	v := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := d.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'alignment source')`, v, "alignment-"+v.String(), u); err != nil {
		t.Fatal(err)
	}
	s := stitch.NewStore(d)
	if _, err := s.Enable(ctx, u, p); err != nil {
		t.Fatal(err)
	}
	a := stitch.Actor{Kind: "user", ID: u.String()}
	r, err := s.Commit(ctx, u, p, 0, "align-seg", a, "segment", []stitch.Operation{{Type: "insert_segment", Segment: &stitch.Segment{ID: "align-seg", Type: "video", VideoID: v.String(), DurationUS: 3_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "align-caption", a, "caption", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "align-cap", SegmentID: "align-seg", Text: "hello", StartUS: 0, EndUS: 2_000_000, SourceVideoID: v.String(), SourceStartUS: 0, SourceEndUS: 2_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "queue-align", a, "queue", []stitch.Operation{{Type: "request_alignment", TargetID: "align-cap", Language: "en", ModelVersion: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := stitch.ClaimAlignment(ctx, d, "integration-worker")
	if err != nil || claim == nil {
		t.Fatalf("claim: %v %+v", err, claim)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "second-caption", a, "second", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "second", SegmentID: "align-seg", Text: "world", StartUS: 2_000_000, EndUS: 3_000_000, SourceVideoID: v.String(), SourceStartUS: 2_000_000, SourceEndUS: 3_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.QueueAlignment(ctx, u, p, r.Revision, "second-queue", a, "second", "en", "test")
	if err != nil {
		t.Fatal(err)
	}
	secondKey := r.Document.Captions[1].AlignmentKey
	raw, err := json.Marshal(map[string]any{"state": "valid", "group": map[string]any{"segment": r.Document.Segments[0], "captions": r.Document.Captions, "source_words": []stitch.Word{{Text: "hello", StartUS: 200_000, EndUS: 2_200_000}, {Text: "world", StartUS: 2_300_000, EndUS: 2_800_000}}}})
	if err != nil {
		t.Fatal(err)
	}
	// A caption inserted while alignment runs invalidates the whole group.
	r, err = s.Commit(ctx, u, p, r.Revision, "insert-during-alignment", a, "insert", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "inserted", SegmentID: "align-seg", Text: "new", StartUS: 2_800_000, EndUS: 2_900_000, SourceVideoID: v.String(), SourceStartUS: 2_800_000, SourceEndUS: 2_900_000}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ApplyAlignmentResult(ctx, *claim, raw); err == nil {
		t.Fatal("accepted inserted caption during group alignment")
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "remove-inserted", a, "remove", []stitch.Operation{{Type: "delete_caption", TargetID: "inserted"}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.ApplyAlignmentResult(ctx, *claim, raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Document.Captions) != 2 || r.Document.Captions[0].EndUS != 2_200_000 || r.Document.Captions[1].StartUS != 2_300_000 || r.Document.Captions[0].Alignment != "valid" || r.Document.Captions[1].Alignment != "valid" {
		t.Fatalf("group not applied coherently: %+v", r.Document.Captions)
	}
	first, err := s.AlignmentStatus(ctx, u, p, claim.ID)
	if err != nil || first.Status != "completed" {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := s.AlignmentStatusByKey(ctx, u, p, secondKey)
	if err != nil || second.Status != "completed" {
		t.Fatalf("sibling: %+v %v", second, err)
	}
	if err = stitch.FinishAlignmentJob(ctx, d, second.ID, "error", map[string]any{"state": "error"}, "late worker failure"); err != nil {
		t.Fatal(err)
	}
	second, err = s.AlignmentStatus(ctx, u, p, second.ID)
	if err != nil || second.Status != "completed" {
		t.Fatalf("late worker overwrote completed sibling: %+v %v", second, err)
	}
	replay, err := s.ApplyAlignmentResult(ctx, *claim, raw)
	if err != nil || replay.Revision != r.Revision {
		t.Fatalf("group replay: %+v %v", replay, err)
	}
}

func TestStitchAlignmentPassageFailureFinishesOnlyUnchangedSiblings(t *testing.T) {
	d, u, p := openStitchTest(t)
	ctx := context.Background()
	v := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := d.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'alignment source')`, v, "alignment-"+v.String(), u); err != nil {
		t.Fatal(err)
	}
	s := stitch.NewStore(d)
	if _, err := s.Enable(ctx, u, p); err != nil {
		t.Fatal(err)
	}
	a := stitch.Actor{Kind: "user", ID: u.String()}
	r, err := s.Commit(ctx, u, p, 0, "align-seg", a, "segment", []stitch.Operation{{Type: "insert_segment", Segment: &stitch.Segment{ID: "align-seg", Type: "video", VideoID: v.String(), DurationUS: 3_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "align-caption", a, "caption", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "align-cap", SegmentID: "align-seg", Text: "hello", StartUS: 0, EndUS: 2_000_000, SourceVideoID: v.String(), SourceStartUS: 0, SourceEndUS: 2_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "queue-align", a, "queue", []stitch.Operation{{Type: "request_alignment", TargetID: "align-cap", Language: "en", ModelVersion: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := stitch.ClaimAlignment(ctx, d, "integration-worker")
	if err != nil || claim == nil {
		t.Fatalf("claim: %v %+v", err, claim)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "second-caption", a, "second", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "second", SegmentID: "align-seg", Text: "world", StartUS: 2_000_000, EndUS: 3_000_000, SourceVideoID: v.String(), SourceStartUS: 2_000_000, SourceEndUS: 3_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.QueueAlignment(ctx, u, p, r.Revision, "second-queue", a, "second", "en", "test")
	if err != nil {
		t.Fatal(err)
	}
	secondKey := r.Document.Captions[1].AlignmentKey
	raw, err := json.Marshal(map[string]any{"state": "error", "error": "partial_unalignable", "group": map[string]any{"revision": r.Revision, "segment": r.Document.Segments[0], "captions": r.Document.Captions}})
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "insert-during-failure", a, "insert", []stitch.Operation{{Type: "upsert_caption", Caption: &stitch.Caption{ID: "inserted", SegmentID: "align-seg", Text: "new", StartUS: 2_800_000, EndUS: 2_900_000, SourceVideoID: v.String(), SourceStartUS: 2_800_000, SourceEndUS: 2_900_000}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ApplyAlignmentResult(ctx, *claim, raw); err == nil {
		t.Fatal("failed changed group")
	}
	second, err := s.AlignmentStatusByKey(ctx, u, p, secondKey)
	if err != nil || second.Status != "pending" {
		t.Fatalf("changed group sibling modified: %+v %v", second, err)
	}
	r, err = s.Commit(ctx, u, p, r.Revision, "remove-after-failure", a, "remove", []stitch.Operation{{Type: "delete_caption", TargetID: "inserted"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(map[string]any{"state": "error", "error": "partial_unalignable", "group": map[string]any{"revision": r.Revision, "segment": r.Document.Segments[0], "captions": r.Document.Captions}})
	if err != nil {
		t.Fatal(err)
	}
	rev := r.Revision
	r, err = s.ApplyAlignmentResult(ctx, *claim, raw)
	if err != nil {
		t.Fatal(err)
	}
	if r.Revision != rev {
		t.Fatal("failure edited document")
	}
	first, err := s.AlignmentStatus(ctx, u, p, claim.ID)
	if err != nil || first.Status != "error" {
		t.Fatalf("first %+v %v", first, err)
	}
	second, err = s.AlignmentStatusByKey(ctx, u, p, secondKey)
	if err != nil || second.Status != "error" {
		t.Fatalf("sibling %+v %v", second, err)
	}
	r, err = s.QueueAlignment(ctx, u, p, r.Revision, "retry-failed-passage", a, "second", "en", "test")
	if err != nil {
		t.Fatal(err)
	}
	second, err = s.AlignmentStatusByKey(ctx, u, p, secondKey)
	if err != nil || second.Status != "pending" {
		t.Fatalf("sibling retry %+v %v", second, err)
	}
}
