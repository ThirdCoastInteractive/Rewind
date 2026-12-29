package youtube

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
)

type reconcileAttemptKey struct{}
type reuploadConfirmKey struct{}

// WithReuploadConfirm explicitly authorizes creating another YouTube video.
// Every confirmed upload requires this, regardless of its visibility or availability.
func WithReuploadConfirm(ctx context.Context) context.Context {
	return context.WithValue(ctx, reuploadConfirmKey{}, true)
}

func reuploadConfirmed(ctx context.Context) bool {
	allowed, _ := ctx.Value(reuploadConfirmKey{}).(bool)
	return allowed
}

// WithReconcileAttempt is retained for existing callers. Permission now comes
// from the durable, unconsumed authorization on the upload row for every caller.
func WithReconcileAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, reconcileAttemptKey{}, true)
}

func reconcileAttempt(ctx context.Context) bool {
	allowed, _ := ctx.Value(reconcileAttemptKey{}).(bool)
	return allowed
}

type publishDecision struct {
	Blocked       bool
	State         string
	Result        map[string]any
	ReconcileOpen bool
}

func beginPublish(ctx context.Context, q *db.Queries, export Export, privacy, publishAt string, fp fileFingerprint, fpErr error, now time.Time) (map[string]any, bool, string, string, error) {
	txq, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return nil, false, "", "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if export.ProjectID.Valid {
		if err = txq.LockYouTubeProjectPublish(ctx, export.ProjectID.String()); err != nil {
			return nil, false, "", "", err
		}
	}
	decision, err := readPublishDecision(ctx, txq, export, now)
	if err != nil {
		return nil, false, "", "", err
	}
	// Authorization is durable. A disconnected browser or a later MCP call can
	// consume the same one-time permission; only the atomic claim consumes it.
	allow := decision.ReconcileOpen
	replace := reuploadConfirmed(ctx) && decision.State == StateConfirmedOnYouTube
	if decision.Blocked && !allow && !replace {
		if err = tx.Commit(ctx); err != nil {
			return nil, false, "", "", err
		}
		return decision.Result, false, "", "", nil
	}
	if fpErr != nil {
		return nil, false, "", "", fpErr
	}
	status, at, err := NormalizePrivacy(privacy, publishAt, now)
	if err != nil {
		return nil, false, "", "", err
	}
	if export.Kind == "stitch" && export.ProjectID.Valid {
		latest, err := txq.LatestReadyYouTubeExport(ctx, export.ProjectID)
		if err != nil {
			return nil, false, "", "", fmt.Errorf("no ready export is available for this project: %w", err)
		}
		if latest != export.ID {
			return latestPublishResult(export, latest), false, "", "", nil
		}
		if allow {
			n, err := txq.PrepareYouTubeProjectRecovery(ctx, &db.PrepareYouTubeProjectRecoveryParams{
				ExportID: export.ID, ProjectID: export.ProjectID, Privacy: privacyOr(status),
				ScheduledPublishAt: nullableTimestamp(at), FileSizeBytes: fp.Size, FileModifiedAtNs: fp.ModifiedAt.UnixNano(),
			})
			if err != nil || n != 1 {
				return nil, false, "", "", fmt.Errorf("could not prepare the authorized recovery: %v", err)
			}
		}
	}
	if _, err = txq.ClaimYouTubeUpload(ctx, &db.ClaimYouTubeUploadParams{
		ExportKind: export.Kind, ExportID: export.ID, ProjectID: export.ProjectID,
		Privacy: privacyOr(status), ScheduledPublishAt: nullableTimestamp(at),
		FileSizeBytes: fp.Size, FileModifiedAtNs: fp.ModifiedAt.UnixNano(),
		AllowReconcile: allow, AllowReupload: replace,
	}); err != nil {
		if !isNoRows(err) {
			return nil, false, "", "", err
		}
		if allow {
			// Roll back the authorization copy as well if the render ceased to
			// be eligible between validation and its atomic claim.
			return nil, false, "", "", fmt.Errorf("the newest export is no longer ready; recovery permission was not consumed")
		}
		decision, err = readPublishDecision(ctx, txq, export, now)
		if err != nil {
			return nil, false, "", "", err
		}
		if decision.Blocked {
			if err = tx.Commit(ctx); err != nil {
				return nil, false, "", "", err
			}
			return decision.Result, false, "", "", nil
		}
		return nil, false, "", "", fmt.Errorf("export is not ready")
	}
	if allow && export.Kind == "stitch" && export.ProjectID.Valid {
		if err = txq.RetireYouTubeRecoveryHolds(ctx, &db.RetireYouTubeRecoveryHoldsParams{ProjectID: export.ProjectID, ExportID: export.ID}); err != nil {
			return nil, false, "", "", err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, false, "", "", err
	}
	return nil, true, status, at, nil
}

func readPublishDecision(ctx context.Context, q *db.Queries, export Export, now time.Time) (publishDecision, error) {
	projectVideo := ""
	if export.ProjectID.Valid {
		id, err := q.StitchProjectYouTubeVideoID(ctx, export.ProjectID)
		if err != nil && !isNoRows(err) {
			return publishDecision{}, err
		}
		if err == nil {
			projectVideo = strings.TrimSpace(id)
		}
	}
	rows, err := q.ListYouTubePublishRows(ctx, &db.ListYouTubePublishRowsParams{
		ProjectID: export.ProjectID, ExportKind: export.Kind, ExportID: export.ID,
	})
	if err != nil {
		return publishDecision{}, err
	}
	holds := make([]PublishHold, 0, len(rows))
	open := false
	var uploaded *db.ListYouTubePublishRowsRow
	for _, row := range rows {
		if row == nil {
			continue
		}
		holds = append(holds, PublishHold{Status: row.Status, VideoID: row.YoutubeVideoID, UpdatedAt: timestampTime(row.UpdatedAt), ReconcileOpen: reconcileFlag(row.ReconcileOpen)})
		if reconcileFlag(row.ReconcileOpen) && (row.ExportKind == export.Kind && row.ExportID == export.ID || export.Kind == "stitch" && export.ProjectID.Valid) {
			open = true
		}
		if row.Status == "uploaded" && strings.TrimSpace(row.YoutubeVideoID) != "" && uploaded == nil {
			uploaded = row
		}
	}
	state, action, videoID, blocked := ClassifyProjectPublish(projectVideo, holds, now)
	if !blocked {
		return publishDecision{ReconcileOpen: open}, nil
	}
	result := holdResult(export, state, action, videoID, holdMessage(state))
	if state == StateNeedsReconciliation {
		if export.ProjectID.Valid && videoID == "" {
			result["allowed_action"] = "authorize_youtube_upload_recovery"
		}
		for _, row := range rows {
			if row != nil && reconcileFlag(row.ReconcileOpen) {
				target := row.ExportID
				if export.Kind == "stitch" && export.ProjectID.Valid {
					latest, err := q.LatestReadyYouTubeExport(ctx, export.ProjectID)
					if err != nil {
						return publishDecision{}, err
					}
					target = latest
					open = export.ID == latest
				}
				result["authorized_export_id"] = target.String()
				result["allowed_action"] = "publish_export_to_youtube"
				result["message"] = "A person already authorized recovery. Publish authorized_export_id, the newest ready export, to consume that permission once."
				break
			}
		}
	}
	if state == StateConfirmedOnYouTube && uploaded != nil {
		result = confirmedUploadData(export, uploaded.YoutubeVideoID, uploaded.Privacy, uploaded.ScheduledPublishAt, pgtype.Timestamptz{})
		markConfirmed(result)
		result["message"] = holdMessage(state)
	}
	return publishDecision{
		Blocked: true, State: state, Result: result,
		ReconcileOpen: open && state == StateNeedsReconciliation,
	}, nil
}

func latestPublishResult(export Export, latest pgtype.UUID) map[string]any {
	result := holdResult(export, "needs_latest_export", "publish_export_to_youtube", "", "This export has been replaced. Publish latest_export_id, the newest ready export.")
	result["latest_export_id"] = latest.String()
	return result
}

func holdMessage(state string) string {
	switch state {
	case StateConfirmedOnYouTube:
		return "This project is already on YouTube."
	case StateAlreadyInProgress:
		return "Upload is already in progress. Wait."
	default:
		return "Upload needs reconciliation. Check whether YouTube accepted it. Attach the confirmed video id, or use authorize_youtube_upload_recovery with a reason to authorize the newest export."
	}
}

func reconcileFlag(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case *bool:
		return typed != nil && *typed
	default:
		return false
	}
}

func noteYouTubeFailed(ctx context.Context, q *db.Queries, export Export, message string) {
	if q == nil || !youtubeFailureReached(message) {
		return
	}
	recorded, err := q.YouTubeFailureAlreadyRecorded(ctx, &db.YouTubeFailureAlreadyRecordedParams{
		ExportID: export.ID.String(), Error: message,
	})
	if err != nil || recorded {
		return
	}
	_ = webhooks.Publish(ctx, q, webhooks.EventYouTubeFailed, pgtype.UUID{}, map[string]any{
		"export_id": export.ID.String(),
		"error":     message,
	})
}

func youtubeFailureReached(message string) bool {
	switch strings.TrimSpace(message) {
	case "", "youtube_not_configured", "youtube token refresh failed", "export file is missing", "export is not ready", "export identity is invalid", "title is required":
		return false
	default:
		return true
	}
}
