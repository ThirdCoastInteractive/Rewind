package stitch

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
)

// ReviewResult is the review status stored after a mark.
type ReviewResult struct {
	ProjectID pgtype.UUID
	Title     string
	Status    string
	Changed   bool
}

// LeaveReviewNote stores a note, then returns the project to working.
// The note is written only while the project is still in review. An empty note is refused.
func LeaveReviewNote(ctx context.Context, q *db.Queries, projectID, actor pgtype.UUID, note string) (ReviewResult, error) {
	note, err := NormalizeReviewNote(note)
	if err != nil {
		return ReviewResult{}, err
	}
	if q == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: projectID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	next, _, err := NextReviewStatus(reviewSnapshot(row), ActionClearReview)
	if err != nil {
		return ReviewResult{}, err
	}
	result, err := setReviewNote(ctx, q, row, actor, next, note)
	if err != nil {
		return ReviewResult{}, err
	}
	publishReviewNotice(ctx, q, reviewNotice{
		Result: result, Event: webhooks.EventStitchReviewSentBack,
		Note: note, Revision: row.Revision, Marks: ReviewMarks(row.ReviewMarks),
	})
	return result, nil
}

// ReturnToReview sends an approved project back to the review queue.
// The reason is stored as the review note. A scheduled or published project is refused.
func ReturnToReview(ctx context.Context, q *db.Queries, projectID, actor pgtype.UUID, reason string) (ReviewResult, error) {
	note, err := NormalizeReviewNote(reason)
	if err != nil {
		return ReviewResult{}, err
	}
	if q == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: projectID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	scheduled, err := q.StitchProjectIsScheduled(ctx, projectID)
	if err != nil {
		return ReviewResult{}, err
	}
	snap := reviewSnapshot(row)
	snap.Reason = note
	snap.Scheduled = scheduled
	next, _, err := NextReviewStatus(snap, ActionReturnReview)
	if err != nil {
		return ReviewResult{}, err
	}
	result, err := setReviewNote(ctx, q, row, actor, next, note)
	if err != nil {
		return ReviewResult{}, err
	}
	publishReviewNotice(ctx, q, reviewNotice{
		Result: result, Event: webhooks.EventStitchReviewReturned,
		Note: note, Revision: row.Revision, Marks: ReviewMarks(row.ReviewMarks),
	})
	return result, nil
}

// SendBackFromApproved clears upload approval and returns the project to working.
// The reason is stored as the review note. A planned calendar hold is released
// in the same transaction, including a locked hold. A scheduled or published
// item stays put, and a failed reason rolls the hold back.
func SendBackFromApproved(ctx context.Context, dbc *db.DatabaseConnection, projectID, actor pgtype.UUID, reason string) (ReviewResult, error) {
	note, err := NormalizeReviewNote(reason)
	if err != nil {
		return ReviewResult{}, err
	}
	if dbc == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return ReviewResult{}, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: projectID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	committed, err := q.StitchProjectHasCommittedSlot(ctx, projectID)
	if err != nil {
		return ReviewResult{}, err
	}
	if committed {
		return ReviewResult{}, ErrReviewScheduled
	}
	if err = q.ReleasePlannedStitchCalendar(ctx, projectID); err != nil {
		return ReviewResult{}, err
	}
	scheduled, err := q.StitchProjectIsScheduled(ctx, projectID)
	if err != nil {
		return ReviewResult{}, err
	}
	snap := reviewSnapshot(row)
	snap.Reason = note
	snap.Scheduled = scheduled
	next, _, err := NextReviewStatus(snap, ActionClearApproval)
	if err != nil {
		return ReviewResult{}, err
	}
	result, err := setReviewNote(ctx, q, row, actor, next, note)
	if err != nil {
		return ReviewResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ReviewResult{}, err
	}
	publishReviewNotice(ctx, dbc.Queries(ctx), reviewNotice{
		Result: result, Event: webhooks.EventStitchReviewSentBack,
		Note: note, Revision: row.Revision, Marks: ReviewMarks(row.ReviewMarks),
	})
	return result, nil
}

// DropFromApproved archives an approved project.
// A planned calendar hold is released in the same transaction. A scheduled or
// published item stays put. The stored note tells a later pass not to fix it.
func DropFromApproved(ctx context.Context, dbc *db.DatabaseConnection, projectID, actor pgtype.UUID) (ReviewResult, error) {
	if dbc == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return ReviewResult{}, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: projectID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	if row.Uploaded {
		return ReviewResult{}, ErrReviewUploaded
	}
	if row.ReviewStatus != ReviewUpload {
		return ReviewResult{}, ErrReviewNotReady
	}
	committed, err := q.StitchProjectHasCommittedSlot(ctx, projectID)
	if err != nil {
		return ReviewResult{}, err
	}
	if committed {
		return ReviewResult{}, ErrReviewScheduled
	}
	if err = q.ReleasePlannedStitchCalendar(ctx, projectID); err != nil {
		return ReviewResult{}, err
	}
	scheduled, err := q.StitchProjectIsScheduled(ctx, projectID)
	if err != nil {
		return ReviewResult{}, err
	}
	if scheduled {
		return ReviewResult{}, ErrReviewScheduled
	}
	n, err := q.DropApprovedStitchReview(ctx, &db.DropApprovedStitchReviewParams{ID: projectID, ReviewNote: ReviewDropNote})
	if err != nil {
		return ReviewResult{}, err
	}
	if n == 0 {
		return ReviewResult{}, ErrReviewConflict
	}
	if err = syncReviewNote(ctx, q, projectID, actor); err != nil {
		return ReviewResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ReviewResult{}, err
	}
	result := ReviewResult{ProjectID: row.ID, Title: row.Title, Status: ReviewDropped, Changed: true}
	publishReviewNotice(ctx, dbc.Queries(ctx), reviewNotice{
		Result: result, Event: webhooks.EventStitchReviewDropped,
		Note: ReviewDropNote, Revision: row.Revision,
	})
	return result, nil
}

func setReviewNote(ctx context.Context, q *db.Queries, row *db.GetStitchReviewStateRow, actor pgtype.UUID, next, note string) (ReviewResult, error) {
	return reviewTransaction(ctx, q, row.ID, func(locked *db.Queries) (ReviewResult, error) {
		q := locked
		if next == ReviewReady {
			if e := enforceReview(ctx, q, row, false); e != nil {
				return ReviewResult{}, e
			}
		}
		n, err := q.SetStitchReviewNote(ctx, &db.SetStitchReviewNoteParams{
			ID: row.ID, ActorID: actor, NextStatus: next, ReviewNote: note,
			ExpectedStatus: row.ReviewStatus, ExpectedNoteVersion: row.ReviewNoteVersion,
		})
		if err != nil {
			return ReviewResult{}, err
		}
		if n == 0 {
			return ReviewResult{}, ErrReviewConflict
		}
		return ReviewResult{ProjectID: row.ID, Title: row.Title, Status: next, Changed: true}, syncReviewNote(ctx, q, row.ID, actor)
	})
}

// ResubmitReviewWithResponse records what changed and queues the saved revision for human review.
func ResubmitReviewWithResponse(ctx context.Context, q *db.Queries, projectID, actor pgtype.UUID, response string, noteVersion, revision int64) (ReviewResult, error) {
	if q == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	return reviewTransaction(ctx, q, projectID, func(locked *db.Queries) (ReviewResult, error) {
		return resubmitReviewLocked(ctx, locked, projectID, actor, response, noteVersion, revision)
	})
}

func resubmitReviewLocked(ctx context.Context, q *db.Queries, projectID, actor pgtype.UUID, response string, noteVersion, revision int64) (ReviewResult, error) {
	response, err := NormalizeReviewNote(response)
	if err != nil {
		return ReviewResult{}, fmt.Errorf("review_response must be 1 to %d characters", MaxReviewNoteRunes)
	}
	if q == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ReviewResult{}, ErrNotFound
	}
	if err != nil {
		return ReviewResult{}, err
	}
	if _, _, err = NextReviewStatus(reviewSnapshot(row), ActionMarkReview); err != nil {
		return ReviewResult{}, err
	}
	if row.ReviewNoteVersion != noteVersion || row.Revision != revision {
		return ReviewResult{}, fmt.Errorf("%w: read the latest project and review feedback before responding", ErrReviewConflict)
	}
	if row.ReviewNote == "" {
		return ReviewResult{}, fmt.Errorf("this project has no review note to respond to")
	}
	result := ReviewResult{ProjectID: row.ID, Title: row.Title, Status: ReviewReady}
	if row.ReviewStatus == ReviewReady && row.ReviewResponse == response &&
		row.ReviewResponseRevision != nil && *row.ReviewResponseRevision == revision {
		return result, nil
	}
	if err = enforceReview(ctx, q, row, true); err != nil {
		return ReviewResult{}, err
	}
	n, err := q.ResubmitStitchReviewWithResponse(ctx, &db.ResubmitStitchReviewWithResponseParams{
		ID: projectID, ActorID: actor, Response: response,
		ExpectedNoteVersion: noteVersion, ExpectedRevision: revision,
	})
	if err != nil {
		return ReviewResult{}, err
	}
	if n == 0 {
		return ReviewResult{}, fmt.Errorf("%w: read the latest project and review feedback before responding", ErrReviewConflict)
	}
	result.Changed = true
	if err = syncReviewNote(ctx, q, projectID, actor); err != nil {
		return ReviewResult{}, err
	}
	publishReviewNotice(ctx, q, reviewNotice{
		Result: result, Event: webhooks.EventStitchReviewSubmitted,
		Response: response, Revision: revision,
	})
	return result, nil
}

// DropReview archives a project that is waiting for review.
// The stored note says not to fix it, and the project leaves the review queue.
// A project that is already dropped and archived is unchanged. A scheduled or
// published project is refused.
func DropReview(ctx context.Context, q *db.Queries, projectID, actor pgtype.UUID) (ReviewResult, error) {
	if q == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: projectID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	return reviewTransaction(ctx, q, row.ID, func(locked *db.Queries) (ReviewResult, error) {
		result, e := dropReviewRow(ctx, locked, row)
		if e == nil && result.Changed {
			e = syncReviewNote(ctx, locked, projectID, actor)
		}
		return result, e
	})
}

func dropReviewRow(ctx context.Context, q *db.Queries, row *db.GetStitchReviewStateRow) (ReviewResult, error) {
	if row == nil {
		return ReviewResult{}, ErrNotFound
	}
	if row.Archived && row.ReviewStatus == ReviewDropped {
		return ReviewResult{ProjectID: row.ID, Title: row.Title, Status: ReviewDropped}, nil
	}
	scheduled, err := q.StitchProjectIsScheduled(ctx, row.ID)
	if err != nil {
		return ReviewResult{}, err
	}
	snap := reviewSnapshot(row)
	snap.Scheduled = scheduled
	next, changed, err := NextReviewStatus(snap, ActionDrop)
	if err != nil {
		return ReviewResult{}, err
	}
	result := ReviewResult{ProjectID: row.ID, Title: row.Title, Status: next, Changed: changed}
	if !changed {
		return result, nil
	}
	n, err := q.DropStitchReview(ctx, &db.DropStitchReviewParams{ID: row.ID, ReviewNote: ReviewDropNote})
	if err != nil {
		return ReviewResult{}, err
	}
	if n > 0 {
		publishReviewNotice(ctx, q, reviewNotice{
			Result: result, Event: webhooks.EventStitchReviewDropped,
			Note: ReviewDropNote, Revision: row.Revision,
		})
		return result, nil
	}
	again, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: row.CreatedBy, ID: row.ID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	if again.Archived && again.ReviewStatus == ReviewDropped {
		return ReviewResult{ProjectID: again.ID, Title: again.Title, Status: ReviewDropped}, nil
	}
	scheduled, err = q.StitchProjectIsScheduled(ctx, again.ID)
	if err != nil {
		return ReviewResult{}, err
	}
	snap = reviewSnapshot(again)
	snap.Scheduled = scheduled
	_, changed, err = NextReviewStatus(snap, ActionDrop)
	if err != nil {
		return ReviewResult{}, err
	}
	if changed {
		return ReviewResult{}, ErrReviewConflict
	}
	return ReviewResult{ProjectID: again.ID, Title: again.Title, Status: ReviewDropped}, nil
}

func reviewSnapshot(row *db.GetStitchReviewStateRow) ReviewSnapshot {
	if row == nil {
		return ReviewSnapshot{}
	}
	return ReviewSnapshot{Status: row.ReviewStatus, Archived: row.Archived, Uploaded: row.Uploaded, CanMark: row.CanMark}
}

// ApplyReview stores the next review status for one project.
// An unchanged status does not write. A lost compare-and-swap reads the row again.
func ApplyReview(ctx context.Context, q *db.Queries, projectID, actor pgtype.UUID, action ReviewAction) (ReviewResult, error) {
	if q == nil || !projectID.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	if action == ActionMarkReview || action == ActionMarkUpload {
		return reviewTransaction(ctx, q, projectID, func(locked *db.Queries) (ReviewResult, error) {
			return applyReviewLocked(ctx, locked, projectID, actor, action)
		})
	}
	return applyReviewLocked(ctx, q, projectID, actor, action)
}

func applyReviewLocked(ctx context.Context, q *db.Queries, projectID, actor pgtype.UUID, action ReviewAction) (ReviewResult, error) {
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: projectID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	return applyReviewRow(ctx, q, row, actor, action)
}

func applyReviewRow(ctx context.Context, q *db.Queries, row *db.GetStitchReviewStateRow, actor pgtype.UUID, action ReviewAction) (ReviewResult, error) {
	if row == nil {
		return ReviewResult{}, ErrNotFound
	}
	next, changed, err := NextReviewStatus(reviewSnapshot(row), action)
	if err != nil {
		return ReviewResult{}, err
	}
	result := ReviewResult{ProjectID: row.ID, Title: row.Title, Status: next, Changed: changed}
	if !changed {
		return result, nil
	}
	if next == ReviewReady || next == ReviewUpload {
		if err = enforceReview(ctx, q, row, false); err != nil {
			return ReviewResult{}, err
		}
		if _, err = q.StitchProjectRenderedThumbnail(ctx, row.ID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ReviewResult{}, ErrReviewNeedsThumbnail
			}
			return ReviewResult{}, err
		}
	}
	n, err := q.SetStitchReviewStatus(ctx, &db.SetStitchReviewStatusParams{
		ReviewStatus: next, ActorID: actor, ID: row.ID, ExpectedStatus: row.ReviewStatus,
	})
	if err != nil {
		return ReviewResult{}, err
	}
	if n > 0 {
		if next == ReviewUpload && row.ReviewNote != "" {
			if err = syncReviewNote(ctx, q, row.ID, actor); err != nil {
				return ReviewResult{}, err
			}
		}
		publishReviewNotice(ctx, q, reviewNotice{
			Result: result, Event: reviewEventFor(action), Revision: row.Revision,
			Marks: reviewMarksFor(action, row.ReviewMarks),
		})
		return result, nil
	}
	again, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: actor, ID: row.ID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	next, changed, err = NextReviewStatus(reviewSnapshot(again), action)
	if err != nil {
		return ReviewResult{}, err
	}
	if changed {
		return ReviewResult{}, ErrReviewConflict
	}
	return ReviewResult{ProjectID: again.ID, Title: again.Title, Status: next}, nil
}

// UnlockUploaded returns an uploaded project to working so it can be edited and exported again.
// The YouTube id, upload rows, review note, and calendar rows stay. A scheduled or
// published slot does not move. A project that is already working is unchanged.
// Owner, editor grant, and admin match other stitch writes.
func (s *Store) UnlockUploaded(ctx context.Context, viewer, projectID pgtype.UUID) (ReviewResult, error) {
	if s == nil || s.db == nil || !projectID.Valid || !viewer.Valid {
		return ReviewResult{}, ErrNotFound
	}
	if _, err := s.ResolveOwner(ctx, viewer, projectID); err != nil {
		return ReviewResult{}, err
	}
	q := s.db.Queries(ctx)
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: viewer, ID: projectID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	return unlockUploadedRow(ctx, q, row, viewer)
}

func unlockUploadedRow(ctx context.Context, q *db.Queries, row *db.GetStitchReviewStateRow, viewer pgtype.UUID) (ReviewResult, error) {
	if row == nil {
		return ReviewResult{}, ErrNotFound
	}
	changed, err := UnlockUploadedStatus(reviewSnapshot(row))
	if err != nil {
		return ReviewResult{}, err
	}
	result := ReviewResult{ProjectID: row.ID, Title: row.Title, Status: ReviewWorking, Changed: changed}
	if !changed {
		return result, nil
	}
	n, err := q.UnlockUploadedStitch(ctx, &db.UnlockUploadedStitchParams{ID: row.ID, ExpectedStatus: row.ReviewStatus})
	if err != nil {
		return ReviewResult{}, err
	}
	if n > 0 {
		publishReviewNotice(ctx, q, reviewNotice{
			Result: result, Event: webhooks.EventStitchReviewUnlocked,
			Note: "The YouTube upload stays.", Revision: row.Revision,
		})
		return result, nil
	}
	again, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: viewer, ID: row.ID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ReviewResult{}, ErrNotFound
		}
		return ReviewResult{}, err
	}
	changed, err = UnlockUploadedStatus(reviewSnapshot(again))
	if err != nil {
		return ReviewResult{}, err
	}
	if changed {
		return ReviewResult{}, ErrReviewConflict
	}
	return ReviewResult{ProjectID: again.ID, Title: again.Title, Status: ReviewWorking}, nil
}
