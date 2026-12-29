package youtube

import (
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	// StateConfirmedOnYouTube means the project id and an uploaded row agree, or one of them is set.
	StateConfirmedOnYouTube = "confirmed_on_youtube"
	// StateAlreadyInProgress means a transfer for this project is still running.
	StateAlreadyInProgress = "already_in_progress"
	// StateNeedsReconciliation means YouTube may already have the video and Rewind does not have the id.
	StateNeedsReconciliation = "needs_reconciliation"
	// StateScheduledInRewind means the calendar has a time and no upload has started.
	StateScheduledInRewind = "scheduled_in_rewind"
	// StateNeedsSlot means the project has no calendar publish time.
	StateNeedsSlot = "needs_slot"
	// StateUploadedToYouTube means a transfer started and YouTube has not confirmed it.
	StateUploadedToYouTube = "uploaded_to_youtube"
	// StateExternalDrift means YouTube Studio's time differs from the calendar time.
	StateExternalDrift = "external_drift"

	// ActionRepairCover is the existing thumbnail repair. It does not upload another video.
	ActionRepairCover = "repair_cover"
	// ActionWait means the caller leaves the in-progress transfer alone.
	ActionWait = "wait"
	// ActionStop means this call is finished.
	ActionStop = "stop"
	// ActionAssignSlot is the existing assign_project_to_slot tool.
	ActionAssignSlot = "assign_project_to_slot"
	// ActionRescheduleItem is the existing reschedule_item tool.
	ActionRescheduleItem = "reschedule_item"

	// StaleUploadAfter is how long an uploading row with no video id stays in progress.
	// Older than that, YouTube may already have accepted the transfer.
	StaleUploadAfter = 6 * time.Hour
)

// PublishHold is one upload row used to decide whether another upload may start.
type PublishHold struct {
	Status        string
	VideoID       string
	UpdatedAt     time.Time
	ReconcileOpen bool
}

// ClassifyProjectPublish reports the project state. blocked means do not start an upload.
// A confirmed id wins. An unknown row, an uploading row that already has an id, or an
// uploading row with no id older than StaleUploadAfter needs a person. A fresh uploading
// row waits. Failed and deleted rows do not block.
func ClassifyProjectPublish(projectVideoID string, holds []PublishHold, now time.Time) (state, action, videoID string, blocked bool) {
	projectVideoID = strings.TrimSpace(projectVideoID)
	if projectVideoID != "" {
		return StateConfirmedOnYouTube, ActionRepairCover, projectVideoID, true
	}
	var uploaded, hinted string
	reconcile := false
	inProgress := false
	for _, hold := range holds {
		id := strings.TrimSpace(hold.VideoID)
		switch hold.Status {
		case "uploaded":
			if id != "" {
				uploaded = id
			}
		case "unknown":
			reconcile = true
			if hinted == "" {
				hinted = id
			}
		case "uploading":
			if hold.ReconcileOpen || id != "" || staleUpload(hold.UpdatedAt, now) {
				reconcile = true
				if hinted == "" {
					hinted = id
				}
				continue
			}
			inProgress = true
		}
	}
	if uploaded != "" {
		return StateConfirmedOnYouTube, ActionRepairCover, uploaded, true
	}
	if inProgress {
		return StateAlreadyInProgress, ActionWait, "", true
	}
	if reconcile {
		return StateNeedsReconciliation, ActionStop, hinted, true
	}
	return "", "", "", false
}

func staleUpload(updated, now time.Time) bool {
	if updated.IsZero() {
		return true
	}
	return now.Sub(updated) > StaleUploadAfter
}

func holdResult(export Export, state, action, videoID, message string) map[string]any {
	data := map[string]any{
		"published":      state == StateConfirmedOnYouTube && videoID != "",
		"state":          state,
		"allowed_action": action,
		"retryable":      false,
		"export_id":      export.ID.String(),
		"message":        message,
	}
	if export.ProjectID.Valid {
		data["project_id"] = export.ProjectID.String()
	}
	if videoID != "" {
		data["youtube_video_id"] = videoID
	}
	return data
}

func externalDriftResult(export Export, youtubeAt, calendarAt time.Time) map[string]any {
	data := holdResult(export, StateExternalDrift, ActionStop, "", "YouTube's publish time differs from the calendar. Stop. Rewind will not push a correction.")
	data["publish_at"] = calendarAt.UTC().Format(time.RFC3339)
	data["youtube_publish_at"] = youtubeAt.UTC().Format(time.RFC3339)
	return data
}

func markConfirmed(data map[string]any) {
	data["state"] = StateConfirmedOnYouTube
	data["allowed_action"] = ActionRepairCover
	data["retryable"] = false
	data["published"] = true
}

func stoppedResult(export Export, message string) (map[string]any, error) {
	data := map[string]any{
		"published":      false,
		"state":          "failed",
		"allowed_action": ActionStop,
		"retryable":      false,
		"error":          message,
		"export_id":      export.ID.String(),
	}
	if export.ProjectID.Valid {
		data["project_id"] = export.ProjectID.String()
	}
	return data, fmt.Errorf("%s", message)
}

func timestampTime(ts pgtype.Timestamptz) time.Time {
	if !ts.Valid {
		return time.Time{}
	}
	return ts.Time
}
