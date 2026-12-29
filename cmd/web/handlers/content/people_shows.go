package content

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
)

// HandlePersonShowAdd serves an additive form POST; it never starts analysis.
func HandlePersonShowAdd(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, true); err != nil {
			return err
		}
		person, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		_, err = people.NewStore(dbc).AddShow(c.Request().Context(), person.String(), c.FormValue("show_id"), c.FormValue("new_show_name"), c.FormValue("role"), false)
		destination := "/people/" + person.String()
		if err != nil {
			code := "invalid"
			switch {
			case errors.Is(err, people.ErrUnknownPerson):
				return echo.NewHTTPError(http.StatusNotFound, "person not found")
			case errors.Is(err, people.ErrShowNameAmbiguous):
				code = "ambiguous"
			case errors.Is(err, people.ErrShowNotFound):
				code = "missing"
			case errors.Is(err, people.ErrShowLinkInvalid):
			default:
				slog.Error("add person show", "person_id", person.String(), "error", err)
				return echo.NewHTTPError(http.StatusInternalServerError, "could not link show")
			}
			return c.Redirect(http.StatusSeeOther, destination+"?show_error="+url.QueryEscape(code))
		}
		return c.Redirect(http.StatusSeeOther, destination+"?show_linked=1")
	}
}

func loadPersonShowOptions(c echo.Context, dbc *db.DatabaseConnection) ([]templates.AppearanceShow, error) {
	rows, err := dbc.Pool.Query(c.Request().Context(), `SELECT c.id::text,c.name FROM creators c WHERE NOT EXISTS(SELECT 1 FROM people p WHERE p.creator_id=c.id) ORDER BY lower(c.name),c.id LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	options := []templates.AppearanceShow{}
	for rows.Next() {
		var option templates.AppearanceShow
		if err = rows.Scan(&option.ID, &option.Name); err != nil {
			return nil, err
		}
		options = append(options, option)
	}
	return options, rows.Err()
}

func personShowNotice(code string) string {
	switch code {
	case "ambiguous":
		return "More than one creator has that name. Choose the existing show to link."
	case "missing":
		return "That show no longer exists. Choose another show."
	case "invalid":
		return "Choose an existing show or enter a new show name (up to 120 characters), and choose a valid role. Personal creators cannot be shows."
	}
	return ""
}
