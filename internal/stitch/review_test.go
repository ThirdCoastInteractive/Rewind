package stitch

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestNextReviewStatus(t *testing.T) {
	open := ReviewSnapshot{CanMark: true}
	cases := []struct {
		name    string
		snap    ReviewSnapshot
		action  ReviewAction
		status  string
		changed bool
		err     error
	}{
		{name: "agent marks review", snap: open, action: ActionMarkReview, status: ReviewReady, changed: true},
		{name: "review mark is idempotent", snap: ReviewSnapshot{Status: ReviewReady, CanMark: true}, action: ActionMarkReview, status: ReviewReady},
		{name: "agent cannot undo upload approval", snap: ReviewSnapshot{Status: ReviewUpload, CanMark: true}, action: ActionMarkReview, err: ErrReviewApproved},
		{name: "stranger cannot mark review", snap: ReviewSnapshot{}, action: ActionMarkReview, err: ErrNotFound},
		{name: "human marks upload", snap: ReviewSnapshot{Status: ReviewReady}, action: ActionMarkUpload, status: ReviewUpload, changed: true},
		{name: "upload mark is idempotent", snap: ReviewSnapshot{Status: ReviewUpload}, action: ActionMarkUpload, status: ReviewUpload},
		{name: "upload requires review", snap: open, action: ActionMarkUpload, err: ErrReviewNotReady},
		{name: "human sends review back", snap: ReviewSnapshot{Status: ReviewReady}, action: ActionClearReview, status: ReviewWorking, changed: true},
		{name: "clear ignores an approved project", snap: ReviewSnapshot{Status: ReviewUpload}, action: ActionClearReview, err: ErrReviewNotReady},
		{name: "archived stays out", snap: ReviewSnapshot{Archived: true, CanMark: true}, action: ActionMarkReview, err: ErrReviewArchived},
		{name: "uploaded stays out", snap: ReviewSnapshot{Status: ReviewReady, Uploaded: true}, action: ActionMarkUpload, err: ErrReviewUploaded},
		{name: "return approved to review", snap: ReviewSnapshot{Status: ReviewUpload, Reason: "cold open is still color"}, action: ActionReturnReview, status: ReviewReady, changed: true},
		{name: "return requires a reason", snap: ReviewSnapshot{Status: ReviewUpload}, action: ActionReturnReview, err: ErrReviewNote},
		{name: "return refuses a scheduled project", snap: ReviewSnapshot{Status: ReviewUpload, Scheduled: true, Reason: "move it"}, action: ActionReturnReview, err: ErrReviewScheduled},
		{name: "return refuses a published project", snap: ReviewSnapshot{Status: ReviewUpload, Uploaded: true, Reason: "move it"}, action: ActionReturnReview, err: ErrReviewUploaded},
		{name: "return ignores a project still in review", snap: ReviewSnapshot{Status: ReviewReady, Reason: "move it"}, action: ActionReturnReview, err: ErrReviewNotReady},
		{name: "clear approval returns to working", snap: ReviewSnapshot{Status: ReviewUpload, Reason: "bad cover"}, action: ActionClearApproval, status: ReviewWorking, changed: true},
		{name: "clear approval requires a reason", snap: ReviewSnapshot{Status: ReviewUpload}, action: ActionClearApproval, err: ErrReviewNote},
		{name: "clear approval trims a blank reason", snap: ReviewSnapshot{Status: ReviewUpload, Reason: "   "}, action: ActionClearApproval, err: ErrReviewNote},
		{name: "clear approval refuses a scheduled project", snap: ReviewSnapshot{Status: ReviewUpload, Scheduled: true, Reason: "bad cover"}, action: ActionClearApproval, err: ErrReviewScheduled},
		{name: "clear approval refuses a published project", snap: ReviewSnapshot{Status: ReviewUpload, Uploaded: true, Reason: "bad cover"}, action: ActionClearApproval, err: ErrReviewUploaded},
		{name: "clear approval ignores a project still in review", snap: ReviewSnapshot{Status: ReviewReady, Reason: "bad cover"}, action: ActionClearApproval, err: ErrReviewNotReady},
		{name: "clear approval ignores a working project", snap: ReviewSnapshot{Reason: "bad cover"}, action: ActionClearApproval, err: ErrReviewNotReady},
		{name: "drop archives a review project", snap: ReviewSnapshot{Status: ReviewReady}, action: ActionDrop, status: ReviewDropped, changed: true},
		{name: "drop requires review", snap: open, action: ActionDrop, err: ErrReviewNotReady},
		{name: "drop refuses an approved project", snap: ReviewSnapshot{Status: ReviewUpload}, action: ActionDrop, err: ErrReviewNotReady},
		{name: "drop refuses a scheduled project", snap: ReviewSnapshot{Status: ReviewReady, Scheduled: true}, action: ActionDrop, err: ErrReviewScheduled},
		{name: "drop refuses a published project", snap: ReviewSnapshot{Status: ReviewReady, Uploaded: true}, action: ActionDrop, err: ErrReviewUploaded},
		{name: "dropped project stays dropped", snap: ReviewSnapshot{Status: ReviewDropped, CanMark: true}, action: ActionMarkReview, err: ErrReviewDropped},
		{name: "dropped project is not a fix request", snap: ReviewSnapshot{Status: ReviewDropped}, action: ActionClearReview, err: ErrReviewDropped},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, changed, err := NextReviewStatus(tc.snap, tc.action)
			if !errors.Is(err, tc.err) {
				t.Fatalf("err=%v want %v", err, tc.err)
			}
			if status != tc.status || changed != tc.changed {
				t.Fatalf("status=%q changed=%v", status, changed)
			}
		})
	}
}

func TestReviewUserMessage(t *testing.T) {
	if ReviewUserMessage(nil) != "" {
		t.Fatal("nil error produced a message")
	}
	if ReviewUserMessage(ErrReviewUploaded) != "This project is already uploaded." {
		t.Fatal("uploaded message")
	}
	if ReviewUserMessage(ErrReviewNotUploaded) != "This project is not uploaded." {
		t.Fatal("not uploaded message")
	}
	if ReviewUserMessage(errors.New("db")) != "Could not update the project." {
		t.Fatal("unknown errors must stay generic")
	}
	if ReviewUserMessage(ErrReviewNote) != "Write a note, up to 4000 characters." {
		t.Fatal("note message")
	}
	if ReviewUserMessage(ErrReviewScheduled) != "This project is scheduled." {
		t.Fatal("scheduled message")
	}
	if ReviewUserMessage(ErrReviewNeedsThumbnail) != "Choose a rendered thumbnail first." {
		t.Fatal("thumbnail message")
	}
	if ReviewUserMessage(ErrReviewDropped) != "This project was dropped." {
		t.Fatal("dropped message")
	}
	if ReviewDropNote != "Dropped. Don't fix." {
		t.Fatal("drop note")
	}
}

func TestUnlockUploadedStatus(t *testing.T) {
	cases := []struct {
		name    string
		snap    ReviewSnapshot
		changed bool
		err     error
	}{
		{name: "approved upload opens", snap: ReviewSnapshot{Status: ReviewUpload, Uploaded: true, Scheduled: true}, changed: true},
		{name: "in review upload opens", snap: ReviewSnapshot{Status: ReviewReady, Uploaded: true}, changed: true},
		{name: "already working", snap: ReviewSnapshot{Uploaded: true}},
		{name: "not uploaded", snap: ReviewSnapshot{Status: ReviewUpload}, err: ErrReviewNotUploaded},
		{name: "archived", snap: ReviewSnapshot{Archived: true, Uploaded: true, Status: ReviewUpload}, err: ErrReviewArchived},
		{name: "dropped", snap: ReviewSnapshot{Status: ReviewDropped, Uploaded: true}, err: ErrReviewDropped},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed, err := UnlockUploadedStatus(tc.snap)
			if !errors.Is(err, tc.err) || changed != tc.changed {
				t.Fatalf("changed=%v err=%v", changed, err)
			}
		})
	}
	_, _, err := NextReviewStatus(ReviewSnapshot{Status: ReviewUpload, Uploaded: true, Reason: "bad cover"}, ActionClearApproval)
	if !errors.Is(err, ErrReviewUploaded) {
		t.Fatalf("send-back still refuses an upload: %v", err)
	}
}

func TestApprovedLockNamesUnlock(t *testing.T) {
	_, action, message, ok := Refusal(&pgconn.PgError{ConstraintName: "stitch_approved_locked"})
	if !ok || action != "request_changes" || !strings.Contains(message, "unlock_uploaded_stitch") || !strings.Contains(message, "return_stitch_to_review") {
		t.Fatalf("action=%s message=%s ok=%v", action, message, ok)
	}
	if !strings.Contains(ApprovedLockMessage, "YouTube id") {
		t.Fatal(ApprovedLockMessage)
	}
}

func TestNormalizeReviewNote(t *testing.T) {
	got, err := NormalizeReviewNote("  hold the cold open  ")
	if err != nil || got != "hold the cold open" {
		t.Fatalf("got %q err %v", got, err)
	}
	if _, err = NormalizeReviewNote("   "); !errors.Is(err, ErrReviewNote) {
		t.Fatalf("blank note: %v", err)
	}
	if _, err = NormalizeReviewNote(strings.Repeat("界", MaxReviewNoteRunes+1)); !errors.Is(err, ErrReviewNote) {
		t.Fatalf("long note: %v", err)
	}
	if _, err = NormalizeReviewNote(strings.Repeat("界", MaxReviewNoteRunes)); err != nil {
		t.Fatal(err)
	}
}

func TestComposeReviewNote(t *testing.T) {
	const weak = "Don't just describe what happens. Bait people into watching."
	got, err := ComposeReviewNote([]string{"weak_title"}, "")
	if err != nil || got != weak {
		t.Fatalf("weak title: %q %v", got, err)
	}
	got, err = ComposeReviewNote([]string{"weak_title"}, "jer, not jair")
	if err != nil || got != weak+"\n\njer, not jair" {
		t.Fatalf("extra: %q %v", got, err)
	}
	if _, err = ComposeReviewNote(nil, "   "); !errors.Is(err, ErrReviewNote) {
		t.Fatalf("blank: %v", err)
	}
	got, err = ComposeReviewNote([]string{"nope", "weak_title"}, "")
	if err != nil || got != weak {
		t.Fatalf("unknown: %q %v", got, err)
	}
	if _, err = ComposeReviewNote([]string{"nope"}, " "); !errors.Is(err, ErrReviewNote) {
		t.Fatalf("only unknown: %v", err)
	}
	got, err = ComposeReviewNote([]string{"facts", "weak_title", "weak_title", "not-a-key"}, "")
	want := weak + "\nA name or fact is wrong."
	if err != nil || got != want {
		t.Fatalf("duplicate: %q %v", got, err)
	}
	if _, err = ComposeReviewNote(nil, strings.Repeat("界", MaxReviewNoteRunes+1)); !errors.Is(err, ErrReviewNote) {
		t.Fatalf("long: %v", err)
	}
	if _, err = ComposeReviewNote([]string{"weak_title"}, strings.Repeat("a", MaxReviewNoteRunes)); !errors.Is(err, ErrReviewNote) {
		t.Fatalf("checked plus long extra: %v", err)
	}
}

func TestReviewChaptersIgnoreBadJSON(t *testing.T) {
	got := ReviewChapters([]byte(`[{"title":"Open","start_seconds":0},{"title":"Bit","start_seconds":75}]`))
	if len(got) != 2 || got[1].Title != "Bit" || got[1].StartSeconds != 75 {
		t.Fatalf("chapters: %+v", got)
	}
	if chapters := ReviewChapters([]byte(`{"nope":true}`)); len(chapters) != 0 {
		t.Fatalf("bad json: %+v", chapters)
	}
	if chapters := ReviewChapters(nil); len(chapters) != 0 {
		t.Fatalf("nil: %+v", chapters)
	}
}

func TestReviewMigrationHidesUploadedWork(t *testing.T) {
	raw, err := os.ReadFile("../db/sql/migrations/00202_stitch_project_review.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"review_status",
		"CHECK (review_status IN ('', 'review', 'upload'))",
		"idx_stitch_projects_review_gallery",
		"DROP COLUMN IF EXISTS review_status",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("migration missing %s", want)
		}
	}
	note, err := os.ReadFile("../db/sql/migrations/00203_stitch_review_note.sql")
	if err != nil {
		t.Fatal(err)
	}
	noteText := string(note)
	for _, want := range []string{
		"ADD COLUMN review_note text NOT NULL DEFAULT ''",
		"DROP COLUMN IF EXISTS review_note",
	} {
		if !strings.Contains(noteText, want) {
			t.Fatalf("note migration missing %s", want)
		}
	}
	queries, err := os.ReadFile("../db/sql/queries/stitch_review_queries.sql")
	if err != nil {
		t.Fatal(err)
	}
	queryText := string(queries)
	for _, want := range []string{
		"SetStitchReviewNote",
		"GetStitchReviewPreview",
		"review_status = 'review'",
		"superseded_at IS NULL",
		"file_deleted_at IS NULL",
		"COALESCE(j.project_revision, 0) = p.revision",
		"SetStitchReviewMarks",
		"p.review_marks",
		"DropStitchReview",
		"review_status = 'dropped'",
		"UnlockUploadedStitch",
		"upload_ready_revision = NULL",
	} {
		if !strings.Contains(queryText, want) {
			t.Fatalf("review queries missing %s", want)
		}
	}
	marks, err := os.ReadFile("../db/sql/migrations/00204_stitch_review_marks.sql")
	if err != nil {
		t.Fatal(err)
	}
	marksText := string(marks)
	for _, want := range []string{
		"ADD COLUMN review_marks jsonb NOT NULL DEFAULT '[]'::jsonb",
		"DROP COLUMN IF EXISTS review_marks",
	} {
		if !strings.Contains(marksText, want) {
			t.Fatalf("marks migration missing %s", want)
		}
	}
	approval, err := os.ReadFile("../db/sql/migrations/00208_stitch_approval_revision.sql")
	if err != nil {
		t.Fatal(err)
	}
	approvalText := string(approval)
	for _, want := range []string{
		"ADD COLUMN upload_ready_revision bigint",
		"SET upload_ready_revision = revision",
		"WHERE review_status = 'upload'",
		"DROP COLUMN IF EXISTS upload_ready_revision",
	} {
		if !strings.Contains(approvalText, want) {
			t.Fatalf("approval migration missing %s", want)
		}
	}
	storeSQL, err := os.ReadFile("../db/sql/queries/hand_internal_stitch_store.sql")
	if err != nil {
		t.Fatal(err)
	}
	storeText := string(storeSQL)
	for _, want := range []string{
		"WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN ''",
		"WHEN review_status='upload' AND upload_ready_revision IS DISTINCT FROM 0 THEN ''",
	} {
		if strings.Count(storeText, want) < 1 {
			t.Fatalf("revision write missing %s", want)
		}
	}
	if strings.Count(storeText, "$4 IS DISTINCT FROM upload_ready_revision") < 2 {
		t.Fatal("commit and undo both need to compare the saved approval revision")
	}
	if !strings.Contains(queryText, "p.revision = p.upload_ready_revision") || !strings.Contains(queryText, "p.revision IS DISTINCT FROM p.upload_ready_revision") || !strings.Contains(queryText, "THEN revision") {
		t.Fatal("review queries do not keep approval on the saved revision")
	}
	dropped, err := os.ReadFile("../db/sql/migrations/00217_stitch_review_dropped.sql")
	if err != nil {
		t.Fatal(err)
	}
	droppedText := string(dropped)
	for _, want := range []string{
		"DROP CONSTRAINT stitch_projects_review_status_check",
		"CHECK (review_status IN ('', 'review', 'upload', 'dropped'))",
		"SET review_status = '' WHERE review_status = 'dropped'",
	} {
		if !strings.Contains(droppedText, want) {
			t.Fatalf("dropped migration missing %s", want)
		}
	}
}

func TestReviewMarks(t *testing.T) {
	if ReviewClock(75_000_000) != "1:15" || ReviewClock(3_600_000_000) != "1:00:00" || ReviewSpanClock(2_000_000, 40_000_000) != "0:02–0:40" {
		t.Fatalf("clocks %s %s %s", ReviewClock(75_000_000), ReviewClock(3_600_000_000), ReviewSpanClock(2_000_000, 40_000_000))
	}
	if got := ReviewMarks([]byte(`not json`)); len(got) != 0 {
		t.Fatalf("bad json: %#v", got)
	}
	marks, err := AddReviewMark(nil, ReviewMark{Kind: ReviewMarker, StartUS: 12_000_000, Label: "  joke dies  "})
	if err != nil || len(marks) != 1 || marks[0].Label != "joke dies" || marks[0].EndUS != 0 {
		t.Fatalf("marker: %+v %v", marks, err)
	}
	marks, err = AddReviewMark(marks, ReviewMark{Kind: ReviewSection, StartUS: 40_000_000, EndUS: 12_000_000, Label: "recut"})
	if err != nil || marks[1].StartUS != 12_000_000 || marks[1].EndUS != 40_000_000 {
		t.Fatalf("section: %+v %v", marks, err)
	}
	if _, err = AddReviewMark(marks, ReviewMark{Kind: ReviewSection, StartUS: 1, EndUS: 1, Label: "same"}); !errors.Is(err, ErrReviewMarkRange) {
		t.Fatalf("range: %v", err)
	}
	if _, err = AddReviewMark(marks, ReviewMark{Kind: ReviewMarker, StartUS: 1, Label: " "}); !errors.Is(err, ErrReviewMarkLabel) {
		t.Fatalf("label: %v", err)
	}
	if ReviewUserMessage(ErrReviewMarkLabel) != "Name the moment, up to 80 characters." {
		t.Fatal(ReviewUserMessage(ErrReviewMarkLabel))
	}
	full := make([]ReviewMark, MaxReviewMarks)
	for i := range full {
		full[i] = ReviewMark{Kind: ReviewMarker, Label: "m", StartUS: int64(i)}
	}
	if _, err = AddReviewMark(full, ReviewMark{Kind: ReviewMarker, StartUS: 1, Label: "more"}); !errors.Is(err, ErrReviewMarkLimit) {
		t.Fatalf("limit: %v", err)
	}
	left, err := RemoveReviewMark(marks, 0)
	if err != nil || len(left) != 1 || left[0].Kind != ReviewSection {
		t.Fatalf("remove: %+v %v", left, err)
	}
	if _, err = RemoveReviewMark(left, 3); !errors.Is(err, ErrReviewMark) {
		t.Fatalf("missing: %v", err)
	}
	raw, err := MarshalReviewMarks(left)
	if err != nil {
		t.Fatal(err)
	}
	if again := ReviewMarks(raw); len(again) != 1 || again[0].Label != "recut" {
		t.Fatalf("round trip: %+v", again)
	}
}
