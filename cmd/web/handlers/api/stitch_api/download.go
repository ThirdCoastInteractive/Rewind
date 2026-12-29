package stitch_api

import (
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleStitchDownload shares stream authorization and HEAD/Range behavior.
func HandleStitchDownload(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handleStitchMedia(sm, dbc, true)
}
