// package job_api provides download job API handlers.
package job_api

import (
	"errors"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/download"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// HandleCancel serves POST /jobs/:id/cancel, terminating a running download job.
func HandleCancel(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		jobUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		admin := runtimecfg.RequireAdmin(c.Request().Context(), dbc, userID) == nil
		transitioned, err := download.CancelJob(c.Request().Context(), dbc.Queries(c.Request().Context()), jobUUID, userID, admin)
		if err != nil {
			switch err {
			case download.ErrDownloadJobNotFound:
				return c.String(404, "job not found")
			case download.ErrDownloadJobForbidden:
				return c.String(403, err.Error())
			case download.ErrDownloadJobKeep:
				return c.String(409, err.Error())
			default:
				if errors.Is(err, download.ErrDownloadJobNotRunning) {
					return c.String(409, err.Error())
				}
				return c.String(500, "failed to cancel job")
			}
		}

		message := "Download cancellation requested."
		if !transitioned {
			message = "Download is already cancelled."
		}
		return jobActionResponse(c, map[string]any{"status": "cancelled"}, message)
	}
}

// HandleArchive archives a download job.
