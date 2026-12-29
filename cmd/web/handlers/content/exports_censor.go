package content

import (
	"errors"
	"fmt"
	"html"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/exportq"
	"thirdcoast.systems/rewind/internal/mcp"
)

// RegisterExportCensorRoutes serves POST /exports/censor-reexport.
// Pass the root group so the path is not prefixed twice.
func RegisterExportCensorRoutes(g *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	g.POST("/exports/censor-reexport", handleExportCensorReexport(sm, dbc))
}

type censorReexportBody struct {
	ProjectIDs []string `json:"project_ids"`
	ProjectID  string   `json:"project_id"`
	DryRun     *bool    `json:"dry_run"`
}

func handleExportCensorReexport(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := exportsSession(c, sm)
		if err != nil {
			return err
		}
		var body censorReexportBody
		if err := datastar.ReadSignals(c.Request(), &body); err != nil {
			return censorReexportPatch(c, "", "The censor re-export request is invalid.")
		}
		ids := censorProjectIDs(body.ProjectIDs, body.ProjectID)
		if len(ids) == 0 {
			return censorReexportPatch(c, "", "Choose a project to re-export.")
		}
		dryRun := true
		if body.DryRun != nil {
			dryRun = *body.DryRun
		}
		items, err := mcp.ReexportItemsForUser(c.Request().Context(), dbc, owner, ids, 500, dryRun)
		if err != nil {
			return censorReexportPatch(c, "", censorReexportError(err))
		}
		toast, problem := censorReexportNotice(dryRun, items)
		return censorReexportPatch(c, toast, problem)
	}
}

func censorReexportNotice(dry bool, items []mcp.CensorReexportItem) (string, string) {
	okN, failN := 0, 0
	first := ""
	for _, item := range items {
		if item.Error != "" {
			failN++
			if first == "" {
				first = item.Error
			}
			continue
		}
		okN++
	}
	toast := ""
	if okN > 0 {
		verb := "Queued"
		if dry {
			verb = "Dry run:"
		}
		noun := "censor re-exports"
		if okN == 1 {
			noun = "censor re-export"
		}
		toast = fmt.Sprintf("%s %d %s.", verb, okN, noun)
	}
	problem := ""
	if failN == 1 {
		problem = "1 project was not queued."
	} else if failN > 1 {
		problem = fmt.Sprintf("%d projects were not queued.", failN)
	}
	if problem != "" && first != "" {
		problem += " " + first
	}
	return toast, problem
}

func censorProjectIDs(ids []string, single string) []string {
	if strings.TrimSpace(single) != "" {
		ids = append(ids, single)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func censorReexportError(err error) string {
	switch {
	case errors.Is(err, exportq.ErrForbidden):
		return "You are not allowed to re-export one or more projects."
	case errors.Is(err, exportq.ErrNotFound):
		return "One or more projects are no longer available."
	case errors.Is(err, exportq.ErrInvalid):
		return "The censor re-export request is invalid."
	default:
		return "Unable to queue the censor re-export."
	}
}

func censorReexportPatch(c echo.Context, toast, problem string) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	toastHTML := `<div id="exports-toast" class="hidden"></div>`
	if toast != "" {
		toastHTML = `<div id="exports-toast" role="status" aria-live="polite" class="fixed bottom-5 left-1/2 z-50 -translate-x-1/2 border border-white/20 bg-white px-4 py-2 font-semibold text-black">` + html.EscapeString(toast) + `</div>`
	}
	if err := sse.PatchElements(toastHTML, datastar.WithSelectorID("exports-toast")); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.ExportsError(problem), datastar.WithSelectorID("exports-errors"))
}
