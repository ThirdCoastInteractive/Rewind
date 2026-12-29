package content

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func parseReviewSelection(raw string) ([]stitch.ReviewSelectionItem, error) {
	var items []stitch.ReviewSelectionItem
	for pair := range strings.SplitSeq(raw, ",") {
		key, version, ok := strings.Cut(pair, ":")
		id, err := common.ParseUUID(key)
		if !ok || err != nil || !id.Valid || len(version) != 64 || len(items) >= 1000 {
			return nil, stitch.ErrReviewConflict
		}
		items = append(items, stitch.ReviewSelectionItem{ID: id, Version: version})
	}
	return items, nil
}

// HandleStitchReviewSelection accepts only explicit, versioned waiting cards.
// Filters restore the view and never determine which projects are changed.
func HandleStitchReviewSelection(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		actor, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		req := c.Request()
		if err := req.ParseForm(); err != nil {
			return c.String(http.StatusBadRequest, "Could not read the selection.")
		}
		form := req.PostForm
		ctx := req.Context()
		patch := strings.EqualFold(req.Header.Get("Datastar-Request"), "true")
		action := stitch.ReviewAction(form.Get("decision"))
		items, err := parseReviewSelection(form.Get("selection"))
		if err == nil {
			err = stitch.ApplyReviewSelection(ctx, dbc.Queries(ctx), actor, items, action, form["issue"], form.Get("note"))
		}
		if err != nil {
			message := "Nothing changed. " + stitch.ReviewUserMessage(err)
			if errors.Is(err, stitch.ErrReviewConflict) {
				message = "A selected cut changed. Nothing was saved. Refresh the gallery and check the selection again."
			}
			if !patch {
				return c.String(stitchReviewHTTPStatus(err), message)
			}
			return datastar.NewSSE(c.Response().Writer, req).PatchElementTempl(components.ActionFeedback("review-selection-error", message, true, nil))
		}
		query := normalizeApprovedQuery(form.Get("q"), form.Get("show"), form.Get("format"), form.Get("sort"))
		if !patch {
			return c.Redirect(http.StatusSeeOther, galleryHref(reviewGalleryPath, query, query.format, query.sort))
		}
		view, err := loadReviewQueueGallery(ctx, dbc, query, time.Now())
		sse := datastar.NewSSE(c.Response().Writer, req)
		if err != nil {
			return sse.ExecuteScript("window.location.reload()")
		}
		verb := "Sent back"
		if action == stitch.ActionDrop {
			verb = "Archived"
		}
		view.SelectionResult = fmt.Sprintf("%s %d cuts.", verb, len(items))
		if len(items) == 1 {
			view.SelectionResult = verb + " 1 cut."
		}
		return sse.PatchElementTempl(templates.StitchReviewGallery(view), datastar.WithSelectorID("approved-gallery"), datastar.WithModeReplace())
	}
}
