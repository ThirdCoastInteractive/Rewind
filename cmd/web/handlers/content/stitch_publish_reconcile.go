package content

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/youtube"
)

// HandleAttachYouTubeID stores a person's confirmed video id and does not upload.
func HandleAttachYouTubeID(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		project, err := reviewProjectID(c.Param("id"))
		if err != nil {
			return respondApprovedGallery(c, dbc, "Choose a project.")
		}
		message := ""
		if _, err = youtube.AttachConfirmedVideoID(c.Request().Context(), dbc, userID, project, c.FormValue("youtube_video_id")); err != nil {
			message = err.Error()
		}
		return respondApprovedGallery(c, dbc, message)
	}
}

// HandleAuthorizeYouTubeAttempt records the person and the reason, then starts one upload.
func HandleAuthorizeYouTubeAttempt(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		project, err := reviewProjectID(c.Param("id"))
		if err != nil {
			return respondApprovedGallery(c, dbc, "Choose a project.")
		}
		message := ""
		result, err := youtube.AuthorizeOneAttempt(c.Request().Context(), dbc, youtube.Client{}, userID, project, c.FormValue("reason"))
		if err != nil {
			message = err.Error()
		} else {
			message = youtubeAttemptMessage(result)
		}
		return respondApprovedGallery(c, dbc, message)
	}
}

func youtubeAttemptMessage(result map[string]any) string {
	if message, ok := result["message"].(string); ok && strings.TrimSpace(message) != "" {
		return message
	}
	if result["published"] == true {
		return "YouTube accepted the upload."
	}
	return "The upload did not start. Check the upload status and recovery options."
}

// HandleSendBackFromApproved clears upload approval and returns the project to working.
// A chosen reason or a typed note is stored. A click with neither stores "Sent back."
// A planned slot is released with it. A scheduled or published project stays.
func HandleSendBackFromApproved(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		project, err := reviewProjectID(c.Param("id"))
		if err != nil {
			return respondApprovedGallery(c, dbc, "Choose a project.")
		}
		ctx := c.Request().Context()
		_, err = stitch.SendBackFromApproved(ctx, dbc, project, userID, approvedReturnReason(c))
		message := ""
		if err != nil {
			message = stitch.ReviewUserMessage(err)
		}
		return respondApprovedGallery(c, dbc, message)
	}
}

// HandleDropFromApproved archives an approved project. It does not ask for a note.
func HandleDropFromApproved(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		project, err := reviewProjectID(c.Param("id"))
		if err != nil {
			return respondApprovedGallery(c, dbc, "Choose a project.")
		}
		_, err = stitch.DropFromApproved(c.Request().Context(), dbc, project, userID)
		message := ""
		if err != nil {
			message = stitch.ReviewUserMessage(err)
		}
		return respondApprovedGallery(c, dbc, message)
	}
}

// respondApprovedGallery patches the open gallery when DataStar posted the form.
// A request without that header still redirects, so the action works with scripts off.
func respondApprovedGallery(c echo.Context, dbc *db.DatabaseConnection, message string) error {
	message = strings.TrimSpace(message)
	if len(message) > 300 {
		message = message[:300]
	}
	if !strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
		if message != "" {
			return reviewApprovedError(c, message)
		}
		return c.Redirect(http.StatusSeeOther, reviewApprovedLocation(c, ""))
	}
	query := normalizeApprovedQuery(c.FormValue("q"), c.FormValue("show"), c.FormValue("format"), c.FormValue("sort"))
	view, loadErr := loadApprovedGallery(c.Request().Context(), dbc, query, time.Now())
	if loadErr != nil {
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.ExecuteScript("window.RewindNavigation.redirect(" + strconv.Quote(reviewApprovedLocation(c, message)) + ")")
	}
	if message != "" {
		if view.Notice != "" {
			view.Notice = message + " " + view.Notice
		} else {
			view.Notice = message
		}
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.StitchReviewGallery(view), datastar.WithSelectorID("approved-gallery"), datastar.WithModeReplace()); err != nil {
		return err
	}
	if message != "" {
		return sse.ExecuteScript("document.getElementById('approved-notice')?.scrollIntoView({block:'nearest'})")
	}
	return nil
}

// approvedReturnReason uses a typed note when there is one, then a chosen
// reason. A click with neither still leaves the approved list.
func approvedReturnReason(c echo.Context) string {
	if note := strings.TrimSpace(c.FormValue("note")); note != "" {
		return note
	}
	if reason := strings.TrimSpace(c.FormValue("reason")); reason != "" {
		return reason
	}
	return "Sent back."
}

func reviewProjectID(raw string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(strings.TrimSpace(raw)); err != nil || !id.Valid {
		return pgtype.UUID{}, echo.NewHTTPError(http.StatusBadRequest, "invalid project")
	}
	return id, nil
}

func reviewApprovedError(c echo.Context, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Could not update the upload."
	}
	return c.Redirect(http.StatusSeeOther, reviewApprovedLocation(c, message))
}

// reviewApprovedLocation is the approved gallery, plus posted filters and an optional error.
func reviewApprovedLocation(c echo.Context, message string) string {
	values := url.Values{}
	for _, key := range []string{"q", "show", "format", "sort"} {
		if value := strings.TrimSpace(c.FormValue(key)); value != "" {
			values.Set(key, value)
		}
	}
	if message != "" {
		values.Set("error", message)
	}
	if len(values) == 0 {
		return reviewApprovedPath
	}
	return reviewApprovedPath + "?" + values.Encode()
}
