package admin

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

const adminStoragePageSize = 50

// HandleAdminStoragePage renders disk use and the videos that account for it.
func HandleAdminStoragePage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := requireAdminStorageSession(c, sm); err != nil {
			return err
		}
		navigating, _ := c.Request().Context().Value(ctxkeys.PageNavigation).(bool)
		fragment := !navigating && c.Request().Header.Get("Datastar-Request") == "true"
		if fragment && c.QueryParam("capacity") == "1" {
			common.SetSSEHeaders(c)
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
				templates.AdminStorageVolumes(adminStorageVolumes(c.Request().Context())),
			)
		}
		filter := storageListFilter(c)
		if !fragment {
			username, _ := c.Get("currentUsername").(string)
			return templates.AdminStoragePage(username, templates.AdminStorageList{Page: max(1, filter.Page), Loading: true},
				adminStorageVolumes(c.Request().Context())).Render(c.Request().Context(), c.Response().Writer)
		}
		if dbc == nil || dbc.Pool == nil {
			return c.String(http.StatusInternalServerError, "storage database is unavailable")
		}
		ctx, cancel := context.WithTimeout(c.Request().Context(), 30*time.Second)
		defer cancel()
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		list, err := storage.ListStoragePage(ctx, dbc, storage.MediaRoot(), filter)
		if err != nil {
			if c.Request().Context().Err() != nil {
				return nil
			}
			slog.Error("list admin storage", "error", err)
			if c.QueryParam("inventory") == "1" {
				return sse.PatchElementTempl(templates.AdminStorageInventoryPending("Could not load recordings."))
			}
			return sse.PatchElementTempl(templates.AdminStorageTableError("Could not load recordings. Try applying the filters again."))
		}
		view := storageListView(list)
		if c.QueryParam("inventory") == "1" {
			return sse.PatchElementTempl(templates.AdminStorageInventory(view))
		}
		return sse.PatchElementTempl(templates.AdminStorageTable(view))
	}
}

func storageListFilter(c echo.Context) storage.StorageListFilter {
	var sig struct {
		StorageChannel     string  `json:"storageChannel"`
		StorageIdleDays    int     `json:"storageIdleDays"`
		StorageSourceGB    float64 `json:"storageSourceGb"`
		StorageGeneratedMB float64 `json:"storageGeneratedMb"`
		StorageAgeN        int     `json:"storageAgeN"`
		StorageAgeUnit     string  `json:"storageAgeUnit"`
		StorageAgeBasis    string  `json:"storageAgeBasis"`
		StoragePage        int     `json:"storagePage"`
	}
	if c.Request().Header.Get("Datastar-Request") == "true" {
		_ = datastar.ReadSignals(c.Request(), &sig)
	}
	page := sig.StoragePage
	if page < 1 {
		page, _ = strconv.Atoi(c.QueryParam("page"))
	}
	filter := storage.StorageListFilter{
		IdleDays:          sig.StorageIdleDays,
		MinSourceBytes:    int64(sig.StorageSourceGB * 1024 * 1024 * 1024),
		MinGeneratedBytes: int64(sig.StorageGeneratedMB * 1024 * 1024),
		AgeN:              sig.StorageAgeN,
		AgeUnit:           sig.StorageAgeUnit,
		AgeBasis:          sig.StorageAgeBasis,
		Page:              page,
	}
	if id, err := uuid.Parse(strings.TrimSpace(sig.StorageChannel)); err == nil {
		filter.ChannelID = id
	}
	return filter
}

func storageListView(list storage.StorageList) templates.AdminStorageList {
	view := templates.AdminStorageList{Page: list.Page, HasNext: list.HasNext, Channels: make([]templates.AdminStorageChannel, 0, len(list.Channels))}
	for _, channel := range list.Channels {
		view.Channels = append(view.Channels, templates.AdminStorageChannel{ID: channel.ID, Name: channel.Name})
	}
	for _, row := range list.Rows {
		view.Rows = append(view.Rows, templates.AdminStorageVideo{
			ID: row.ID, Title: row.Title, Channel: row.Channel,
			Source: format.Bytes(row.SourceBytes), Generated: format.Bytes(row.GeneratedBytes),
			LastPlayed: row.LastPlayed, Clips: row.Clips, Note: row.Note, Protected: row.Protected,
		})
	}
	return view
}

// HandleAdminStorageProtect toggles protection on a channel.
func HandleAdminStorageProtect(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := requireAdminStorageSession(c, sm); err != nil {
			return err
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return c.String(http.StatusBadRequest, "invalid channel id")
		}
		var protected bool
		if err := dbc.Pool.QueryRow(c.Request().Context(), "SELECT protected FROM channels WHERE id=$1 AND deleted_at IS NULL", id).Scan(&protected); err != nil {
			return c.String(http.StatusNotFound, "channel not found")
		}
		if err := storage.SetProtected(c.Request().Context(), dbc, storage.Channel, id, !protected); err != nil {
			return c.String(http.StatusConflict, "could not update protection")
		}
		return c.Redirect(http.StatusSeeOther, "/admin/storage")
	}
}

func requireAdminStorageSession(c echo.Context, sm *auth.SessionManager) error {
	if _, _, err := sm.GetSession(c.Request()); err != nil {
		return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
	}
	if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
		return echo.NewHTTPError(http.StatusForbidden, "forbidden")
	}
	return nil
}

func adminStorageVolumes(ctx context.Context) []templates.AdminStorageVolume {
	paths := []struct {
		name, path, bytesKey, percentKey string
	}{
		{"Archive downloads", storage.MediaRoot(), "storage.downloads_min_free_bytes", "storage.downloads_min_free_percent"},
		{"Download spool", envPath("SPOOL_DIR", "/spool"), "storage.spool_min_free_bytes", "storage.spool_min_free_percent"},
		{"Exports", envPath("EXPORTS_DIR", "/exports"), "storage.exports_min_free_bytes", "storage.exports_min_free_percent"},
		{"Encoder temporary files", os.TempDir(), "storage.exports_min_free_bytes", "storage.exports_min_free_percent"},
	}
	out := make([]templates.AdminStorageVolume, 0, len(paths))
	for _, configured := range paths {
		minBytes := uint64(max(0, runtimecfg.Int(ctx, configured.bytesKey)))
		minPercent := runtimecfg.Int(ctx, configured.percentKey)
		view := templates.AdminStorageVolume{Name: configured.name, Path: configured.path, Minimum: format.Bytes(int64(minBytes)), MinimumPercent: strconv.Itoa(minPercent)}
		if configured.name == "Archive downloads" {
			view.HostPath = strings.TrimSpace(os.Getenv("REWIND_ARCHIVE_HOST_PATH"))
		}
		volume, err := storage.InspectVolume(configured.path)
		if err != nil {
			view.Error = err.Error()
			out = append(out, view)
			continue
		}
		pct := 0
		if volume.TotalBytes > 0 {
			pct = int(volume.UsedBytes * 100 / volume.TotalBytes)
		}
		view.Total = format.Bytes(int64(volume.TotalBytes))
		view.Used = format.Bytes(int64(volume.UsedBytes))
		view.Free = format.Bytes(int64(volume.FreeBytes))
		view.UsedPercent = strconv.Itoa(pct)
		view.RequiredFree = "at least " + view.Minimum
		if percentBytes, e := storage.RequiredFreeBytes(volume.TotalBytes, minBytes, minPercent); e == nil {
			view.RequiredFree = format.Bytes(int64(percentBytes))
			if volume.FreeBytes < percentBytes {
				view.Error = "Below configured free-space minimum"
			}
		}
		out = append(out, view)
	}
	return out
}

func envPath(key, defaultPath string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return defaultPath
}
