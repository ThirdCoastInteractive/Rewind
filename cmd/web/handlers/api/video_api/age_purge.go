package video_api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

// Age purge skips protected videos and videos on a protected channel.
// Deleting a selected video does not consult that flag.
// Files stay unless the request sets purgeDisk.

type purgeSignals struct {
	videosListSignals
	PurgeAmount json.RawMessage `json:"purgeAmount"`
	PurgeUnit   string          `json:"purgeUnit"`
	PurgeBasis  string          `json:"purgeBasis"`
	PurgeDisk   bool            `json:"purgeDisk"`
}

type purgePlan struct {
	Amount         int
	Unit           string
	Basis          string
	Disk           bool
	Cutoff         time.Time
	ArchivedBefore pgtype.Timestamptz
	UploadedBefore pgtype.Date
}

func HandlePurgePreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return c.String(401, "unauthorized")
		}
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "forbidden")
		}
		sig, err := readPurgeSignals(c)
		if err != nil {
			return c.String(400, "could not read purge settings")
		}
		plan, err := planPurge(sig, time.Now())
		if err != nil {
			return patchPurge(c, map[string]any{
				"purgeActive":    false,
				"purgePreviewed": false,
				"purgeStatus":    err.Error(),
			})
		}
		row, err := dbc.Queries(c.Request().Context()).CountVideosForPurge(c.Request().Context(), purgeCountParams(c, plan))
		if err != nil || row == nil {
			slog.Error("count videos for purge", "error", err)
			return patchPurge(c, map[string]any{
				"purgeActive":    false,
				"purgePreviewed": false,
				"purgeStatus":    "Could not count videos.",
			})
		}
		return patchPurge(c, map[string]any{
			"purgeActive":    false,
			"purgePreviewed": true,
			"purgeEligible":  row.Eligible,
			"purgeKept":      row.Kept,
			"purgeStatus":    purgePreviewStatus(plan, row.Eligible, row.Kept, row.EligibleBytes),
		})
	}
}

func HandlePurge(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.String(401, "unauthorized")
		}
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "forbidden")
		}
		sig, err := readPurgeSignals(c)
		if err != nil {
			return c.String(400, "could not read purge settings")
		}
		plan, err := planPurge(sig, time.Now())
		if err != nil {
			return patchPurge(c, map[string]any{
				"purgeActive":    false,
				"purgePreviewed": false,
				"purgeStatus":    err.Error(),
			})
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		ids, err := q.ListVideoIDsForPurge(ctx, purgeListParams(c, plan))
		if err != nil {
			slog.Error("list videos for purge", "error", err)
			return patchPurge(c, map[string]any{
				"purgeActive":    false,
				"purgePreviewed": false,
				"purgeStatus":    "Could not list videos.",
			})
		}

		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		total := len(ids)
		_ = patchPurgeSignals(sse, map[string]any{
			"purgeActive":    true,
			"purgePreviewed": true,
			"purgeDone":      0,
			"purgeTotal":     total,
			"purgeSkipped":   0,
			"purgeEligible":  total,
			"purgeStatus":    fmt.Sprintf("Deleting 0/%d…", total),
		})
		if total == 0 {
			_ = patchPurgeSignals(sse, map[string]any{
				"purgeActive":    false,
				"purgePreviewed": true,
				"purgeEligible":  0,
				"purgeDisk":      false,
				"purgeStatus":    "Nothing to delete.",
			})
			return nil
		}

		deleted, skipped, diskDeleted, cleanupFailed := 0, 0, 0, 0
		for i, videoUUID := range ids {
			if sse.IsClosed() {
				slog.Info("library purge aborted", "deleted", deleted, "skipped", skipped, "requested", total, "user_id", userID)
				return nil
			}
			title := videoUUID.String()
			videoRow, err := common.RequireVideo(c, q, videoUUID, plugin.ActionVideoWrite)
			if err != nil || videoRow == nil || !canDeleteLibraryRow(sm, c, userID, videoRow.ArchivedBy.String()) {
				skipped++
				_ = patchPurgeSignals(sse, purgeProgress(deleted, total, skipped, "Skipping "+truncateRunes(title, 40)))
				continue
			}
			if videoRow.Title != "" {
				title = videoRow.Title
			}
			prot, err := q.GetVideoProtection(ctx, videoUUID)
			if err != nil || prot == nil || prot.VideoProtected || prot.ChannelProtected {
				skipped++
				_ = patchPurgeSignals(sse, purgeProgress(deleted, total, skipped, "Kept "+truncateRunes(title, 40)))
				continue
			}

			_ = patchPurgeSignals(sse, purgeProgress(deleted, total, skipped, fmt.Sprintf("Deleting %d/%d — %s", i+1, total, truncateRunes(title, 48))))
			if plan.Disk {
				if _, err := scheduleVideoCleanup(ctx, dbc, videoUUID, userID, false); err != nil {
					skipped++
					_ = patchPurgeSignals(sse, purgeProgress(deleted, total, skipped, "Could not schedule "+truncateRunes(title, 40)))
					continue
				}
				deleted++
				_ = sse.RemoveElementf(`[data-video-id="%s"]`, videoUUID.String())
				_ = patchPurgeSignals(sse, purgeProgress(deleted, total, skipped, fmt.Sprintf("Scheduled %d/%d", deleted, total)))
				continue
			}
			_, hadDisk := safeVideoDirForDeletion(videoUUID)
			commit := func() error {
				_, err := deleteVideoDB(ctx, dbc, videoUUID, false)
				return err
			}
			var committed bool
			var purgeErr error
			if plan.Disk {
				committed, purgeErr = CommitMediaPurge(ctx, dbc, videoRow, true, commit)
			} else {
				purgeErr = commit()
				committed = purgeErr == nil
			}
			if !committed {
				skipped++
				slog.Error("purge video database change failed; files retained", "video_id", videoUUID, "error", purgeErr)
				_ = patchPurgeSignals(sse, purgeProgress(deleted, total, skipped, "Failed "+truncateRunes(title, 40)))
				continue
			}
			deleted++
			_ = sse.RemoveElementf(`[data-video-id="%s"]`, videoUUID.String())
			if purgeErr != nil {
				cleanupFailed++
				slog.Warn("purge media cleanup incomplete", "video_id", videoUUID, "error", purgeErr)
			} else if plan.Disk && hadDisk {
				diskDeleted++
			}
			_ = patchPurgeSignals(sse, purgeProgress(deleted, total, skipped, fmt.Sprintf("Deleted %d/%d", deleted, total)))
		}

		slog.Info("library purge finished",
			"deleted", deleted,
			"skipped", skipped,
			"disk_deleted", diskDeleted,
			"requested", total,
			"basis", plan.Basis,
			"amount", plan.Amount,
			"unit", plan.Unit,
			"cutoff", plan.Cutoff.UTC().Format(time.RFC3339),
			"user_id", userID,
		)
		status := fmt.Sprintf("Done — deleted %s", videosWord(int64(deleted)))
		if plan.Disk {
			status = fmt.Sprintf("Done — scheduled %s", videosWord(int64(deleted)))
		}
		if skipped > 0 {
			status = fmt.Sprintf("Done — deleted %s, skipped %d", videosWord(int64(deleted)), skipped)
			if plan.Disk {
				status = fmt.Sprintf("Done — scheduled %s, skipped %d", videosWord(int64(deleted)), skipped)
			}
		}
		if plan.Disk {
			status += ". Files are removed after the recovery period."
		} else {
			status += ". Files on disk stayed."
		}
		if cleanupFailed > 0 {
			status += fmt.Sprintf(" Cleanup incomplete for %d videos; retained files need retry.", cleanupFailed)
		}
		_ = patchPurgeSignals(sse, map[string]any{
			"purgeActive": true, "purgeDone": deleted, "purgeTotal": total, "purgeSkipped": skipped, "purgeStatus": status,
		})

		// The library grid is not on the admin page. Patching it from zeroed
		// signals would replace a list that is not there.
		if strings.HasPrefix(c.Request().URL.Path, "/admin/") {
			_ = patchPurgeSignals(sse, map[string]any{
				"purgeActive":    false,
				"purgePreviewed": true,
				"purgeEligible":  0,
				"purgeDone":      deleted,
				"purgeTotal":     total,
				"purgeSkipped":   skipped,
				"purgeDisk":      false,
				"purgeStatus":    status,
			})
			return nil
		}

		listSig := sig.videosListSignals
		if err := patchVideosList(c, dbc, sse, &listSig); err != nil {
			_ = patchPurgeSignals(sse, map[string]any{"purgeActive": false, "purgeStatus": status + " Refresh the page to see the library."})
			return err
		}
		_ = patchPurgeSignals(sse, map[string]any{
			"purgeActive":    false,
			"purgePreviewed": true,
			"purgeEligible":  0,
			"purgeDone":      deleted,
			"purgeTotal":     total,
			"purgeSkipped":   skipped,
			"purgeDisk":      false,
			"purgeStatus":    status,
		})
		return nil
	}
}

func purgeProgress(done, total, skipped int, status string) map[string]any {
	return map[string]any{
		"purgeActive":    true,
		"purgeDone":      done,
		"purgeTotal":     total,
		"purgeSkipped":   skipped,
		"purgeStatus":    status,
		"purgePreviewed": true,
	}
}

func readPurgeSignals(c echo.Context) (purgeSignals, error) {
	var sig purgeSignals
	if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
		return sig, err
	}
	return sig, nil
}

func planPurge(sig purgeSignals, now time.Time) (purgePlan, error) {
	amount, err := parsePurgeAmount(sig.PurgeAmount)
	if err != nil {
		return purgePlan{}, err
	}
	basis := strings.TrimSpace(sig.PurgeBasis)
	if basis != "archived" && basis != "uploaded" {
		return purgePlan{}, fmt.Errorf("choose archived date or upload date")
	}
	cutoff, err := purgeCutoff(now, amount, strings.TrimSpace(sig.PurgeUnit))
	if err != nil {
		return purgePlan{}, err
	}
	return purgePlan{
		Amount:         amount,
		Unit:           strings.TrimSpace(sig.PurgeUnit),
		Basis:          basis,
		Disk:           sig.PurgeDisk,
		Cutoff:         cutoff,
		ArchivedBefore: pgtype.Timestamptz{Time: cutoff, Valid: true},
		UploadedBefore: purgeDate(cutoff),
	}, nil
}

func purgeCutoff(now time.Time, amount int, unit string) (time.Time, error) {
	if amount < 1 {
		return time.Time{}, fmt.Errorf("enter at least 1")
	}
	now = now.UTC()
	switch unit {
	case "days":
		if amount > 3650 {
			return time.Time{}, fmt.Errorf("days must be 3650 or fewer")
		}
		return now.AddDate(0, 0, -amount), nil
	case "months":
		if amount > 240 {
			return time.Time{}, fmt.Errorf("months must be 240 or fewer")
		}
		return now.AddDate(0, -amount, 0), nil
	default:
		return time.Time{}, fmt.Errorf("choose days or months")
	}
}

func parsePurgeAmount(raw json.RawMessage) (int, error) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == `""` {
		return 0, fmt.Errorf("enter how many days or months")
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		if f != float64(int(f)) {
			return 0, fmt.Errorf("use a whole number")
		}
		return int(f), nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, fmt.Errorf("use a whole number")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("enter how many days or months")
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("use a whole number")
	}
	return v, nil
}

func purgeDate(t time.Time) pgtype.Date {
	t = t.UTC()
	return pgtype.Date{Time: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), Valid: true}
}

func purgeCountParams(c echo.Context, plan purgePlan) *db.CountVideosForPurgeParams {
	return &db.CountVideosForPurgeParams{
		TenantID:       purgeTenant(c),
		Basis:          plan.Basis,
		ArchivedBefore: plan.ArchivedBefore,
		UploadedBefore: plan.UploadedBefore,
	}
}

func purgeListParams(c echo.Context, plan purgePlan) *db.ListVideoIDsForPurgeParams {
	return &db.ListVideoIDsForPurgeParams{
		TenantID:       purgeTenant(c),
		Basis:          plan.Basis,
		ArchivedBefore: plan.ArchivedBefore,
		UploadedBefore: plan.UploadedBefore,
	}
}

func purgeTenant(c echo.Context) pgtype.UUID {
	p := &db.ListVideosPaginatedParams{}
	common.WithActorTenant(c, p)
	return p.TenantID
}

func purgePreviewStatus(plan purgePlan, eligible, kept, bytes int64) string {
	disk := " Files on disk stay."
	if plan.Disk {
		disk = " Files on disk will be removed."
	}
	if plan.Basis == "uploaded" {
		return fmt.Sprintf("%s uploaded on or before %s would be deleted (%s). Protected: %d.%s Videos with no upload date stay.",
			videosWord(eligible), plan.Cutoff.UTC().Format("2006-01-02"), format.Bytes(bytes), kept, disk)
	}
	return fmt.Sprintf("%s archived on or before %s would be deleted (%s). Protected: %d.%s",
		videosWord(eligible), plan.Cutoff.UTC().Format("2006-01-02 15:04 UTC"), format.Bytes(bytes), kept, disk)
}

func videosWord(n int64) string {
	if n == 1 {
		return "1 video"
	}
	return fmt.Sprintf("%d videos", n)
}

func patchPurge(c echo.Context, signals map[string]any) error {
	common.SetSSEHeaders(c)
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return patchPurgeSignals(sse, signals)
}

func patchPurgeSignals(sse *datastar.ServerSentEventGenerator, signals map[string]any) error {
	b, err := json.Marshal(signals)
	if err != nil {
		return err
	}
	return sse.PatchSignals(b)
}
