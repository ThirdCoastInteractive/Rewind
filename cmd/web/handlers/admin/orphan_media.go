package admin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/storage"
)

// Serialize actions so the same scan result cannot queue duplicate imports or
// remove a file while it is being copied.
var orphanMediaActionMu sync.Mutex

func orphanMediaError(c echo.Context, result *error) {
	if *result == nil || c.Response().Committed {
		return
	}
	message := (*result).Error()
	if httpErr, ok := (*result).(*echo.HTTPError); ok {
		message = fmt.Sprint(httpErr.Message)
	}
	*result = datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.OrphanMediaNotice(message))
}

// HandleOrphanMedia scans the configured archive for unregistered source media.
func HandleOrphanMedia(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) (result error) {
		if err := requireAdminStorageSession(c, sm); err != nil {
			return err
		}
		defer orphanMediaError(c, &result)
		rows, err := storage.ScanOrphanMedia(c.Request().Context(), dbc.Queries(c.Request().Context()), storage.MediaRoot())
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "Could not scan the archive: "+err.Error())
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.OrphanMediaResults(rows, ""))
	}
}

// HandleOrphanMediaAction imports or removes a selected, unchanged orphan file.
func HandleOrphanMediaAction(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) (result error) {
		if err := requireAdminStorageSession(c, sm); err != nil {
			return err
		}
		defer orphanMediaError(c, &result)
		orphanMediaActionMu.Lock()
		defer orphanMediaActionMu.Unlock()
		actor, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		size, e1 := strconv.ParseInt(c.QueryParam("size"), 10, 64)
		modified, e2 := strconv.ParseInt(c.QueryParam("modified"), 10, 64)
		if e1 != nil || e2 != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "Invalid file identity")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		relative := c.QueryParam("path")
		path, err := storage.InspectOrphanMedia(ctx, q, storage.MediaRoot(), relative, size, modified)
		if err != nil {
			return echo.NewHTTPError(http.StatusConflict, err.Error())
		}
		message := ""
		switch c.QueryParam("action") {
		case "remove":
			if err := os.Remove(path); err != nil {
				return echo.NewHTTPError(http.StatusConflict, err.Error())
			}
			message = "Removed " + relative
		case "import":
			id := uuid.NewString()
			dir := filepath.Join(envPath("SPOOL_DIR", "/spool"), "orphan-imports", id)
			if err := os.MkdirAll(dir, 0755); err != nil {
				return err
			}
			queued := false
			defer func() {
				if !queued {
					_ = os.RemoveAll(dir)
				}
			}()
			source, err := os.Open(path)
			if err != nil {
				return err
			}
			defer source.Close()
			dest, err := os.OpenFile(filepath.Join(dir, id+strings.ToLower(filepath.Ext(path))), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
			if err != nil {
				return err
			}
			written, copyErr := io.Copy(dest, source)
			closeErr := dest.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			if written != size {
				return echo.NewHTTPError(http.StatusConflict, "File changed while copying")
			}
			if _, err := storage.InspectOrphanMedia(ctx, q, storage.MediaRoot(), relative, size, modified); err != nil {
				return echo.NewHTTPError(http.StatusConflict, err.Error())
			}
			title := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			src := "upload://" + id + "/" + filepath.Base(path)
			infoPath := filepath.Join(dir, id+".info.json")
			raw, _ := json.Marshal(map[string]any{"id": id, "title": title, "extractor": "local_upload", "webpage_url": src, "original_url": src, "upload_date": time.Now().Format("20060102")})
			if err := os.WriteFile(infoPath, raw, 0644); err != nil {
				return err
			}
			job, err := q.EnqueueUploadIngestJob(ctx, &db.EnqueueUploadIngestJobParams{URL: src, ArchivedBy: actor, SpoolDir: &dir, InfoJsonPath: &infoPath})
			if err != nil {
				return err
			}
			queued = true // The worker now owns the spool directory.
			if err := q.SaveOrphanMediaImport(ctx, &db.SaveOrphanMediaImportParams{Path: relative, SizeBytes: size, ModifiedNs: modified, IngestJobID: job.IngestJobID}); err != nil {
				return err
			}
			message = fmt.Sprintf("Queued %s for import", relative)
		default:
			return echo.NewHTTPError(http.StatusBadRequest, "Invalid action")
		}
		rows, err := storage.ScanOrphanMedia(ctx, q, storage.MediaRoot())
		if err != nil {
			return err
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.OrphanMediaResults(rows, message))
	}
}
