package clip_api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/audiobeds"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/utils/crops"
)

// exportRequest is the JSON body sent by the export panel / DataStar action.
// Cut can opt out of saved processing without editing the clip or server settings.
type exportRequest struct {
	Format      string `json:"format"`
	Quality     string `json:"quality"`
	SkipFilters bool   `json:"skip_filters"`
	Variant     string `json:"variant"` // Legacy compat: "full", "crop:<id>"
	Scale       string `json:"scale"`   // Crop enlargement: 1, 2, 4, or frame
	Censor      *struct {
		Enabled *bool `json:"enabled"`
	} `json:"censor"`
}

// Keep the selected framing ahead of optional saved video and audio filters.
func (req exportRequest) exportSpec(framing []ffmpeg.FilterSpec, stack []byte, saved censor.Options) (ffmpeg.ExportSpec, error) {
	spec := ffmpeg.ExportSpec{Format: req.Format, Quality: req.Quality, Filters: framing}
	if !req.SkipFilters {
		filters, err := clipFilterSpecs(stack)
		if err != nil {
			return spec, fmt.Errorf("saved filter stack is invalid")
		}
		spec.Filters = append(spec.Filters, filters...)
	}
	off := req.Censor != nil && req.Censor.Enabled != nil && !*req.Censor.Enabled
	if req.Format != "gif" && !off && saved.Enabled {
		opt := censor.Resolve(nil, saved)
		if err := opt.Valid(); err != nil {
			return spec, err
		}
		if opt.Mode == "clip" && audiobeds.File(opt.Clip) == "" {
			return spec, fmt.Errorf("censor sound is missing")
		}
		spec.Censor = &opt
	}
	return spec, nil
}

func clipFilterSpecs(raw []byte) ([]ffmpeg.FilterSpec, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var specs []ffmpeg.FilterSpec
	if err := json.Unmarshal(raw, &specs); err != nil {
		return nil, err
	}
	return specs, nil
}

// HandleEnqueueExport enqueues a clip export job and streams status updates via SSE.
func HandleEnqueueExport(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		clipUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)

		clipRow, err := q.GetClip(ctx, clipUUID)
		if err != nil || clipRow == nil {
			return c.String(404, "clip not found")
		}
		if err := requireClipRead(c, sm, q, clipRow, userUUID); err != nil {
			return err
		}

		clipIDStr := clipRow.ID.String()

		// Parse export spec from JSON body or fall back to legacy ?variant= query param
		var req exportRequest
		if c.Request().ContentLength != 0 {
			if err := json.NewDecoder(c.Request().Body).Decode(&req); err != nil {
				return c.String(400, "invalid export settings")
			}
		}

		// Determine variant string (for reuse matching and display)
		variant := strings.TrimSpace(req.Variant)
		if variant == "" {
			variant = strings.TrimSpace(c.QueryParam("variant"))
		}
		if variant == "" {
			variant = "full"
		}
		// A crop variant may already carry @scale. The request scale wins.
		cropID, variantScale, cropVariant := crops.SplitCropVariant(variant)
		if cropVariant {
			variant = "crop:" + cropID
		}
		// Validate variant
		if variant != "full" && variant != "cropped" && !cropVariant {
			return c.String(400, "invalid variant")
		}
		scale := strings.TrimSpace(req.Scale)
		if scale == "" {
			scale = variantScale
		}
		if scale == "" {
			scale = "1"
		}
		if !cropVariant {
			scale = "1"
		}
		if scale != "1" && scale != "2" && scale != "4" && scale != "frame" {
			return c.String(400, "invalid scale")
		}

		// Determine format with default
		format := strings.TrimSpace(req.Format)
		if format == "" {
			format = runtimecfg.String(ctx, "exports.format")
		}
		if format != "mp4" && format != "webm" && format != "gif" {
			return c.String(400, "invalid format")
		}
		req.Format = format
		var framing []ffmpeg.FilterSpec
		if cropVariant {
			var selected *crops.Crop
			for i := range clipRow.Crops {
				if clipRow.Crops[i].ID == cropID {
					selected = &clipRow.Crops[i]
					break
				}
			}
			if selected == nil {
				return c.String(400, "crop not found")
			}
			framing = []ffmpeg.FilterSpec{{
				Type:   "crop",
				Params: map[string]any{"crop_id": cropID},
			}}
			if scale != "1" {
				video, videoErr := q.GetVideoByID(ctx, clipRow.VideoID)
				if videoErr != nil || video == nil {
					return c.String(400, "video size is unknown")
				}
				width, height, apply, scaleErr := crops.ScaledExportSize(int(math.Round(video.Info.Width)), int(math.Round(video.Info.Height)), *selected, scale)
				if scaleErr != nil {
					return c.String(400, scaleErr.Error())
				}
				if apply {
					framing = append(framing, ffmpeg.FilterSpec{
						Type:   "scale",
						Params: map[string]any{"width": width, "height": height, "flags": "lanczos"},
					})
					variant = "crop:" + cropID + "@" + scale
				}
			}
		}

		if req.Quality == "" {
			req.Quality = runtimecfg.String(ctx, "exports.quality")
		}
		spec, err := req.exportSpec(framing, clipRow.FilterStack, censor.FromRuntime(ctx))
		if err != nil {
			return c.String(400, err.Error())
		}
		if spec.Censor != nil {
			variant = censor.VariantName(variant, *spec.Censor)
		}
		specJSON, err := json.Marshal(spec)
		if err != nil {
			return c.String(400, "invalid export settings")
		}

		// Start SSE response
		sse := datastar.NewSSE(c.Response().Writer, c.Request())

		// Check for existing ready export
		existingExport, reuseErr := q.FindReusableClipExport(ctx, &db.FindReusableClipExportParams{
			ClipID:    clipRow.ID,
			CreatedBy: userUUID,
			Format:    format,
			Variant:   variant,
			Spec:      specJSON,
		})
		if reuseErr == nil {
			if _, err := os.Stat(existingExport.FilePath); err == nil {
				_ = q.UpdateClipExportLastAccessed(ctx, existingExport.ID)
				cleanupClipExportsLRU(ctx, dbc)
				downloadURL := "/api/clip-exports/" + existingExport.ID.String() + "/download"
				if err := sse.PatchElementTempl(components.ClipExportStatus(clipIDStr, "Ready", "ready", downloadURL)); err != nil {
					slog.Error("failed to patch export status", "error", err)
				}
				return nil
			} else {
				// File is missing - requeue this export
				slog.Warn("reusable export file missing, requeuing", "export_id", existingExport.ID.String(), "file_path", existingExport.FilePath)
				if requeueErr := q.RequeueClipExport(ctx, existingExport.ID); requeueErr != nil {
					slog.Error("failed to requeue missing export", "export_id", existingExport.ID.String(), "error", requeueErr)
				}
				_, _ = dbc.Exec(ctx, "SELECT pg_notify('clip_exports', $1)", existingExport.ID.String())
				if err := sse.PatchElementTempl(components.ClipExportStatus(clipIDStr, "Queued...", "queued", "")); err != nil {
					slog.Error("failed to patch export status", "error", err)
				}
				return streamExportStatus(c, sse, dbc, existingExport.ID, clipIDStr)
			}
		}

		// Check for existing queued/processing export - stream its status
		pendingExport, pendingErr := q.FindOrCreatePendingClipExport(ctx, &db.FindOrCreatePendingClipExportParams{
			ClipID:    clipRow.ID,
			CreatedBy: userUUID,
			Format:    format,
			Variant:   variant,
			Spec:      specJSON,
		})
		if pendingErr == nil {
			return streamExportStatus(c, sse, dbc, pendingExport.ID, clipIDStr)
		}

		// Create new queued export
		exportID, err := q.CreateClipExport(ctx, &db.CreateClipExportParams{
			ClipID:        clipRow.ID,
			CreatedBy:     userUUID,
			Format:        format,
			Variant:       variant,
			Spec:          specJSON,
			ClipUpdatedAt: clipRow.UpdatedAt,
		})
		if err != nil {
			slog.Error("failed to create clip export", "error", err, "clip_id", clipIDStr)
			if patchErr := sse.PatchElementTempl(components.ClipExportStatus(clipIDStr, "Failed to queue", "error", "")); patchErr != nil {
				slog.Error("failed to patch export status", "error", patchErr)
			}
			return nil
		}

		// Notify encoder workers via NOTIFY
		_, _ = dbc.Exec(ctx, "SELECT pg_notify('clip_exports', $1)", exportID.String())

		// Patch initial queued status
		if err := sse.PatchElementTempl(components.ClipExportStatus(clipIDStr, "Queued...", "queued", "")); err != nil {
			slog.Error("failed to patch export status", "error", err)
			return err
		}

		// Stream status updates
		return streamExportStatus(c, sse, dbc, exportID, clipIDStr)
	}
}

// streamExportStatus polls the database for export status and patches the UI via SSE.
func streamExportStatus(c echo.Context, sse *datastar.ServerSentEventGenerator, dbc *db.DatabaseConnection, exportID pgtype.UUID, clipIDStr string) error {
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	exportIDStr := exportID.String()
	statusID := "clip-export-status-" + clipIDStr

	patch := func(text, state, downloadURL string) error {
		return sse.PatchElementTempl(
			components.ClipExportStatus(clipIDStr, text, state, downloadURL),
			datastar.WithSelectorID(statusID),
		)
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	timeout := time.NewTimer(2 * time.Hour)
	defer timeout.Stop()

	lastPct := int32(-1)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timeout.C:
			return nil
		case <-keepalive.C:
			if err := common.WriteSSEKeepalive(c); err != nil {
				return nil
			}
		case <-ticker.C:
			exportRow, err := q.GetClipExportStatus(ctx, exportID)
			if err != nil {
				if patchErr := patch("Export not found", "error", ""); patchErr != nil {
					return patchErr
				}
				return nil
			}

			switch exportRow.Status {
			case "queued":
				if err := patch("Queued…", "queued", ""); err != nil {
					return err
				}
			case "processing":
				if exportRow.ProgressPct != lastPct {
					lastPct = exportRow.ProgressPct
					if err := patch(fmt.Sprintf("Exporting %d%%…", exportRow.ProgressPct), "processing", ""); err != nil {
						return err
					}
				}
			case "ready":
				downloadURL := "/api/clip-exports/" + exportIDStr + "/download"
				if err := patch("", "ready", downloadURL); err != nil {
					return err
				}
				// Auto-download via script execution
				if err := sse.ExecuteScript("window.location.href = '" + downloadURL + "';"); err != nil {
					return err
				}
				return nil
			case "error":
				errMsg := "Export failed"
				if exportRow.LastError != nil && *exportRow.LastError != "" {
					errMsg = *exportRow.LastError
				}
				if err := patch(errMsg, "error", ""); err != nil {
					return err
				}
				return nil
			}
		}
	}
}

// HandleExportStatusStream streams export status updates via SSE.
