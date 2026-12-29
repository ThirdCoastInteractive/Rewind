// package clip_api provides clip-related API handlers.
package clip_api

import (
	"errors"
	"log/slog"
	"mime"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/utils/crops"
	"thirdcoast.systems/rewind/pkg/utils/filename"
)

// HandleDownloadExport serves GET /clip-exports/:id/download, streaming an encoded clip export file.
func HandleDownloadExport(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.String(401, "unauthorized")
		}
		exportIDUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		exportID := c.Param("id")

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		exportData, err := q.GetClipExportForDownload(ctx, exportIDUUID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.String(404, "export not found")
			}
			return c.String(500, "failed to load export")
		}
		clip, clipErr := q.GetClip(ctx, exportData.ClipID)
		if clipErr != nil {
			return c.String(404, "export not found")
		}
		if err := requireClipRead(c, sm, q, clip, user); err != nil {
			return err
		}
		if exportData.Status != "ready" {
			return c.String(409, "export not ready")
		}

		if _, err := os.Stat(exportData.FilePath); err != nil {
			slog.Warn("export file missing, requeuing", "export_id", exportID, "file_path", exportData.FilePath)
			if requeueErr := q.RequeueClipExport(ctx, exportIDUUID); requeueErr != nil {
				slog.Error("failed to requeue missing export", "export_id", exportID, "error", requeueErr)
			}
			_, _ = dbc.Exec(ctx, "SELECT pg_notify('clip_exports', $1)", exportID)
			return c.String(410, "Export file was missing. It has been re-queued. Please try exporting again.")
		}

		_ = q.UpdateClipExportLastAccessed(ctx, exportIDUUID)
		cleanupClipExportsLRU(ctx, dbc)

		ext := "." + exportData.Format
		ct := mime.TypeByExtension(ext)
		if ct != "" {
			c.Response().Header().Set(echo.HeaderContentType, ct)
		}

		// Build a human-friendly download filename.
		// Pattern: "{title}[-{cropName}]-{exportID}.ext"
		// Falls back to "clip[-{cropName}]-{exportID}.ext" when clip has no title.
		titlePart := filename.Sanitize(exportData.ClipTitle, 80)
		if titlePart == "" {
			titlePart = "clip"
		}

		// Resolve crop name from variant + clip crops
		var cropSuffix string
		if cropID, scale, ok := crops.SplitCropVariant(censor.BaseVariant(exportData.Variant)); ok {
			for _, cr := range exportData.Crops {
				if cr.ID == cropID && cr.Name != "" {
					cropSuffix = "-" + filename.Sanitize(cr.Name, 30)
					break
				}
			}
			if cropSuffix == "" {
				cropSuffix = "-cropped"
			}
			if scale != "" && scale != "1" {
				cropSuffix += "-" + filename.Sanitize(scale, 12)
			}
		}

		downloadName := titlePart + cropSuffix + "-" + exportID + ext
		return c.Attachment(exportData.FilePath, downloadName)
	}
}
