package stitch

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// ApprovedLockMessage is what an edit sees when the approved cut is locked.
// Reopen the review explicitly, or unlock an uploaded project.
const ApprovedLockMessage = "This project is approved. Request another review with return_stitch_to_review. An uploaded project uses unlock_uploaded_stitch. The YouTube id and calendar slot stay."

// Refusal maps a review or approved-project lock to the state a caller can take.
// ok is false for every other error.
func Refusal(err error) (state, action, message string, ok bool) {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return "", "", "", false
	}
	switch pgErr.ConstraintName {
	case "stitch_review_locked":
		return "in_review", "stop", "Project is in review. If you submitted it, withdraw with return_stitch_from_review before editing.", true
	case "stitch_approved_locked":
		return "approved", "request_changes", ApprovedLockMessage, true
	default:
		return "", "", "", false
	}
}
