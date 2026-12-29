// package video_api provides video-related API handlers.
package video_api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const maxBulkDelete = 200

func canDeleteLibraryRow(sm *auth.SessionManager, c echo.Context, userID, archivedBy string) bool {
	return libraryRowDeletable(sm.GetAccessLevel(c.Request()) == auth.AccessAdmin, userID == archivedBy, common.LiveWorkspaceWrite())
}

func libraryRowDeletable(admin, owner, liveWorkspace bool) bool {
	return admin || owner || liveWorkspace
}

// HandleDelete serves DELETE /videos/:id, soft-deleting a video and its associated data.
func HandleDelete(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.String(401, "unauthorized")
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		videoRow, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		if !canDeleteLibraryRow(sm, c, userID, videoRow.ArchivedBy.String()) {
			return c.String(403, "forbidden")
		}

		deleteDisk := isTruthyQueryParam(c.QueryParam("delete_disk"))
		if deleteDisk {
			plan, err := scheduleVideoCleanup(c.Request().Context(), dbc, videoUUID, userID, false)
			if err != nil {
				return c.String(409, "could not schedule cleanup: "+err.Error())
			}
			if strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
				return datastar.NewSSE(c.Response().Writer, c.Request()).ExecuteScript("window.location.href = '/videos';")
			}
			return c.JSON(200, map[string]any{"status": "scheduled", "video_id": videoUUID.String(), "deletion_id": plan.DeletionID, "purge_after": plan.PurgeAfter})
		}
		_, hasLocal := safeVideoDirForDeletion(videoUUID)

		ctx := c.Request().Context()
		committed, purgeErr := CommitMediaPurge(ctx, dbc, videoRow, deleteDisk, func() error {
			_, err := deleteVideoDB(ctx, dbc, videoUUID, false)
			return err
		})
		if !committed {
			return c.String(500, "failed to delete video")
		}

		diskDeleted := false
		var diskError string
		if purgeErr != nil {
			diskError = purgeErr.Error()
			slog.Error("video deleted but media cleanup incomplete", "video_id", videoUUID, "error", purgeErr)
		} else if removeLocalDir(deleteDisk, hasLocal) {
			diskDeleted = true
		}

		return writeDeleteResult(c, videoUUID.String(), diskDeleted, diskError)
	}
}

func writeDeleteResult(c echo.Context, videoID string, diskDeleted bool, diskError string) error {
	resp := map[string]any{"status": "deleted", "video_id": videoID, "disk_deleted": diskDeleted}
	if diskError != "" {
		resp["status"] = "cleanup_incomplete"
		resp["disk_error"] = diskError
	}
	if strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if diskError != "" {
			// Keep the warning visible until the user leaves. Do not redirect away
			// from a partial success or offer to delete the now-absent row again.
			return sse.PatchElements(`<div id="video-delete-result" role="alert" class="fixed bottom-4 left-4 right-4 z-50 border-2 border-red-500 bg-black p-4 text-white"><p>The library entry was deleted, but media cleanup failed. Files remain on disk and need cleanup. The failure has been logged.</p><a href="/videos" class="underline">Return to videos</a></div>`, datastar.WithSelector("body"), datastar.WithModeAppend())
		}
		return sse.ExecuteScript("window.location.href = '/videos';")
	}
	return c.JSON(200, resp)
}

// HandleBulkDelete serves POST /videos/bulk-delete, deleting all selected library videos.
// Streams progress via SSE as each video finishes so the UI can show live feedback.
// DataStar signals: selectedVideoIds, bulkDeleteDisk, bulkArchiveProjects, plus list filter signals for refresh.
// Note: do not use underscore-prefixed signal names for values the backend needs —
// Datastar excludes them from request payloads by default.
func HandleBulkDelete(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.String(401, "unauthorized")
		}

		var sig struct {
			AssetFilters        map[string]bool `json:"assetFilters"`
			RequiredAssets      []string        `json:"requiredAssets"`
			SelectedVideoIDs    []string        `json:"selectedVideoIds"`
			BulkDeleteDisk      bool            `json:"bulkDeleteDisk"`
			BulkArchiveProjects bool            `json:"bulkArchiveProjects"`
			// List filters — used to re-render the grid after deletion.
			Query      string   `json:"q"`
			Sort       string   `json:"sort"`
			Duration   string   `json:"duration"`
			Uploader   string   `json:"uploader"`
			Tags       []string `json:"tags"`
			TagIDs     []string `json:"tagIds"`
			DateType   *string  `json:"dateType"`
			DateFrom   *string  `json:"dateFrom"`
			DateTo     *string  `json:"dateTo"`
			HasClips   bool     `json:"hasClips"`
			HasMarkers bool     `json:"hasMarkers"`
			Page       int      `json:"page"`
			PageSize   int      `json:"pageSize"`
		}
		// Must ReadSignals BEFORE opening the SSE stream (body is consumed).
		_ = datastar.ReadSignals(c.Request(), &sig)

		ids := parseVideoUUIDs(sig.SelectedVideoIDs)
		if len(ids) == 0 {
			return c.String(400, "no videos selected")
		}
		if len(ids) > maxBulkDelete {
			return c.String(400, fmt.Sprintf("too many videos selected (max %d)", maxBulkDelete))
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		total := len(ids)

		// Open SSE immediately so the client can stream progress while disk I/O runs.
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())

		// Acknowledge intent + clear selection so the bulk bar swaps to the progress UI.
		_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
			Active:  true,
			Done:    0,
			Total:   total,
			Skipped: 0,
			Status:  fmt.Sprintf("Deleting 0/%d…", total),
			// Drop selection so the action bar hides; progress bar takes over.
			ClearSelection: true,
		})

		deleted := 0
		skipped := 0
		archivedProjects := 0
		diskDeleted, cleanupFailed := 0, 0

		for i, videoUUID := range ids {
			if sse.IsClosed() {
				slog.Info("bulk video delete aborted (client closed SSE)",
					"deleted", deleted, "skipped", skipped, "requested", total, "user_id", userID)
				return nil
			}

			idStr := videoUUID.String()
			title := idStr
			videoRow, err := common.RequireVideo(c, q, videoUUID, plugin.ActionVideoWrite)
			if err != nil {
				skipped++
				_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
					Active: true, Done: deleted, Total: total, Skipped: skipped,
					Status: fmt.Sprintf("Skipping (no permission): %s", truncateRunes(idStr, 40)),
				})
				_ = sse.RemoveElementf(`[data-video-id="%s"]`, idStr)
				continue
			}
			if videoRow.Title != "" {
				title = videoRow.Title
			}
			if !canDeleteLibraryRow(sm, c, userID, videoRow.ArchivedBy.String()) {
				skipped++
				_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
					Active: true, Done: deleted, Total: total, Skipped: skipped,
					Status: fmt.Sprintf("Skipping (no permission): %s", truncateRunes(title, 40)),
				})
				continue
			}

			_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
				Active: true, Done: deleted, Total: total, Skipped: skipped,
				Status: fmt.Sprintf("Deleting %d/%d — %s", i+1, total, truncateRunes(title, 48)),
			})
			if sig.BulkDeleteDisk {
				plan, err := scheduleVideoCleanup(ctx, dbc, videoUUID, userID, sig.BulkArchiveProjects)
				if err != nil {
					skipped++
					_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{Active: true, Done: deleted, Total: total, Skipped: skipped, Status: "Could not schedule " + truncateRunes(title, 40)})
					continue
				}
				deleted++
				archivedProjects += plan.ArchivedProjects
				_ = sse.RemoveElementf(`[data-video-id="%s"]`, idStr)
				_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{Active: true, Done: deleted, Total: total, Skipped: skipped, Status: fmt.Sprintf("Scheduled %d/%d", deleted, total)})
				continue
			}

			_, hadDisk := safeVideoDirForDeletion(videoUUID)
			archived := int64(0)
			committed, purgeErr := CommitMediaPurge(ctx, dbc, videoRow, sig.BulkDeleteDisk, func() error {
				n, err := deleteVideoDB(ctx, dbc, videoUUID, sig.BulkArchiveProjects)
				archived = n
				return err
			})
			if !committed {
				skipped++
				_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
					Active: true, Done: deleted, Total: total, Skipped: skipped,
					Status: fmt.Sprintf("Failed: %s", truncateRunes(title, 40)),
				})
				continue
			}
			deleted++
			archivedProjects += int(archived)

			// Drop the card as soon as the DB row is gone — disk I/O may still run.
			_ = sse.RemoveElementf(`[data-video-id="%s"]`, idStr)

			if purgeErr != nil {
				cleanupFailed++
				slog.Warn("bulk delete media cleanup incomplete", "video_id", videoUUID, "error", purgeErr)
			} else if sig.BulkDeleteDisk && hadDisk {
				diskDeleted++
			}

			_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
				Active: true, Done: deleted, Total: total, Skipped: skipped,
				Status: fmt.Sprintf("Deleted %d/%d", deleted, total),
			})
		}

		slog.Info("bulk video delete finished",
			"deleted", deleted,
			"skipped", skipped,
			"disk_deleted", diskDeleted,
			"requested", total,
			"user_id", userID,
		)

		// Final status before grid refresh.
		status := fmt.Sprintf("Done — deleted %d", deleted)
		if sig.BulkDeleteDisk {
			status = fmt.Sprintf("Done — scheduled %d", deleted)
		}
		if skipped > 0 {
			status = fmt.Sprintf("Done — deleted %d, skipped %d", deleted, skipped)
			if sig.BulkDeleteDisk {
				status = fmt.Sprintf("Done — scheduled %d, skipped %d", deleted, skipped)
			}
		}
		if archivedProjects > 0 {
			status += fmt.Sprintf(", archived %d stitch projects", archivedProjects)
		}
		if cleanupFailed > 0 {
			status += fmt.Sprintf(". Cleanup incomplete for %d videos; retained files need retry.", cleanupFailed)
		}
		_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
			Active: true, Done: deleted, Total: total, Skipped: skipped, Status: status,
		})

		listSig := &videosListSignals{
			Query:          sig.Query,
			Sort:           sig.Sort,
			Duration:       sig.Duration,
			Uploader:       sig.Uploader,
			Tags:           sig.Tags,
			TagIDs:         sig.TagIDs,
			DateType:       sig.DateType,
			DateFrom:       sig.DateFrom,
			DateTo:         sig.DateTo,
			AssetFilters:   sig.AssetFilters,
			RequiredAssets: sig.RequiredAssets,
			HasClips:       sig.HasClips,
			HasMarkers:     sig.HasMarkers,
			Page:           sig.Page,
			PageSize:       sig.PageSize,
		}
		if err := patchVideosList(c, dbc, sse, listSig); err != nil {
			// Still clear the progress UI even if refresh fails.
			_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{Active: false, Status: status + " (refresh failed)"})
			return err
		}

		_ = patchBulkDeleteProgress(sse, bulkDeleteProgress{
			Active:         false,
			Done:           deleted,
			Total:          total,
			Skipped:        skipped,
			Status:         status,
			ClearSelection: true,
			ClearDiskFlag:  true,
		})
		return nil
	}
}

func scheduleVideoCleanup(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, actor string, archiveProjects bool) (*storage.PlanResult, error) {
	plan, err := storage.PlanDelete(ctx, dbc, storage.Video, uuid.UUID(id.Bytes), storage.MediaRoot())
	if err != nil {
		return nil, err
	}
	// Disk cleanup refuses live clips. Archiving the projects that cite this
	// video also archives those clips; otherwise the video would still be skipped.
	if err := storage.Execute(ctx, dbc, plan, actor, archiveProjects, time.Nanosecond, archiveProjects); err != nil {
		return nil, err
	}
	return plan, nil
}

type bulkDeleteProgress struct {
	Active         bool
	Done           int
	Total          int
	Skipped        int
	Status         string
	ClearSelection bool
	ClearDiskFlag  bool
}

func patchBulkDeleteProgress(sse *datastar.ServerSentEventGenerator, p bulkDeleteProgress) error {
	payload := map[string]any{
		"bulkDeleteActive":  p.Active,
		"bulkDeleteDone":    p.Done,
		"bulkDeleteTotal":   p.Total,
		"bulkDeleteSkipped": p.Skipped,
		"bulkDeleteStatus":  p.Status,
	}
	if p.ClearSelection {
		payload["selectedVideoIds"] = []string{}
	}
	if p.ClearDiskFlag {
		payload["bulkDeleteDisk"] = false
		payload["bulkArchiveProjects"] = false
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return sse.PatchSignals(b)
}

func truncateRunes(s string, max int) string {
	if max <= 0 || s == "" {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

// deleteVideoDB removes a video and its non-cascading related rows in a transaction.
func deleteVideoDB(ctx context.Context, dbc *db.DatabaseConnection, videoUUID pgtype.UUID, archiveProjects bool) (int64, error) {
	tx, err := dbc.Begin(ctx)
	if err != nil {
		slog.Error("failed to begin transaction", "error", err, "video_id", videoUUID)
		return 0, err
	}
	defer tx.Rollback(ctx)

	qtx := dbc.Queries(ctx).WithTx(tx)

	var archived int64
	if archiveProjects {
		n, err := qtx.ArchiveStitchProjectsForVideo(ctx, videoUUID)
		if err != nil {
			slog.Error("failed to archive stitch projects for video", "error", err, "video_id", videoUUID)
			return 0, err
		}
		archived = n
	}

	if err := qtx.ClearVideoFromJobs(ctx, videoUUID); err != nil {
		slog.Error("failed to clear video references from jobs", "error", err, "video_id", videoUUID)
		return 0, err
	}
	if err := qtx.DeleteClipsByVideo(ctx, videoUUID); err != nil {
		slog.Error("failed to delete clips for video", "error", err, "video_id", videoUUID)
		return 0, err
	}
	if err := qtx.DeleteMarkersByVideo(ctx, videoUUID); err != nil {
		slog.Error("failed to delete markers for video", "error", err, "video_id", videoUUID)
		return 0, err
	}
	// context_window_sets cascade from videos. Chunks reference the set
	// without a cascade on databases that have not applied that constraint yet.
	if err := sqlcQueries(tx).DeleteDeleteVideoDBArgs(ctx, videoUUID); err != nil {
		slog.Error("failed to delete context chunks for video", "error", err, "video_id", videoUUID)
		return 0, err
	}
	if err := qtx.DeleteVideo(ctx, videoUUID); err != nil {
		slog.Error("failed to delete video", "error", err, "video_id", videoUUID)
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("failed to commit delete video transaction", "error", err, "video_id", videoUUID)
		return 0, err
	}
	return archived, nil
}

// parseVideoUUIDs parses id strings into a UUID slice, skipping invalid entries.
func parseVideoUUIDs(ids []string) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, s := range ids {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		g, err := uuid.Parse(s)
		if err != nil {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, pgtype.UUID{Bytes: [16]byte(g), Valid: true})
	}
	return out
}
