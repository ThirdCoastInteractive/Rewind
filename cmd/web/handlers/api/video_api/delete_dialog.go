package video_api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

type deleteDialogSignals struct {
	DeleteVideoIDs     []string `json:"deleteVideoIds"`
	DeleteGenerated    bool     `json:"deleteGenerated"`
	DeleteMetadata     bool     `json:"deleteMetadata"`
	ArchiveProjects    bool     `json:"archiveProjects"`
	ConfirmDisk        bool     `json:"confirmDisk"`
	DeleteAllMatching  bool     `json:"deleteAllMatching"`
	DeleteDialogClose  bool     `json:"deleteDialogClose"`
	StorageChannel     string   `json:"storageChannel"`
	StorageIdleDays    int      `json:"storageIdleDays"`
	StorageSourceGB    float64  `json:"storageSourceGb"`
	StorageGeneratedMB float64  `json:"storageGeneratedMb"`
	StorageAgeN        int      `json:"storageAgeN"`
	StorageAgeUnit     string   `json:"storageAgeUnit"`
	StorageAgeBasis    string   `json:"storageAgeBasis"`
}

// HandleDeletePreview serves POST /api/videos/delete-preview and writes nothing.
func HandleDeletePreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.String(http.StatusUnauthorized, "unauthorized")
		}
		var sig deleteDialogSignals
		if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
			return c.String(http.StatusBadRequest, "invalid delete request")
		}
		if sig.DeleteDialogClose {
			common.SetSSEHeaders(c)
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			_ = sse.PatchSignals([]byte(`{"deleteDialogClose":false,"deleteStatus":"","confirmDisk":false}`))
			return sse.PatchElementTempl(templates.DeleteVideoDialogClosed(), datastar.WithSelectorID("delete-video-dialog"))
		}
		ids, omitted, err := resolveDeleteIDs(c, dbc, sig)
		if err != nil {
			return c.String(http.StatusBadRequest, err.Error())
		}
		if len(ids) == 0 {
			view := templates.DeleteVideoDialogView{Heading: "Delete videos", EmptyText: "No videos selected.", ProtectedOmitted: omitted}
			if omitted > 0 && sig.DeleteAllMatching {
				view.EmptyText = ""
			}
			common.SetSSEHeaders(c)
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			_ = patchDeleteSignals(sse, false, false, false, false, "", 0, 0)
			return sse.PatchElementTempl(templates.DeleteVideoDialog(view), datastar.WithSelectorID("delete-video-dialog"))
		}
		preview, err := storage.PreviewDelete(c.Request().Context(), dbc, ids, storage.MediaRoot())
		if err != nil {
			return c.String(http.StatusBadRequest, "could not preview delete")
		}
		if err := authorizeDeletePreview(sm, c, userID, preview); err != nil {
			return err
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		view := dialogView(preview, omitted)
		checkGenerated, checkMetadata := false, false
		var source, generated int64
		hasSource, hasGenerated := false, false
		for _, item := range preview {
			if item.CheckGenerated {
				checkGenerated = true
			}
			if item.CheckMetadata {
				checkMetadata = true
			}
			if item.SourceExists {
				hasSource = true
				source += item.SourceBytes
			}
			if item.GeneratedExists {
				hasGenerated = true
				generated += item.GeneratedBytes
			}
		}
		_ = patchDeleteSignals(sse, checkGenerated, checkMetadata, hasSource, hasGenerated, "", 0, len(preview))
		_ = sse.PatchSignals(mustJSON(map[string]any{
			"deleteSourceLabel":    format.Bytes(source),
			"deleteGeneratedLabel": format.Bytes(generated),
		}))
		return sse.PatchElementTempl(templates.DeleteVideoDialog(view), datastar.WithSelectorID("delete-video-dialog"))
	}
}

// HandleDeleteVideos serves POST /api/videos/delete and removes the chosen files before responding.
func HandleDeleteVideos(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.String(http.StatusUnauthorized, "unauthorized")
		}
		var sig deleteDialogSignals
		if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
			return c.String(http.StatusBadRequest, "invalid delete request")
		}
		ids, _, err := resolveDeleteIDs(c, dbc, sig)
		if err != nil {
			return c.String(http.StatusBadRequest, err.Error())
		}
		if len(ids) == 0 {
			return c.String(http.StatusBadRequest, "no videos selected")
		}
		preview, err := storage.PreviewDelete(c.Request().Context(), dbc, ids, storage.MediaRoot())
		if err != nil {
			return c.String(http.StatusBadRequest, "could not preview delete")
		}
		if err := authorizeDeletePreview(sm, c, userID, preview); err != nil {
			return err
		}
		needsDisk := false
		for _, item := range preview {
			if _, _, files := storage.ChosenBytes(item, sig.DeleteGenerated); files {
				needsDisk = true
				break
			}
		}
		if needsDisk && !sig.ConfirmDisk {
			return c.String(http.StatusBadRequest, "confirm the disk delete")
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		lines := make([]string, 0, len(ids))
		kept := 0
		var sourceSum, generatedSum int64
		opts := storage.DeleteOptions{
			DeleteGenerated: sig.DeleteGenerated,
			DeleteMetadata:  sig.DeleteMetadata,
			ArchiveProjects: sig.ArchiveProjects,
			Explicit:        !sig.DeleteAllMatching,
			Actor:           userID,
			Root:            storage.MediaRoot(),
		}
		for i, id := range ids {
			opts.IDs = []uuid.UUID{id}
			results, err := storage.DeleteNow(c.Request().Context(), dbc, opts)
			line := "Could not delete this video."
			if err != nil {
				line = err.Error()
			} else if len(results) > 0 {
				line = results[0].Status
				if results[0].Refused {
					kept++
				}
				sourceSum += results[0].SourceBytesDeleted
				generatedSum += results[0].GeneratedBytesDeleted
			}
			lines = append(lines, line)
			_ = patchDeleteSignals(sse, sig.DeleteGenerated, sig.DeleteMetadata, false, false, strings.Join(lines, " "), i+1, len(ids))
			if err != nil {
				break
			}
		}
		if kept > 0 {
			lines = append([]string{fmt.Sprintf("Kept %d.", kept)}, lines...)
		}
		_ = sse.PatchSignals(mustJSON(map[string]any{
			"deleteStatus":           strings.Join(lines, " "),
			"deleteDone":             len(ids),
			"deleteTotal":            len(ids),
			"confirmDisk":            false,
			"deleteSourceDeleted":    sourceSum,
			"deleteGeneratedDeleted": generatedSum,
		}))
		return nil
	}
}

func resolveDeleteIDs(c echo.Context, dbc *db.DatabaseConnection, sig deleteDialogSignals) ([]uuid.UUID, int, error) {
	if sig.DeleteAllMatching {
		filter := storage.StorageListFilter{
			IdleDays:          sig.StorageIdleDays,
			MinSourceBytes:    int64(sig.StorageSourceGB * 1024 * 1024 * 1024),
			MinGeneratedBytes: int64(sig.StorageGeneratedMB * 1024 * 1024),
			AgeN:              sig.StorageAgeN,
			AgeUnit:           sig.StorageAgeUnit,
			AgeBasis:          sig.StorageAgeBasis,
		}
		if id, err := uuid.Parse(strings.TrimSpace(sig.StorageChannel)); err == nil {
			filter.ChannelID = id
		}
		return storage.MatchingIDs(c.Request().Context(), dbc, storage.MediaRoot(), filter)
	}
	ids := make([]uuid.UUID, 0, len(sig.DeleteVideoIDs))
	seen := map[uuid.UUID]bool{}
	for _, raw := range sig.DeleteVideoIDs {
		id, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > 200 {
		return nil, 0, fmt.Errorf("too many videos selected (max %d)", 200)
	}
	return ids, 0, nil
}

func authorizeDeletePreview(sm *auth.SessionManager, c echo.Context, userID string, items []storage.DeletePreview) error {
	admin := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin
	for _, item := range items {
		if item.Orphan {
			if !admin {
				return echo.NewHTTPError(http.StatusForbidden, "forbidden")
			}
			continue
		}
		if !libraryRowDeletable(admin, userID == item.ArchivedBy, common.LiveWorkspaceWrite()) {
			return echo.NewHTTPError(http.StatusForbidden, "forbidden")
		}
	}
	return nil
}

func dialogView(items []storage.DeletePreview, omitted int) templates.DeleteVideoDialogView {
	heading := "Delete video"
	if len(items) != 1 {
		heading = "Delete videos"
	}
	view := templates.DeleteVideoDialogView{Heading: heading, ProtectedOmitted: omitted}
	for _, item := range items {
		note := itemNote(item)
		row := templates.DeleteVideoDialogItem{
			Title:     item.Title,
			Source:    format.Bytes(item.SourceBytes),
			Generated: format.Bytes(item.GeneratedBytes),
			Protected: item.Protected,
			Note:      note,
		}
		view.Items = append(view.Items, row)
		if stitchOnly(item.Refusals) {
			view.ShowArchive = true
		}
	}
	return view
}

func itemNote(item storage.DeletePreview) string {
	parts := []string{}
	if item.MarkedEarlier {
		parts = append(parts, "Marked earlier. File is still on disk.")
	}
	if item.Deleting {
		parts = append(parts, "Deleting files")
	}
	if len(item.Refusals) > 0 {
		parts = append(parts, storage.RefusalText(item.Title, item.Refusals))
	}
	return strings.Join(parts, " ")
}

func stitchOnly(blockers []storage.Blocker) bool {
	if len(blockers) == 0 {
		return false
	}
	for _, blocker := range blockers {
		if blocker.Kind != "stitch_project" {
			return false
		}
	}
	return true
}

func patchDeleteSignals(sse *datastar.ServerSentEventGenerator, generated, metadata, hasSource, hasGenerated bool, status string, done, total int) error {
	return sse.PatchSignals(mustJSON(map[string]any{
		"deleteGenerated":    generated,
		"deleteMetadata":     metadata,
		"deleteHasSource":    hasSource,
		"deleteHasGenerated": hasGenerated,
		"deleteStatus":       status,
		"deleteDone":         done,
		"deleteTotal":        total,
		"confirmDisk":        false,
	}))
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}
