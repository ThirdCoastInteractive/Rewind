package content

import (
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// RegisterLibraryBatch mounts clip archive and stitch batch export.
// pages uses an empty prefix. apiGroup is unused; the posts are page routes.
func RegisterLibraryBatch(pages *echo.Group, apiGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if pages == nil {
		return
	}
	_ = apiGroup
	pages.POST("/clips/archive", postClipArchive(sm, dbc, false))
	pages.POST("/clips/restore", postClipArchive(sm, dbc, true))
	pages.POST("/stitch/export-selected", postStitchExportSelected(sm, dbc))
}

func postClipArchive(sm *auth.SessionManager, dbc *db.DatabaseConnection, restore bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := exportsSession(c, sm)
		if err != nil {
			return err
		}
		ids, force := clipArchiveIDs(c)
		if len(ids) == 0 {
			return patchClipArchive(c, "Select at least one clip.", true, "")
		}
		if len(ids) > 30 {
			ids = ids[:30]
		}
		parsed := make([]pgtype.UUID, 0, len(ids))
		for _, raw := range ids {
			var id pgtype.UUID
			if err := id.Scan(raw); err != nil || !id.Valid {
				return patchClipArchive(c, "One of the selected clips has an invalid id.", true, "")
			}
			parsed = append(parsed, id)
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		for _, id := range parsed {
			clip, err := q.GetClip(ctx, id)
			if err != nil || clip.CreatedBy != owner {
				return patchClipArchive(c, "One of the selected clips is unavailable in your library.", true, "")
			}
			if _, err := common.RequireVideoPreviewMetadata(c, q, clip.VideoID, plugin.ActionVideoWrite); err != nil {
				return patchClipArchive(c, "One of the selected clips is unavailable in your library.", true, "")
			}
		}
		if !restore && !force {
			hits, err := q.ClipHit(ctx, parsed)
			if err != nil {
				return patchClipArchive(c, "The clip list could not be checked.", true, "")
			}
			blocked := 0
			for _, hit := range hits {
				if hit.Exists {
					blocked++
				}
			}
			if blocked > 0 {
				return patchClipArchive(c, fmt.Sprintf("%d selected clips are used in Stitch projects. Those projects will still reference the archived clips.", blocked), true, strings.Join(ids, ","))
			}
		}
		if restore {
			err = q.ClipArchiveRestore(ctx, parsed)
		} else {
			err = q.ClipArchiveSet(ctx, parsed)
		}
		if err != nil {
			return patchClipArchive(c, "The clips could not be updated.", true, "")
		}
		verb := "Archived"
		if restore {
			verb = "Restored"
		}
		noun := "clips"
		if len(parsed) == 1 {
			noun = "clip"
		}
		sse := datastar.NewSSE(c.Response(), c.Request())
		if err := sse.PatchElementTempl(templates.ClipLibraryNotice(fmt.Sprintf("%s %d %s.", verb, len(parsed), noun), false, "", "")); err != nil {
			return err
		}
		return sse.ExecuteScript("window.RewindStudioLibrary?.refreshClips()")
	}
}

func clipArchiveIDs(c echo.Context) ([]string, bool) {
	var signals struct {
		ClipID any  `json:"clip_id"`
		Force  bool `json:"force"`
	}
	_ = datastar.ReadSignals(c.Request(), &signals)
	var raw []string
	switch value := signals.ClipID.(type) {
	case string:
		raw = strings.Split(value, ",")
	case []any:
		for _, item := range value {
			raw = append(raw, fmt.Sprint(item))
		}
	}
	if len(raw) == 0 {
		raw = c.Request().Form["clip_id"]
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" || seen[strings.ToLower(id)] {
			continue
		}
		seen[strings.ToLower(id)] = true
		out = append(out, id)
	}
	force := signals.Force || c.FormValue("force") == "1" || c.FormValue("force") == "true"
	return out, force
}

func patchClipArchive(c echo.Context, message string, failed bool, confirmIDs string) error {
	return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.ClipLibraryNotice(message, failed, confirmIDs, ""))
}
