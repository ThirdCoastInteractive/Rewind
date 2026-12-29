package stitch_api

import (
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func HandleCopyProject(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		id, err := editorID(c)
		if err != nil {
			return err
		}
		if _, err := ReadProject(c, dbc, user, id); err != nil {
			return editorError(c, err)
		}
		copy, err := stitch.NewStore(dbc).CopyShared(c.Request().Context(), user, id)
		if err != nil {
			return editorError(c, err)
		}
		return common.StudioActionRedirect(c, 303, "/stitch/"+copy.String())
	}
}
