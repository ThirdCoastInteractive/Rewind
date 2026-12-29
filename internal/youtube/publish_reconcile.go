package youtube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/webhooks"
)

// ReconcileAcceptedUploads verifies video IDs already returned by YouTube.
// A readback never starts another media transfer.
func ReconcileAcceptedUploads(ctx context.Context, dbc *db.DatabaseConnection, client Client) error {
	q := dbc.Queries(ctx)
	pending, err := q.ListYouTubeReadbackPending(ctx)
	if err != nil || len(pending) == 0 {
		return err
	}
	credentials, err := q.ListActiveYouTubeCredentials(ctx)
	if err != nil {
		return err
	}
	httpClient := client.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	tokenURL := client.TokenURL
	if tokenURL == "" {
		tokenURL = defaultTokenURL
	}
	for _, row := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		message := "Could not verify the accepted video with an active YouTube account"
		var processing string
		for _, credential := range credentials {
			if row.ReadbackAccountID.Valid && credential.ID != row.ReadbackAccountID {
				continue
			}
			account := Account{ClientID: credential.ClientID, ClientSecret: credential.ClientSecret, RefreshToken: credential.RefreshToken}
			access, tokenErr := refreshAccess(ctx, httpClient, tokenURL, account)
			if tokenErr != nil {
				message = tokenErr.Error()
				continue
			}
			status, readErr := client.processingStatus(ctx, httpClient, access, row.YoutubeVideoID)
			if readErr != nil {
				message = readErr.Error()
				continue
			}
			if status != "" {
				processing = status
				message = "YouTube processing status: " + status
				break
			}
		}
		export := Export{Kind: row.ExportKind, ID: row.ExportID, ProjectID: row.ProjectID}
		if processing == "processing" || processing == "succeeded" {
			if err := confirmYouTubeUpload(ctx, q, export, row.YoutubeVideoID, processing); err == nil {
				events.Default.Notify("youtube_uploads_changed")
				data := confirmedUploadData(export, row.YoutubeVideoID, row.Privacy, row.ScheduledPublishAt, pgtype.Timestamptz{Time: time.Now(), Valid: true})
				markConfirmed(data)
				data["processing_status"] = processing
				if err := webhooks.Publish(ctx, q, webhooks.EventYouTubePublished, pgtype.UUID{}, data); err != nil {
					return err
				}
				continue
			} else {
				message = err.Error()
			}
		}
		if err := q.NoteYouTubeReadbackPending(ctx, &db.NoteYouTubeReadbackPendingParams{
			ExportKind: row.ExportKind, ExportID: row.ExportID, YoutubeVideoID: row.YoutubeVideoID,
			Message: message, ProcessingStatus: processing,
		}); err != nil {
			return err
		}
	}
	return nil
}

// confirmYouTubeUploadFn writes the tracking row and the project id together.
// Tests replace it to simulate a crash after YouTube accepts the upload.
var confirmYouTubeUploadFn = confirmYouTubeUpload

func confirmYouTubeUpload(ctx context.Context, q *db.Queries, export Export, videoID, processing string) error {
	txq, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	n, err := txq.FinishYouTubeUpload(ctx, &db.FinishYouTubeUploadParams{
		YoutubeVideoID: videoID, ProcessingStatus: processing,
		ExportKind: export.Kind, ExportID: export.ID,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("youtube upload was not saved")
	}
	if err = writeProjectYouTubeID(ctx, txq, export.ProjectID, videoID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func writeProjectYouTubeID(ctx context.Context, q *db.Queries, project pgtype.UUID, videoID string) error {
	if !project.Valid {
		return nil
	}
	videoID = strings.TrimSpace(videoID)
	id := videoID
	if reuploadConfirmed(ctx) {
		if err := q.SetProjectYouTubeID(ctx, &db.SetProjectYouTubeIDParams{YoutubeVideoID: &id, ID: project}); err != nil {
			return err
		}
		return q.SetCalendarYouTubeIDByProject(ctx, &db.SetCalendarYouTubeIDByProjectParams{YoutubeVideoID: &id, ProjectID: project})
	}
	n, err := q.SetProjectYouTubeIDIfBlank(ctx, &db.SetProjectYouTubeIDIfBlankParams{
		YoutubeVideoID: &id, ID: project,
	})
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	current, err := q.StitchProjectYouTubeVideoID(ctx, project)
	if err != nil {
		if isNoRows(err) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(current) == "" || current == videoID {
		return nil
	}
	return fmt.Errorf("project already has youtube video %s", current)
}

// AttachConfirmedVideoID writes a person's video id onto the project and the stuck upload.
// It does not call YouTube and does not insert a failure event.
func AttachConfirmedVideoID(ctx context.Context, dbc *db.DatabaseConnection, person, project pgtype.UUID, videoID string) (map[string]any, error) {
	if dbc == nil {
		return nil, fmt.Errorf("database is required")
	}
	if !person.Valid {
		return nil, fmt.Errorf("a person must attach the video id")
	}
	if !project.Valid {
		return nil, fmt.Errorf("stitch project is required")
	}
	normalized, err := stitch.NormalizeYouTubeVideoID(&videoID)
	if err != nil {
		return nil, err
	}
	if normalized == nil || strings.TrimSpace(*normalized) == "" {
		return nil, fmt.Errorf("youtube video id is required")
	}
	q := dbc.Queries(ctx)
	txq, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = txq.LockYouTubeProjectPublish(ctx, project.String()); err != nil {
		return nil, err
	}
	current, err := txq.StitchProjectYouTubeVideoID(ctx, project)
	if err != nil && !isNoRows(err) {
		return nil, err
	}
	current = strings.TrimSpace(current)
	export := Export{Kind: "stitch", ProjectID: project}
	if current != "" && current != *normalized {
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return holdResult(export, StateConfirmedOnYouTube, ActionRepairCover, current, holdMessage(StateConfirmedOnYouTube)), nil
	}
	hold, err := txq.LockOldestYouTubeHold(ctx, project)
	if err != nil {
		if isNoRows(err) {
			if current == *normalized {
				if err = tx.Commit(ctx); err != nil {
					return nil, err
				}
				return holdResult(export, StateConfirmedOnYouTube, ActionRepairCover, current, holdMessage(StateConfirmedOnYouTube)), nil
			}
			return nil, fmt.Errorf("this upload is not waiting for reconciliation")
		}
		return nil, err
	}
	if current == "" {
		n, err := txq.SetProjectYouTubeIDIfBlank(ctx, &db.SetProjectYouTubeIDIfBlankParams{YoutubeVideoID: normalized, ID: project})
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, fmt.Errorf("could not save the youtube id on the project")
		}
	}
	n, err := txq.AttachYouTubeHold(ctx, &db.AttachYouTubeHoldParams{
		YoutubeVideoID: *normalized, ExportKind: hold.ExportKind, ExportID: hold.ExportID,
	})
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, fmt.Errorf("this upload is not waiting for reconciliation")
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	events.Default.Notify("youtube_uploads_changed")
	export.Kind = hold.ExportKind
	export.ID = hold.ExportID
	return holdResult(export, StateConfirmedOnYouTube, ActionRepairCover, *normalized, holdMessage(StateConfirmedOnYouTube)), nil
}

// AuthorizeProjectRecovery saves one recovery permission without starting a transfer.
// Callers must check project access. Both browser and MCP callers attribute the
// authorization to their authenticated user and record why recovery is needed.
func AuthorizeProjectRecovery(ctx context.Context, dbc *db.DatabaseConnection, person, project pgtype.UUID, reason string) (*db.AuthorizeYouTubeReconcileRow, error) {
	return authorizeProjectRecovery(ctx, dbc, person, project, reason, true)
}

func authorizeProjectRecovery(ctx context.Context, dbc *db.DatabaseConnection, person, project pgtype.UUID, reason string, requireMissing bool) (*db.AuthorizeYouTubeReconcileRow, error) {
	if dbc == nil {
		return nil, fmt.Errorf("database is required")
	}
	if !person.Valid {
		return nil, fmt.Errorf("a person must authorize the attempt")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len([]rune(reason)) > 4000 {
		return nil, fmt.Errorf("write a reason, up to 4000 characters")
	}
	if !project.Valid {
		return nil, fmt.Errorf("stitch project is required")
	}
	q := dbc.Queries(ctx)
	txq, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = txq.LockYouTubeProjectPublish(ctx, project.String()); err != nil {
		return nil, err
	}
	decision, err := readPublishDecision(ctx, txq, Export{Kind: "stitch", ProjectID: project}, time.Now())
	if err != nil {
		return nil, err
	}
	if requireMissing && (decision.State != StateNeedsReconciliation || decision.Result["youtube_video_id"] != nil && decision.Result["youtube_video_id"] != "") {
		return nil, fmt.Errorf("upload is not recoverable: %s; do not restart an active or accepted upload", decision.State)
	}
	// Resolve before saving permission so a project without a usable export
	// cannot acquire an authorization that points nowhere.
	if _, err := txq.LatestReadyYouTubeExport(ctx, project); requireMissing && err != nil {
		return nil, fmt.Errorf("no ready export is available for this project: %w", err)
	}
	hold, err := txq.LockOldestYouTubeHold(ctx, project)
	if err != nil {
		if isNoRows(err) {
			return nil, fmt.Errorf("this upload is not waiting for reconciliation")
		}
		return nil, err
	}
	auth, err := txq.AuthorizeYouTubeReconcile(ctx, &db.AuthorizeYouTubeReconcileParams{
		PersonID: person, Reason: reason, ExportKind: hold.ExportKind, ExportID: hold.ExportID, ProjectID: project,
	})
	if err != nil {
		if isNoRows(err) {
			return nil, fmt.Errorf("this upload is not waiting for reconciliation")
		}
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	events.Default.Notify("youtube_uploads_changed")
	return auth, nil
}

// AuthorizeOneAttempt records permission to recover the project, then uploads its newest ready export once.
func AuthorizeOneAttempt(ctx context.Context, dbc *db.DatabaseConnection, client Client, person, project pgtype.UUID, reason string) (map[string]any, error) {
	auth, err := authorizeProjectRecovery(ctx, dbc, person, project, reason, false)
	if err != nil {
		return nil, err
	}
	q := dbc.Queries(ctx)
	target := auth.ExportID
	if auth.ExportKind == "stitch" {
		target, err = q.LatestReadyYouTubeExport(ctx, project)
		if err != nil {
			return nil, fmt.Errorf("no ready export is available for this project: %w", err)
		}
	}
	export, err := ResolveExport(ctx, q, target)
	if err != nil {
		return nil, err
	}
	if export.ProjectID.Valid && export.ProjectID != project {
		return nil, fmt.Errorf("export does not belong to this project")
	}
	export.ProjectID = project
	publishAt := ""
	if auth.ScheduledPublishAt.Valid {
		publishAt = auth.ScheduledPublishAt.Time.UTC().Format(time.RFC3339)
	}
	title, description, playlist := export.Title, "", ""
	var tags []string
	if export.Kind == "stitch" {
		pack, err := q.GetStitchYouTubePackaging(ctx, project)
		if err != nil {
			return nil, err
		}
		title, description, tags, playlist = pack.Title, pack.Description, pack.Tags, pack.YoutubePlaylist
		var stored []stitch.YouTubeChapter
		if len(pack.YoutubeChapters) > 0 {
			if err := json.Unmarshal(pack.YoutubeChapters, &stored); err != nil {
				return nil, err
			}
		}
		chapters := make([]Chapter, 0, len(stored))
		for _, chapter := range stored {
			chapters = append(chapters, Chapter{Title: chapter.Title, StartSeconds: chapter.StartSeconds})
		}
		description, err = WithChapters(description, chapters)
		if err != nil {
			return nil, err
		}
	}
	return Publish(ctx, dbc, client, export, title, description, tags, auth.Privacy, publishAt, pgtype.UUID{}, playlist, "", false)
}
