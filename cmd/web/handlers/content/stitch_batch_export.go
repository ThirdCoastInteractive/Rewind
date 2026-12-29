package content

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func postStitchExportSelected(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := exportsSession(c, sm)
		if err != nil {
			return err
		}
		ids := stitchExportIDs(c)
		if len(ids) == 0 {
			return patchStitchExportNotice(c, "Select at least one project.")
		}
		extra := 0
		if len(ids) > 20 {
			extra = len(ids) - 20
			ids = ids[:20]
		}
		store := stitch.NewStore(dbc)
		ctx := c.Request().Context()
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		requested := 0
		for _, raw := range ids {
			message, err := queueStitchLibraryExport(ctx, store, owner, raw)
			if err != nil {
				message = err.Error()
			} else {
				requested++
			}
			if err := sse.PatchElementTempl(templates.StitchExportQueuedCell(raw, message), datastar.WithSelectorID("stitch-export-cell-"+raw)); err != nil {
				return err
			}
		}
		notice := fmt.Sprintf("Requested %d exports.", requested)
		if requested == 1 {
			notice = "Requested 1 export."
		}
		if requested < len(ids) {
			notice += " See the status beside each selected project."
		}
		if extra > 0 {
			notice += fmt.Sprintf(" %d more were not queued. Select at most 20.", extra)
		}
		return sse.PatchElementTempl(templates.StitchExportSelectedNotice(notice, requested == 0), datastar.WithSelectorID("stitch-export-selected-notice"))
	}
}

func queueStitchLibraryExport(ctx context.Context, store *stitch.Store, owner pgtype.UUID, raw string) (string, error) {
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil || !id.Valid {
		return "", errors.New("invalid project ID")
	}
	snapshot, err := store.Get(ctx, owner, id)
	if err != nil {
		return "", err
	}
	key := fmt.Sprintf("library-batch-%s-%d", id.String(), snapshot.Revision)
	job, err := store.QueueExport(ctx, owner, id, snapshot.Revision, key, stitch.RenderOptions{})
	if err != nil {
		return "", err
	}
	switch db.ExportStatus(job.Status) {
	case db.ExportStatusReady:
		return "Already exported", nil
	case db.ExportStatusProcessing:
		return "Rendering", nil
	case db.ExportStatusQueued:
		return "Queued", nil
	default:
		return "", fmt.Errorf("export status is %s", job.Status)
	}
}

func stitchExportIDs(c echo.Context) []string {
	var signals struct {
		ProjectID any `json:"project_id"`
	}
	_ = datastar.ReadSignals(c.Request(), &signals)
	var raw []string
	switch value := signals.ProjectID.(type) {
	case string:
		raw = strings.Split(value, ",")
	case []any:
		for _, item := range value {
			raw = append(raw, fmt.Sprint(item))
		}
	}
	if len(raw) == 0 {
		if err := c.Request().ParseForm(); err == nil {
			raw = c.Request().Form["project_id"]
		}
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func patchStitchExportNotice(c echo.Context, message string) error {
	if c.Response().Status == 0 {
		c.Response().WriteHeader(http.StatusOK)
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.StitchExportSelectedNotice(message, true), datastar.WithSelectorID("stitch-export-selected-notice"))
}
