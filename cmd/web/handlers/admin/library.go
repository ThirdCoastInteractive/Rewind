package admin

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

const coldPageLimit int32 = 50

// HandleAdminLibraryPage redirects the retired library purge page to storage.
func HandleAdminLibraryPage(_ *auth.SessionManager, _ *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.Redirect(http.StatusSeeOther, "/admin/storage")
	}
}

type storageSignals struct {
	StorageDays     json.RawMessage `json:"storageDays"`
	StorageMinGB    json.RawMessage `json:"storageMinGB"`
	StorageMode     string          `json:"storageMode"`
	StorageSelected []string        `json:"storageSelected"`
}

type coldPlan struct {
	Days     int
	MinBytes int64
	Cutoff   time.Time
}

// HandleLibraryStoragePreview serves POST /admin/library/storage-preview.
func HandleLibraryStoragePreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return c.String(401, "unauthorized")
		}
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "forbidden")
		}
		sig, err := readStorageSignals(c)
		if err != nil {
			return c.String(400, "could not read storage settings")
		}
		plan, err := planCold(sig.StorageDays, sig.StorageMinGB, time.Now())
		if err != nil {
			return patchStorage(c, map[string]any{
				"storageActive": false, "storagePreviewed": false, "storageStatus": err.Error(),
			})
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		countArg, listArg, _ := coldQueryArgs(c, plan)
		row, err := q.CountColdMedia(ctx, countArg)
		if err != nil || row == nil {
			slog.Error("count cold media", "error", err)
			return patchStorage(c, map[string]any{
				"storageActive": false, "storagePreviewed": false, "storageStatus": "Could not count files.",
			})
		}
		listed, err := q.ListColdMedia(ctx, listArg)
		if err != nil {
			slog.Error("list cold media", "error", err)
			return patchStorage(c, map[string]any{
				"storageActive": false, "storagePreviewed": false, "storageStatus": "Could not list files.",
			})
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.StorageColdRows(coldViewRows(listed)), datastar.WithSelectorID("storage-rows"), datastar.WithModeReplace()); err != nil {
			return err
		}
		return patchStorageSignals(sse, map[string]any{
			"storageActive":     false,
			"storagePreviewed":  true,
			"storageEligible":   row.Eligible,
			"storageKept":       row.Kept,
			"storageBytesLabel": format.Bytes(row.EligibleBytes),
			"storageSelected":   []string{},
			"storageStatus":     coldPreviewStatus(row.Eligible, row.Kept, row.EligibleBytes, len(listed)),
		})
	}
}

// HandleLibraryStorageRelease serves POST /admin/library/storage-release.
// It removes generated media and clears the file columns. The videos row stays.
func HandleLibraryStorageRelease(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.String(401, "unauthorized")
		}
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "forbidden")
		}
		sig, err := readStorageSignals(c)
		if err != nil {
			return c.String(400, "could not read storage settings")
		}
		plan, err := planCold(sig.StorageDays, sig.StorageMinGB, time.Now())
		if err != nil {
			return patchStorage(c, map[string]any{
				"storageActive": false, "storagePreviewed": false, "storageStatus": err.Error(),
			})
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		_, _, idsArg := coldQueryArgs(c, plan)
		eligible, err := q.ListColdMediaIDs(ctx, idsArg)
		if err != nil {
			slog.Error("list cold media ids", "error", err)
			return patchStorage(c, map[string]any{
				"storageActive": false, "storagePreviewed": false, "storageStatus": "Could not list files.",
			})
		}
		mode := strings.TrimSpace(sig.StorageMode)
		if mode != "all" {
			mode = "selected"
		}
		work, skipped := coldUUIDsForRelease(eligible, sig.StorageSelected, mode)

		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		total := len(work)
		_ = patchStorageSignals(sse, map[string]any{
			"storageActive": true, "storagePreviewed": true,
			"storageDone": 0, "storageTotal": total, "storageSkipped": skipped,
			"storageStatus": fmt.Sprintf("Releasing 0/%d…", total),
		})

		released := 0
		for i, videoUUID := range work {
			if sse.IsClosed() {
				slog.Info("cold release scheduling aborted", "scheduled", released, "skipped", skipped, "requested", total, "user_id", userID)
				return nil
			}
			title := videoUUID.String()
			videoRow, err := common.RequireVideo(c, q, videoUUID, plugin.ActionVideoWrite)
			if err != nil || videoRow == nil || !coldFileStillHeld(videoRow, plan.MinBytes) {
				skipped++
				_ = patchStorageSignals(sse, storageProgress(released, total, skipped, "Skipping "+shortTitle(title, 40)))
				continue
			}
			if videoRow.Title != "" {
				title = videoRow.Title
			}
			prot, err := q.GetVideoProtection(ctx, videoUUID)
			if err != nil || prot == nil || prot.VideoProtected || prot.ChannelProtected {
				skipped++
				_ = patchStorageSignals(sse, storageProgress(released, total, skipped, "Kept "+shortTitle(title, 40)))
				continue
			}
			_ = patchStorageSignals(sse, storageProgress(released, total, skipped, fmt.Sprintf("Scheduling %d/%d — %s", i+1, total, shortTitle(title, 48))))
			_, releaseErr := storage.ScheduleMediaRelease(ctx, dbc, uuid.UUID(videoUUID.Bytes), userID)
			if releaseErr != nil {
				skipped++
				slog.Error("release video media; files retained", "video_id", videoUUID, "error", releaseErr)
				_ = patchStorageSignals(sse, storageProgress(released, total, skipped, "Kept "+shortTitle(title, 40)+": "+releaseErr.Error()))
				continue
			}
			released++
			_ = patchStorageSignals(sse, storageProgress(released, total, skipped, fmt.Sprintf("Scheduled %d/%d", released, total)))
		}

		slog.Info("cold release scheduling finished", "scheduled", released, "skipped", skipped, "requested", total, "user_id", userID, "mode", mode)
		status := coldDoneStatus(released, skipped)
		countArg, listArg, _ := coldQueryArgs(c, plan)
		row, countErr := q.CountColdMedia(ctx, countArg)
		listed, listErr := q.ListColdMedia(ctx, listArg)
		if countErr != nil || listErr != nil || row == nil {
			slog.Error("refresh cold media", "count_error", countErr, "list_error", listErr)
		} else if err := sse.PatchElementTempl(templates.StorageColdRows(coldViewRows(listed)), datastar.WithSelectorID("storage-rows"), datastar.WithModeReplace()); err != nil {
			_ = patchStorageSignals(sse, map[string]any{"storageActive": false, "storageStatus": status + " Refresh the page to see the list."})
			return err
		}
		signals := map[string]any{
			"storageActive":    false,
			"storagePreviewed": true,
			"storageDone":      released,
			"storageTotal":     total,
			"storageSkipped":   skipped,
			"storageSelected":  []string{},
			"storageMode":      "",
			"storageStatus":    status,
		}
		if row != nil && countErr == nil && listErr == nil {
			signals["storageEligible"] = row.Eligible
			signals["storageKept"] = row.Kept
			signals["storageBytesLabel"] = format.Bytes(row.EligibleBytes)
		}
		return patchStorageSignals(sse, signals)
	}
}

func coldDoneStatus(released, skipped int) string {
	noun := "videos"
	if released == 1 {
		noun = "video"
	}
	return fmt.Sprintf("Scheduled cleanup for %d %s, skipped %d. Library entries return when cleanup finishes.", released, noun, skipped)
}

func coldPreviewStatus(eligible, kept, nbytes int64, shown int) string {
	if eligible == 0 {
		return fmt.Sprintf("No files match. Protected: %d.", kept)
	}
	noun := "videos"
	if eligible == 1 {
		noun = "video"
	}
	show := fmt.Sprintf("Showing %d.", shown)
	if eligible > int64(shown) {
		show = fmt.Sprintf("Showing the largest %d.", shown)
	}
	return fmt.Sprintf("%d %s, %s source. Protected: %d. %s", eligible, noun, format.Bytes(nbytes), kept, show)
}

func storageProgress(done, total, skipped int, status string) map[string]any {
	return map[string]any{
		"storageActive": true, "storagePreviewed": true,
		"storageDone": done, "storageTotal": total, "storageSkipped": skipped,
		"storageStatus": status,
	}
}

func readStorageSignals(c echo.Context) (storageSignals, error) {
	var sig storageSignals
	if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
		return sig, err
	}
	return sig, nil
}

func planCold(daysRaw, gbRaw json.RawMessage, now time.Time) (coldPlan, error) {
	days, err := parseColdDays(daysRaw)
	if err != nil {
		return coldPlan{}, err
	}
	minBytes, err := parseColdBytes(gbRaw)
	if err != nil {
		return coldPlan{}, err
	}
	return coldPlan{Days: days, MinBytes: minBytes, Cutoff: now.UTC().AddDate(0, 0, -days)}, nil
}

func parseColdDays(raw json.RawMessage) (int, error) {
	f, err := parseColdFloat(raw)
	if err != nil {
		return 0, fmt.Errorf("enter how many days")
	}
	if f != math.Trunc(f) {
		return 0, fmt.Errorf("use a whole number of days")
	}
	n := int(f)
	if n < 1 || n > 3650 {
		return 0, fmt.Errorf("days must be from 1 to 3650")
	}
	return n, nil
}

func parseColdBytes(raw json.RawMessage) (int64, error) {
	f, err := parseColdFloat(raw)
	if err != nil || f <= 0 || f > 4096 {
		return 0, fmt.Errorf("minimum size must be greater than 0 and at most 4096 GB")
	}
	bytes := int64(math.Round(f * 1024 * 1024 * 1024))
	if bytes < 1 {
		return 0, fmt.Errorf("minimum size must be at least 1 byte")
	}
	return bytes, nil
}

func parseColdFloat(raw json.RawMessage) (float64, error) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == `""` {
		return 0, fmt.Errorf("enter a number")
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, fmt.Errorf("enter a number")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("enter a number")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("enter a number")
	}
	return v, nil
}

func coldQueryArgs(c echo.Context, plan coldPlan) (*db.CountColdMediaParams, *db.ListColdMediaParams, *db.ListColdMediaIDsParams) {
	tenant := libraryTenant(c)
	cutoff := pgtype.Timestamptz{Time: plan.Cutoff, Valid: true}
	return &db.CountColdMediaParams{TenantID: tenant, MinBytes: plan.MinBytes, Cutoff: cutoff},
		&db.ListColdMediaParams{TenantID: tenant, MinBytes: plan.MinBytes, Cutoff: cutoff, PageLimit: coldPageLimit},
		&db.ListColdMediaIDsParams{TenantID: tenant, MinBytes: plan.MinBytes, Cutoff: cutoff}
}

func libraryTenant(c echo.Context) pgtype.UUID {
	p := &db.ListVideosPaginatedParams{}
	common.WithActorTenant(c, p)
	return p.TenantID
}

func coldFileStillHeld(v *db.Video, minBytes int64) bool {
	if v == nil || v.Media != "file" || v.VideoPath == nil || strings.TrimSpace(*v.VideoPath) == "" || v.FileSize == nil {
		return false
	}
	return *v.FileSize >= minBytes
}

func coldViewRows(rows []*db.ListColdMediaRow) []templates.StorageColdRow {
	out := make([]templates.StorageColdRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		title := strings.TrimSpace(row.Title)
		if title == "" {
			title = row.ID.String()
		}
		uploader := strings.TrimSpace(row.Uploader)
		if uploader == "" {
			uploader = "—"
		}
		size := int64(0)
		if row.FileSize != nil {
			size = *row.FileSize
		}
		last := "Never"
		if row.LastPlayed.Valid {
			last = row.LastPlayed.Time.UTC().Format("2006-01-02")
		}
		archived := "—"
		if row.CreatedAt.Valid {
			archived = row.CreatedAt.Time.UTC().Format("2006-01-02")
		}
		out = append(out, templates.StorageColdRow{
			ID: row.ID.String(), Title: title, Uploader: uploader,
			Size: format.Bytes(size), Bytes: strconv.FormatInt(size, 10),
			LastPlayed: last, Archived: archived, ClipCount: row.ClipCount,
		})
	}
	return out
}

func coldUUIDsForRelease(eligible []pgtype.UUID, selected []string, mode string) ([]pgtype.UUID, int) {
	if mode == "all" {
		return append([]pgtype.UUID(nil), eligible...), 0
	}
	by := make(map[string]pgtype.UUID, len(eligible))
	for _, id := range eligible {
		by[strings.ToLower(id.String())] = id
	}
	seen := map[string]bool{}
	work := make([]pgtype.UUID, 0, len(selected))
	skipped := 0
	for _, raw := range selected {
		key := strings.ToLower(strings.TrimSpace(raw))
		id, ok := by[key]
		if !ok {
			skipped++
			continue
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		work = append(work, id)
	}
	return work, skipped
}

// coldActivity is the newest playback time, or created when nobody has played the file.
func coldActivity(lastPlayed, created time.Time) time.Time {
	if !lastPlayed.IsZero() {
		return lastPlayed
	}
	return created
}

// coldEligible reports activity at or before the cutoff.
func coldEligible(lastPlayed, created, cutoff time.Time) bool {
	return !coldActivity(lastPlayed, created).After(cutoff)
}

func patchStorage(c echo.Context, signals map[string]any) error {
	common.SetSSEHeaders(c)
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return patchStorageSignals(sse, signals)
}

func patchStorageSignals(sse *datastar.ServerSentEventGenerator, signals map[string]any) error {
	b, err := json.Marshal(signals)
	if err != nil {
		return err
	}
	return sse.PatchSignals(b)
}

func shortTitle(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
