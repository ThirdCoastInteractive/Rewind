package stitch

import (
	"github.com/jackc/pgx/v5/pgtype"
	"os"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAlternateBinding(t *testing.T) {
	t.Setenv("EXPORTS_DIR", t.TempDir())
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	row := &db.GetStitchReviewStateRow{ID: id, Revision: 9, ReviewNoteVersion: 1}
	hit := &SameWorkError{State: "overlap_needs_override", ProjectID: other, OverlapUS: 42}
	ops := []Operation{{Type: "trim_segment", TargetID: "v", EndUS: 45000}}
	staged, err := StageAlternate(row, hit, "Keep the ending", ops)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ReadAlternate(row)
	if err != nil || staged.Digest != p.Digest {
		t.Fatal("proposal did not round trip", err)
	}
	for _, change := range []func(*db.GetStitchReviewStateRow){
		func(r *db.GetStitchReviewStateRow) { r.Revision++ },
		func(r *db.GetStitchReviewStateRow) { r.ReviewNoteVersion++ },
		func(r *db.GetStitchReviewStateRow) { r.Uploaded = true },
		func(r *db.GetStitchReviewStateRow) { r.Archived = true },
		func(r *db.GetStitchReviewStateRow) { r.ReviewStatus = ReviewReady },
	} {
		changed := *row
		change(&changed)
		if _, err := ReadAlternate(&changed); err == nil {
			t.Fatal("accepted inactive or outdated proposal")
		}
	}
	fresh, err := StageAlternate(row, hit, "Another ending", ops)
	if err != nil || fresh.Digest == p.Digest {
		t.Fatal("replacement did not invalidate confirmation", err)
	}
	if _, err := StageAlternate(row, hit, "Bad", []Operation{{Type: "set_title"}}); err == nil {
		t.Fatal("allowed metadata operation")
	}
	hit.State = "existing_work"
	if _, err := StageAlternate(row, hit, "Duplicate", ops); err == nil {
		t.Fatal("duplicate was staged")
	}
	if err := os.WriteFile(alternatePath(id), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAlternate(row); err == nil {
		t.Fatal("invalid proposal accepted")
	}
}

func TestAlternateRequiresForwardedApproval(t *testing.T) {
	viewer := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	p := AlternateCut{Viewer: viewer}
	agent := Actor{Kind: "agent", ID: "agent:test"}
	for _, approval := range []string{"", "   ", strings.Repeat("x", 501)} {
		if _, err := p.confirmationSummary(agent, approval); err == nil {
			t.Fatal("invalid approval")
		}
	}
	got, err := p.confirmationSummary(agent, "I approve both overlaps")
	if err != nil || !strings.Contains(got, viewer.String()) || !strings.Contains(got, "I approve both overlaps") {
		t.Fatal(got, err)
	}
	if _, err := p.confirmationSummary(Actor{Kind: "user", ID: "someone else"}, ""); err == nil {
		t.Fatal("mismatched user")
	}
	if _, err := p.confirmationSummary(Actor{Kind: "user", ID: viewer.String()}, ""); err != nil {
		t.Fatal(err)
	}
}
