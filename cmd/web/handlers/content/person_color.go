package content

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
)

// HandlePersonColor loads or saves the person profile's inline color editor.
func HandlePersonColor(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if err := authorizePersonMutation(c, dbc, id); err != nil {
			var httpErr *echo.HTTPError
			if errors.As(err, &httpErr) && httpErr.Code == http.StatusForbidden {
				sse := datastar.NewSSE(c.Response().Writer, c.Request())
				return sse.PatchElementTempl(templates.PersonColorReadOnly(), datastar.WithSelectorID("person-color-editor"))
			}
			return err
		}
		ctx := c.Request().Context()
		saved, err := people.ReadPersonColor(ctx, dbc.Pool, id.String())
		if errors.Is(err, pgx.ErrNoRows) {
			return echo.NewHTTPError(http.StatusNotFound, "person not found")
		}
		if err != nil {
			return err
		}
		view := templates.PersonColorView{PersonID: id.String(), Saved: saved, Draft: saved}
		if c.Request().Method == http.MethodPost {
			var input struct {
				Color string `json:"personColorChoice"`
			}
			if err := datastar.ReadSignals(c.Request(), &input); err != nil {
				view.Error = "Invalid color selection."
			} else {
				view.Draft = strings.ToLower(strings.TrimSpace(input.Color))
				switch {
				case !people.ValidPersonColor(view.Draft):
					view.Error = "Enter a six-digit hex color."
				default:
					err := people.SavePersonColor(ctx, dbc.Pool, id.String(), view.Draft)
					switch {
					case errors.Is(err, people.ErrColorTaken):
						view.Error = "This color is already assigned. Choose another swatch."
					case err != nil:
						return err
					default:
						view.Saved = view.Draft
						view.Notice = "Color saved."
					}
				}
			}
		}
		view.Swatches, err = people.AvailableSwatches(ctx, dbc.Pool)
		if err != nil {
			return err
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.PersonColorEditor(view), datastar.WithSelectorID("person-color-editor"))
	}
}
