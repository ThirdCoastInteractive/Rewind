package youtube

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/webhooks"
)

// Export is a finished file that can be uploaded.
type Export struct {
	Kind      string
	ID        pgtype.UUID
	CreatedBy pgtype.UUID
	ProjectID pgtype.UUID
	Title     string
	FilePath  string
	ChannelID pgtype.UUID
}

// Publish uploads one ready export and emits youtube.published once.
// youtube.failed is inserted only when a new attempt reached YouTube and the row
// moved to failed. A confirmed project, an in-progress transfer, and a stuck
// upload return state and allowed_action without another upload or failure event.
// Missing credentials fail with youtube_not_configured and do not upload.
func publish(ctx context.Context, q *db.Queries, client Client, export Export, title, description string, tags []string, privacy, publishAt string, channelID pgtype.UUID, playlist, thumbnail string, notifySubscribers bool) (map[string]any, error) {
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	if !export.ID.Valid || (export.Kind != "clip" && export.Kind != "stitch") {
		return stoppedResult(export, "export identity is invalid")
	}
	if strings.TrimSpace(title) == "" {
		title = strings.TrimSpace(export.Title)
	}
	if err := ValidateUploadMetadata(title, description, tags); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var fingerprint fileFingerprint
	var fingerprintErr error
	if strings.TrimSpace(export.FilePath) == "" {
		fingerprintErr = fmt.Errorf("export is not ready")
	} else {
		fingerprint, fingerprintErr = getExportFingerprint(export.FilePath, exportRoot())
	}
	held, claimed, status, at, err := beginPublish(ctx, q, export, privacy, publishAt, fingerprint, fingerprintErr, now)
	if held != nil {
		return held, nil
	}
	if err != nil || !claimed {
		if err == nil {
			err = fmt.Errorf("export is not ready")
		}
		return stoppedResult(export, err.Error())
	}
	// The upload row exists. A caller disconnect must not abandon the transfer
	// or the status write. A retry sees the claim and does not start another.
	ctx = context.WithoutCancel(ctx)
	rows, err := q.ListActiveYouTubeCredentials(ctx)
	if err != nil {
		_ = markUploadOutcome(ctx, q, export, "failed", "", "", "youtube_not_configured")
		return stoppedResult(export, "youtube_not_configured")
	}
	account, err := PickAccount(rows, channelID)
	if err != nil {
		_ = markUploadOutcome(ctx, q, export, "failed", "", "", "youtube_not_configured")
		return stoppedResult(export, "youtube_not_configured")
	}
	uploaded, err := client.upload(ctx, account, Request{
		FilePath:          export.FilePath,
		Title:             title,
		Description:       description,
		Tags:              tags,
		Privacy:           status,
		PublishAt:         at,
		NotifySubscribers: notifySubscribers,
		Playlist:          playlist,
		Thumbnail:         thumbnail,
	}, func(videoID string) error {
		n, err := q.RecordAcceptedYouTubeVideo(ctx, &db.RecordAcceptedYouTubeVideoParams{
			YoutubeVideoID: videoID, AccountID: account.ID, ExportKind: export.Kind, ExportID: export.ID,
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("youtube accepted video but the upload claim was no longer active")
		}
		return nil
	})
	if err != nil {
		state := "unknown"
		if !uploadErrorMayHaveReachedYouTube(err) {
			state = "failed"
		}
		_ = markUploadOutcome(ctx, q, export, state, uploaded.VideoID, uploaded.ProcessingStatus, err.Error())
		if state == "failed" {
			noteYouTubeFailed(ctx, q, export, err.Error())
			return stoppedResult(export, err.Error())
		}
		return holdResult(export, StateNeedsReconciliation, ActionStop, uploaded.VideoID, holdMessage(StateNeedsReconciliation)), nil
	}
	if uploaded.VideoID == "" || (uploaded.ProcessingStatus != "processing" && uploaded.ProcessingStatus != "succeeded") {
		message := "youtube upload did not reach an accepted processing state"
		_ = markUploadOutcome(ctx, q, export, "unknown", uploaded.VideoID, uploaded.ProcessingStatus, message)
		return holdResult(export, StateNeedsReconciliation, ActionStop, uploaded.VideoID, holdMessage(StateNeedsReconciliation)), nil
	}
	if finishErr := confirmYouTubeUploadFn(ctx, q, export, uploaded.VideoID, uploaded.ProcessingStatus); finishErr != nil {
		_ = markUploadOutcome(ctx, q, export, "unknown", uploaded.VideoID, uploaded.ProcessingStatus, finishErr.Error())
		return holdResult(export, StateNeedsReconciliation, ActionStop, uploaded.VideoID, holdMessage(StateNeedsReconciliation)), nil
	}
	events.Default.Notify("youtube_uploads_changed")
	tracked, getErr := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: export.Kind, ExportID: export.ID})
	data := confirmedUploadData(export, uploaded.VideoID, privacyOr(status), nullableTimestamp(at), pgtype.Timestamptz{})
	if getErr == nil {
		data = confirmedUploadData(export, tracked.YoutubeVideoID, tracked.Privacy, tracked.ScheduledPublishAt, tracked.UploadedAt)
	}
	markConfirmed(data)
	data["processing_status"] = uploaded.ProcessingStatus
	data["file_deleted_after_upload"] = false
	data["thumbnail_status"] = "applied"
	if strings.TrimSpace(thumbnail) == "" {
		data["thumbnail_status"] = "missing"
	} else if strings.Contains(uploaded.Warning, "thumbnail was not set") {
		data["thumbnail_status"] = "failed"
	}
	if uploaded.Warning != "" {
		data["warning"] = uploaded.Warning
	}
	if err = webhooks.Publish(ctx, q, webhooks.EventYouTubePublished, pgtype.UUID{}, data); err != nil {
		data["warning"] = appendWarning(data["warning"], "uploaded; publish event could not be recorded: "+err.Error())
	}
	data["published"] = true
	return data, nil
}

func uploadErrorMayHaveReachedYouTube(err error) bool {
	var ambiguous ambiguousUploadError
	return errors.As(err, &ambiguous)
}

func confirmedUploadData(export Export, videoID, privacy string, scheduledAt, uploadedAt pgtype.Timestamptz) map[string]any {
	data := map[string]any{"export_id": export.ID.String(), "youtube_video_id": videoID, "privacy": privacy}
	if export.ProjectID.Valid {
		data["project_id"] = export.ProjectID.String()
	}
	if scheduledAt.Valid {
		data["publish_at"] = scheduledAt.Time.UTC().Format(time.RFC3339)
	}
	if uploadedAt.Valid {
		data["uploaded_at"] = uploadedAt.Time.UTC().Format(time.RFC3339)
	}
	return data
}

func nullableTimestamp(value string) pgtype.Timestamptz {
	if value == "" {
		return pgtype.Timestamptz{}
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func markUploadOutcome(ctx context.Context, q *db.Queries, export Export, status, videoID, processing, message string) error {
	err := q.MarkYouTubeUploadOutcome(ctx, &db.MarkYouTubeUploadOutcomeParams{
		Status: status, YoutubeVideoID: videoID, ProcessingStatus: processing,
		LastError: message, ExportKind: export.Kind, ExportID: export.ID,
	})
	events.Default.Notify("youtube_uploads_changed")
	return err
}
func appendWarning(existing any, warning string) string {
	if prior, ok := existing.(string); ok && strings.TrimSpace(prior) != "" {
		return prior + "; " + warning
	}
	return warning
}

func exportRoot() string {
	if root := strings.TrimSpace(os.Getenv("EXPORTS_DIR")); root != "" {
		return root
	}
	return "/exports"
}

type fileFingerprint struct {
	Size       int64
	ModifiedAt time.Time
}

func thumbnailPathInsideExports(path string) error {
	absRoot, absPath, err := exportAbs(path, exportRoot())
	if err != nil || !pathInsideRoot(absRoot, absPath) {
		return fmt.Errorf("custom thumbnail file is outside the exports directory")
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("custom thumbnail file is outside the exports directory")
	}
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(absPath) || !pathInsideRoot(absRoot, resolved) {
		return fmt.Errorf("custom thumbnail file is outside the exports directory")
	}
	return nil
}

func exportAbs(path, root string) (absRoot, absPath string, err error) {
	rootPath, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	absRoot, err = filepath.Abs(rootPath)
	if err != nil {
		return "", "", err
	}
	absPath, err = filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	return absRoot, absPath, nil
}

func pathInsideRoot(absRoot, absPath string) bool {
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func getExportFingerprint(path, root string) (fileFingerprint, error) {
	absRoot, absPath, err := exportAbs(path, root)
	if err != nil {
		return fileFingerprint{}, fmt.Errorf("export root is unavailable")
	}
	if !pathInsideRoot(absRoot, absPath) {
		return fileFingerprint{}, fmt.Errorf("export file is outside the configured export directory")
	}
	lstat, err := os.Lstat(absPath)
	if err != nil {
		return fileFingerprint{}, fmt.Errorf("export file is missing: %w", err)
	}
	if lstat.Mode()&os.ModeSymlink != 0 || !lstat.Mode().IsRegular() || lstat.Size() <= 0 {
		return fileFingerprint{}, fmt.Errorf("export file must be a non-symlink regular file")
	}
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return fileFingerprint{}, fmt.Errorf("export file is missing: %w", err)
	}
	// Export files are stored under a canonical root. Reject a path that reaches
	// the same file through a symlinked parent as well as a symlinked leaf; this
	// keeps cleanup and the exact-path reference check anchored to one name.
	if filepath.Clean(resolved) != filepath.Clean(absPath) {
		return fileFingerprint{}, fmt.Errorf("export file path must not traverse symlinks")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return fileFingerprint{}, fmt.Errorf("export file is not a regular file")
	}
	rel, err := filepath.Rel(absRoot, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fileFingerprint{}, fmt.Errorf("export file resolves outside the configured export directory")
	}
	return fileFingerprint{Size: info.Size(), ModifiedAt: info.ModTime().UTC()}, nil
}

func cleanupUploadedExport(ctx context.Context, q *db.Queries, export Export, root string, expected fileFingerprint) error {
	actual, err := getExportFingerprint(export.FilePath, root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if actual.Size != expected.Size || !actual.ModifiedAt.Equal(expected.ModifiedAt) {
		return fmt.Errorf("export file changed after upload; retaining it")
	}
	resolved, err := filepath.EvalSymlinks(export.FilePath)
	if err != nil {
		return fmt.Errorf("export file is missing: %w", err)
	}
	count, err := q.CountOtherExportsUsingPath(ctx, &db.CountOtherExportsUsingPathParams{FilePath: export.FilePath, ExportKind: export.Kind, ExportID: export.ID})
	if err != nil {
		return fmt.Errorf("could not verify export file references")
	}
	if count != 0 {
		return fmt.Errorf("export file is still referenced by another export")
	}
	if err = os.Remove(resolved); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove export file")
	}
	return nil
}

func privacyOr(privacy string) string {
	privacy = strings.ToLower(strings.TrimSpace(privacy))
	if privacy == "" {
		return "private"
	}
	return privacy
}

// ResolveExport finds a ready stitch export or clip export.
func ResolveExport(ctx context.Context, q *db.Queries, id pgtype.UUID) (Export, error) {
	stitchRow, err := q.GetStitchExportForPublish(ctx, id)
	if err == nil && stitchRow != nil {
		if stitchRow.RenderKind != "" && stitchRow.RenderKind != "export" {
			return Export{}, fmt.Errorf("export is not ready")
		}
		if stitchRow.Status != db.ExportStatusReady || strings.TrimSpace(stitchRow.FilePath) == "" {
			return Export{}, fmt.Errorf("export is not ready")
		}
		return Export{
			Kind:      "stitch",
			ID:        stitchRow.ID,
			CreatedBy: stitchRow.CreatedBy,
			ProjectID: stitchRow.ProjectID,
			Title:     stitchRow.Title,
			FilePath:  stitchRow.FilePath,
		}, nil
	}
	if err != nil && !isNoRows(err) {
		return Export{}, err
	}
	clipRow, err := q.GetClipExportForPublish(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return Export{}, fmt.Errorf("export not found")
		}
		return Export{}, err
	}
	if clipRow == nil || clipRow.Status != db.ExportStatusReady || strings.TrimSpace(clipRow.FilePath) == "" {
		return Export{}, fmt.Errorf("export is not ready")
	}
	return Export{
		Kind:      "clip",
		ID:        clipRow.ID,
		CreatedBy: clipRow.CreatedBy,
		FilePath:  clipRow.FilePath,
		Title:     "Rewind export",
	}, nil
}

func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
