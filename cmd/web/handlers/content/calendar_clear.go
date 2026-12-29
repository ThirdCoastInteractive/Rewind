package content

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/calendar"
)

func (ui *calendarUI) clearPage(c echo.Context) error {
	username, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	channelID, channel, _, err := ui.channelID(c.Request().Context(), strings.TrimSpace(c.QueryParam("channel")))
	if err != nil || channelID == "" || ui.svc == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Could not load the calendar.")
	}
	summary, err := ui.svc.ClearPreview(c.Request().Context(), channelID, time.Now())
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "Could not preview calendar changes.")
	}
	return templates.CalendarClearPage(username, templates.CalendarClearScreen{
		ChannelID: channelID, ChannelName: channel.Name,
		Assignments: int(summary.Assignments), Protected: int(summary.Protected),
		Series: int(summary.Series), PostingRules: int(summary.PostingRules),
		Occurrences: int(summary.Occurrences), Reservations: int(summary.Reservations),
	}).Render(c.Request().Context(), c.Response())
}

func (ui *calendarUI) clearFuture(c echo.Context) error {
	username, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	if c.FormValue("confirm") != "clear-future" {
		return echo.NewHTTPError(http.StatusBadRequest, "Review the calendar changes before clearing.")
	}
	channelID, _, _, err := ui.channelID(c.Request().Context(), strings.TrimSpace(c.FormValue("channel")))
	if err != nil || channelID == "" || ui.svc == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Could not load the calendar.")
	}
	result, err := ui.svc.ClearFuture(c.Request().Context(), calendar.Human(username), channelID, c.FormValue("stop_recurring") == "true")
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "Could not clear the calendar. Nothing was changed.")
	}
	notice := fmt.Sprintf("Cleared %d future assignments. Stopped %d recurring series and %d posting rules; removed %d future series slots and %d reservations.", result.Assignments, result.Series, result.PostingRules, result.Occurrences, result.Reservations)
	return c.Redirect(http.StatusSeeOther, "/calendar?"+url.Values{"channel": {channelID}, "notice": {notice}}.Encode())
}
