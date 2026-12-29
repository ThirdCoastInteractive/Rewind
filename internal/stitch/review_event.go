package stitch

import (
	"context"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
)

// reviewNotice is one saved review transition. Changed false does not publish.
type reviewNotice struct {
	Result   ReviewResult
	Event    string
	Note     string
	Response string
	Revision int64
	Marks    []ReviewMark
}

// publishReviewNotice records a review-queue webhook for the project owner and editors.
// A failure does not undo the review write. An unchanged status does not publish.
func publishReviewNotice(ctx context.Context, q *db.Queries, notice reviewNotice) {
	if q == nil || !notice.Result.Changed || notice.Event == "" || !notice.Result.ProjectID.Valid {
		return
	}
	data := reviewNoticeData(notice)
	if row, err := q.GetStitchProjectEvent(ctx, notice.Result.ProjectID); err == nil && row != nil && row.FolderID.Valid {
		data["folder_id"] = row.FolderID.String()
	}
	if err := webhooks.Publish(ctx, q, notice.Event, pgtype.UUID{}, data); err != nil {
		slog.Warn("stitch review event", "project_id", notice.Result.ProjectID.String(), "event", notice.Event, "error", err)
	}
}

// NoteReviewDrift publishes when a project write moved the review status
// without a review action. before is the effective status from before the write.
// A failure does not undo the write. An unchanged status does not publish.
func NoteReviewDrift(ctx context.Context, q *db.Queries, project, viewer pgtype.UUID, before string) {
	if q == nil || !project.Valid || !viewer.Valid || before == "" {
		return
	}
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: viewer, ID: project})
	if err != nil || row == nil || row.ReviewStatus == before {
		return
	}
	event, note := reviewDrift(before, row.ReviewStatus)
	if event == "" {
		return
	}
	publishReviewNotice(ctx, q, reviewNotice{
		Result:   ReviewResult{ProjectID: row.ID, Title: row.Title, Status: row.ReviewStatus, Changed: true},
		Event:    event,
		Note:     note,
		Revision: row.Revision,
	})
}

// PublishReviewWithdrawn records that an agent pulled its own submission back to working.
func PublishReviewWithdrawn(ctx context.Context, q *db.Queries, project, viewer pgtype.UUID, title string) {
	if q == nil || !project.Valid {
		return
	}
	revision := int64(0)
	if viewer.Valid {
		if row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: viewer, ID: project}); err == nil && row != nil {
			revision = row.Revision
			if title == "" {
				title = row.Title
			}
		}
	}
	publishReviewNotice(ctx, q, reviewNotice{
		Result:   ReviewResult{ProjectID: project, Title: title, Status: ReviewWorking, Changed: true},
		Event:    webhooks.EventStitchReviewWithdrawn,
		Revision: revision,
	})
}

// ReviewStatus is the effective review status. An approved project whose revision
// moved on is working. Callers use it to notice a later drift.
func ReviewStatus(ctx context.Context, q *db.Queries, user, project pgtype.UUID) string {
	if q == nil || !user.Valid || !project.Valid {
		return ""
	}
	row, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: user, ID: project})
	if err != nil || row == nil {
		return ""
	}
	return row.ReviewStatus
}

func reviewDrift(before, after string) (event, note string) {
	switch {
	case before == ReviewUpload && after == ReviewReady:
		return webhooks.EventStitchReviewReopened, "The cover changed."
	case before == ReviewUpload && after == ReviewWorking:
		return webhooks.EventStitchReviewRevised, "A newer revision cleared upload approval."
	default:
		return "", ""
	}
}

func reviewMarksFor(action ReviewAction, raw []byte) []ReviewMark {
	switch action {
	case ActionClearReview, ActionClearApproval, ActionReturnReview:
		return ReviewMarks(raw)
	default:
		return nil
	}
}

func reviewEventFor(action ReviewAction) string {
	switch action {
	case ActionMarkReview:
		return webhooks.EventStitchReviewSubmitted
	case ActionMarkUpload:
		return webhooks.EventStitchReviewApproved
	case ActionClearReview, ActionClearApproval:
		return webhooks.EventStitchReviewSentBack
	case ActionReturnReview:
		return webhooks.EventStitchReviewReturned
	case ActionDrop:
		return webhooks.EventStitchReviewDropped
	default:
		return ""
	}
}

func reviewNoticeData(notice reviewNotice) map[string]any {
	note := strings.TrimSpace(notice.Note)
	response := strings.TrimSpace(notice.Response)
	data := map[string]any{
		"project_id":    notice.Result.ProjectID.String(),
		"title":         notice.Result.Title,
		"review_status": notice.Result.Status,
		"revision":      notice.Revision,
		"summary":       reviewSummary(notice.Event, notice.Result.Title, note, response),
	}
	if note != "" {
		data["review_note"] = note
	}
	if response != "" {
		data["review_response"] = response
	}
	if len(notice.Marks) > 0 {
		data["review_marks"] = notice.Marks
	}
	return data
}

func reviewSummary(event, title, note, response string) string {
	var verb string
	switch event {
	case webhooks.EventStitchReviewSubmitted:
		verb = "Submitted for review"
	case webhooks.EventStitchReviewSentBack:
		verb = "Sent back"
	case webhooks.EventStitchReviewApproved:
		verb = "Approved"
	case webhooks.EventStitchReviewDropped:
		verb = "Dropped"
	case webhooks.EventStitchReviewReturned:
		verb = "Returned to review"
	case webhooks.EventStitchReviewWithdrawn:
		verb = "Withdrawn"
	case webhooks.EventStitchReviewReopened:
		verb = "Back in review"
	case webhooks.EventStitchReviewRevised:
		verb = "Approval cleared"
	case webhooks.EventStitchReviewUnlocked:
		verb = "Unlocked"
	default:
		return ""
	}
	line := verb + ": " + strings.TrimSpace(title)
	detail := note
	if detail == "" {
		detail = response
	}
	if detail != "" {
		line += ". " + detail
	}
	return line
}
