package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/calendar"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/toolerr"
)

// RegisterCalendarPages registers the calendar, the series manager, and their posts.
func RegisterCalendarPages(e *echo.Echo, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	ui := &calendarUI{sm: sm, svc: calendar.New(dbc)}
	e.GET("/calendar", ui.page)
	e.GET("/calendar/clear", ui.clearPage)
	e.POST("/calendar/clear", ui.clearFuture)
	e.GET("/calendar/series", ui.seriesPage)
	e.POST("/calendar/reschedule", ui.reschedule)
	e.POST("/calendar/assign", ui.assign)
	e.POST("/calendar/unassign", ui.unassign)
	e.POST("/calendar/lock", ui.lockItem)
	e.POST("/calendar/flag", ui.flag)
	e.POST("/calendar/flag/resolve", ui.resolveFlag)
	e.POST("/calendar/flag/dismiss", ui.dismissFlag)
	e.POST("/calendar/comment", ui.comment)
	e.POST("/calendar/feedback/reply", ui.reply)
	e.POST("/calendar/feedback/resolve", ui.resolveFeedback)
	e.POST("/calendar/slot-lock", ui.slotLock)
	e.POST("/calendar/series/save", ui.saveSeries)
	e.POST("/calendar/series/confirm", ui.confirmSeries)
	e.POST("/calendar/series/state", ui.seriesState)
	e.POST("/calendar/series/lock", ui.seriesLock)
	e.POST("/calendar/occurrence/skip", ui.skipOccurrence)
	e.POST("/calendar/occurrence/edit", ui.editOccurrence)
	e.POST("/calendar/occurrence/unfill", ui.unfillOccurrence)
	e.POST("/calendar/occurrence/fill", ui.fillOccurrence)
}

// RegisterCalendarAPI registers calendar fragments and the activity stream.
func RegisterCalendarAPI(api *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	ui := &calendarUI{sm: sm, svc: calendar.New(dbc)}
	api.GET("/calendar/events", ui.events)
	api.GET("/calendar/side", ui.side)
}

// RegisterCadence registers POST /calendar/cadence.
// pages is the root group, with an empty prefix, same as the export censor routes.
func RegisterCadence(pages *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if pages == nil {
		return
	}
	ui := &calendarUI{sm: sm, svc: calendar.New(dbc)}
	pages.POST("/calendar/cadence", ui.saveCadence)
}

type calendarUI struct {
	sm  *auth.SessionManager
	svc *calendar.Service
}

type timedBlock struct {
	at    time.Time
	block templates.CalendarBlock
}

type formError string

func (e formError) Error() string { return string(e) }

func (ui *calendarUI) page(c echo.Context) error {
	username, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	screen, items := ui.loadBoard(c, "")
	ctx := c.Request().Context()
	if screen.ChannelID != "" {
		if c.QueryParam("details") == "1" {
			ui.loadSide(ctx, &screen, items)
		} else {
			token := uuid.NewString()
			q := url.Values{"view": {screen.View}, "date": {screen.Date}, "channel": {screen.ChannelID}, "token": {token}}
			screen.SideLoadID = calendarSideLoadID(token)
			screen.SideLoadAction = "@get(" + strconv.Quote("/api/calendar/side?"+q.Encode()) + ", {retry:'never', filterSignals:{include:/^$/}})"
			screen.SideFullURL = calendarHref(screen.View, parseAnchor(screen.Date), screen.ChannelID) + "&details=1#calendar-side"
		}
	}
	return templates.CalendarPage(username, screen).Render(ctx, c.Response())
}

func calendarSideLoadID(token string) string { return "calendar-side-load-" + token }

func (ui *calendarUI) side(c echo.Context) error {
	_, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	token, tokenErr := uuid.Parse(c.QueryParam("token"))
	channelID, channelErr := uuid.Parse(c.QueryParam("channel"))
	if tokenErr != nil || channelErr != nil {
		return c.NoContent(http.StatusBadRequest)
	}
	if ui.svc == nil {
		return c.NoContent(http.StatusServiceUnavailable)
	}
	ctx := c.Request().Context()
	anchor := parseAnchor(c.QueryParam("date"))
	screen := calendarShell(normView(c.QueryParam("view")), anchor, calendar.Channel{ID: channelID.String()}, nil)
	from, to := calendarSpan(screen.View, anchor)
	items, err := ui.svc.ReadCalendarItems(ctx, screen.ChannelID, from, to)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "Could not load calendar details.")
	}
	flags, _ := ui.svc.ListFlags(ctx, screen.ChannelID, nil, from, to)
	screen.Flags = flagRows(flags)
	ui.loadSide(ctx, &screen, items)
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
		templates.CalendarSideContent(screen), datastar.WithSelectorID(calendarSideLoadID(token.String())), datastar.WithModeReplace(),
	)
}

func (ui *calendarUI) seriesPage(c echo.Context) error {
	username, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	screen := ui.loadSeries(c, "")
	return templates.SeriesPage(username, screen, ui.loadCadence(c, "")).Render(c.Request().Context(), c.Response())
}

func (ui *calendarUI) reschedule(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		when, err := requiredTime(c.FormValue("publish_at"), "Publish time is required.")
		if err != nil {
			return err
		}
		id := strings.TrimSpace(c.FormValue("item_id"))
		if id == "" {
			return formError("Choose an item.")
		}
		_, err = ui.svc.Reschedule(ctx, actor, id, when, formVersion(c))
		return err
	})
}

func (ui *calendarUI) assign(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		when, err := requiredTime(c.FormValue("publish_at"), "Publish time is required.")
		if err != nil {
			return err
		}
		projectID := strings.TrimSpace(c.FormValue("project_id"))
		if projectID == "" {
			return formError("Choose a project.")
		}
		item, err := ui.svc.AssignProject(ctx, actor, projectID, when, formBool(c, "force"), formVersion(c))
		if err != nil {
			return err
		}
		if item.AllowedAction == "reschedule_item" {
			return formError("This project already has a time. Reschedule that item.")
		}
		return nil
	})
}

func (ui *calendarUI) unassign(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("item_id"))
		if id == "" {
			return formError("Choose an item.")
		}
		return ui.svc.Unassign(ctx, actor, id, formVersion(c))
	})
}

func (ui *calendarUI) lockItem(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("item_id"))
		if id == "" {
			return formError("Choose an item.")
		}
		_, err := ui.svc.SetItemLock(ctx, actor, id, formBool(c, "locked"), strings.TrimSpace(c.FormValue("reason")), formVersion(c))
		return err
	})
}

func (ui *calendarUI) flag(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		itemID := strings.TrimSpace(c.FormValue("item_id"))
		occID := strings.TrimSpace(c.FormValue("occurrence_id"))
		seriesID := strings.TrimSpace(c.FormValue("series_id"))
		if itemID == "" && occID == "" && seriesID == "" {
			return formError("Choose what to flag.")
		}
		from, err := optionalTime(c.FormValue("target_from"), "Window start is not a time.")
		if err != nil {
			return err
		}
		to, err := optionalTime(c.FormValue("target_to"), "Window end is not a time.")
		if err != nil {
			return err
		}
		_, err = ui.svc.CreateFlag(ctx, actor, itemID, occID, seriesID, strings.TrimSpace(c.FormValue("reason")), from, to)
		return err
	})
}

func (ui *calendarUI) resolveFlag(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("flag_id"))
		if id == "" {
			return formError("Choose a flag.")
		}
		when, err := optionalTime(c.FormValue("publish_at"), "New time is not a time.")
		if err != nil {
			return err
		}
		_, err = ui.svc.ResolveFlag(ctx, actor, id, when, strings.TrimSpace(c.FormValue("resolution_note")), formVersion(c))
		return err
	})
}

func (ui *calendarUI) dismissFlag(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("flag_id"))
		reason := strings.TrimSpace(c.FormValue("reason"))
		if id == "" || reason == "" {
			return formError("A dismiss reason is required.")
		}
		_, err := ui.svc.DismissFlag(ctx, actor, id, reason)
		return err
	})
}

func (ui *calendarUI) comment(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		targetType := strings.TrimSpace(c.FormValue("target_type"))
		targetRef := strings.TrimSpace(c.FormValue("target_ref"))
		body := strings.TrimSpace(c.FormValue("body"))
		if targetType == "" || targetRef == "" || body == "" {
			return formError("A comment needs a target and text.")
		}
		channelID, _, _, err := ui.channelID(ctx, strings.TrimSpace(c.FormValue("channel")))
		if err != nil {
			return err
		}
		_, err = ui.svc.CreateFeedback(ctx, actor, channelID, targetType, targetRef, body, "")
		return err
	})
}

func (ui *calendarUI) reply(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("feedback_id"))
		body := strings.TrimSpace(c.FormValue("body"))
		if id == "" || body == "" {
			return formError("A reply needs text.")
		}
		_, err := ui.svc.ReplyFeedback(ctx, actor, id, body)
		return err
	})
}

func (ui *calendarUI) resolveFeedback(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		if c.FormValue("reopen") == "1" {
			targetType := strings.TrimSpace(c.FormValue("target_type"))
			targetRef := strings.TrimSpace(c.FormValue("target_ref"))
			if targetType == "" || targetRef == "" {
				return formError("Choose a thread to reopen.")
			}
			channelID, _, _, err := ui.channelID(ctx, strings.TrimSpace(c.FormValue("channel")))
			if err != nil {
				return err
			}
			_, err = ui.svc.CreateFeedback(ctx, actor, channelID, targetType, targetRef, "Reopened.", "")
			return err
		}
		id := strings.TrimSpace(c.FormValue("feedback_id"))
		if id == "" {
			return formError("Choose a thread.")
		}
		_, err := ui.svc.ResolveFeedback(ctx, actor, id, strings.TrimSpace(c.FormValue("note")))
		return err
	})
}

func (ui *calendarUI) slotLock(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		start, err := requiredTime(c.FormValue("start"), "Window start is required.")
		if err != nil {
			return err
		}
		end, err := requiredTime(c.FormValue("end"), "Window end is required.")
		if err != nil {
			return err
		}
		channelID, _, _, err := ui.channelID(ctx, strings.TrimSpace(c.FormValue("channel")))
		if err != nil {
			return err
		}
		_, err = ui.svc.SetSlotLock(ctx, actor, channelID, start, end, strings.TrimSpace(c.FormValue("kind")), formBool(c, "locked"), strings.TrimSpace(c.FormValue("reason")))
		return err
	})
}

func (ui *calendarUI) saveSeries(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		form, err := readSeriesForm(c)
		if err != nil {
			return err
		}
		id := strings.TrimSpace(c.FormValue("series_id"))
		if id == "" {
			channelID, _, _, chErr := ui.channelID(ctx, strings.TrimSpace(c.FormValue("channel")))
			if chErr != nil {
				return chErr
			}
			lead := form.lead
			created, createErr := ui.svc.CreateSeries(ctx, actor, channelID, form.name, form.rrule, form.format, form.source, form.filter, form.title, form.desc, form.playlist, form.tags, form.thumb, form.end, &lead)
			if createErr != nil {
				return createErr
			}
			ver := created.Version
			_, updateErr := ui.svc.UpdateSeries(ctx, actor, created.ID, &ver, map[string]any{"censor": form.censor}, "series", "")
			return updateErr
		}
		scope := strings.TrimSpace(c.FormValue("scope"))
		if scope == "" {
			scope = "series"
		}
		if scope != "series" && scope != "following" {
			return formError("Scope must be the whole series or this and following.")
		}
		fromOcc := strings.TrimSpace(c.FormValue("from_occurrence_id"))
		if scope == "following" && fromOcc == "" {
			return formError("From occurrence is required for this and following.")
		}
		patch := form.patch()
		_, err = ui.svc.UpdateSeries(ctx, actor, id, formVersion(c), patch, scope, fromOcc)
		return err
	})
}

func (ui *calendarUI) confirmSeries(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("series_id"))
		approve := c.FormValue("approve")
		if id == "" || (approve != "true" && approve != "false") {
			return formError("Confirm or reject the series.")
		}
		_, err := ui.svc.ConfirmSeries(ctx, actor, id, approve == "true", strings.TrimSpace(c.FormValue("note")))
		return err
	})
}

func (ui *calendarUI) seriesState(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("series_id"))
		state := strings.TrimSpace(c.FormValue("state"))
		switch state {
		case "active", "paused", "ended":
		default:
			return formError("State must be active, paused, or ended.")
		}
		if id == "" {
			return formError("Choose a series.")
		}
		_, err := ui.svc.SetSeriesState(ctx, actor, id, state)
		return err
	})
}

func (ui *calendarUI) seriesLock(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("series_id"))
		if id == "" {
			return formError("Choose a series.")
		}
		_, err := ui.svc.SetSeriesLock(ctx, actor, id, formBool(c, "locked"), strings.TrimSpace(c.FormValue("reason")))
		return err
	})
}

func (ui *calendarUI) skipOccurrence(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("occurrence_id"))
		reason := strings.TrimSpace(c.FormValue("reason"))
		if id == "" || reason == "" {
			return formError("A skip reason is required.")
		}
		_, err := ui.svc.SkipOccurrence(ctx, actor, id, reason, formVersion(c))
		return err
	})
}

func (ui *calendarUI) editOccurrence(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("occurrence_id"))
		if id == "" {
			return formError("Choose an occurrence.")
		}
		when, err := requiredTime(c.FormValue("scheduled_at"), "When is required.")
		if err != nil {
			return err
		}
		_, err = ui.svc.EditOccurrence(ctx, actor, id, formVersion(c), &when, nil)
		return err
	})
}

func (ui *calendarUI) unfillOccurrence(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		id := strings.TrimSpace(c.FormValue("occurrence_id"))
		if id == "" {
			return formError("Choose an occurrence.")
		}
		reason := strings.TrimSpace(c.FormValue("reason"))
		if reason == "" {
			reason = "unfilled"
		}
		_, err := ui.svc.UnfillOccurrence(ctx, actor, id, reason, formVersion(c))
		return err
	})
}

func (ui *calendarUI) fillOccurrence(c echo.Context) error {
	return ui.post(c, func(ctx context.Context, actor calendar.Actor) error {
		occID := strings.TrimSpace(c.FormValue("occurrence_id"))
		projectID := strings.TrimSpace(c.FormValue("project_id"))
		if occID == "" || projectID == "" {
			return formError("Drop a project on the need.")
		}
		_, err := ui.svc.FillOccurrence(ctx, actor, occID, projectID, formVersion(c))
		return err
	})
}

func (ui *calendarUI) saveCadence(c echo.Context) error {
	username, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	if parseErr := c.Request().ParseForm(); parseErr != nil {
		return ui.writeCadence(c, username, ui.loadCadence(c, "Could not read the cadence form."), false)
	}
	if formLast(c, "rules_present") != "1" {
		return ui.writeCadence(c, username, ui.loadCadence(c, "Open cadence and try again."), false)
	}
	rows, err := readCadenceDrafts(c)
	if err != nil {
		return ui.writeCadence(c, username, ui.cadenceBoard(c, publicErr(err, "Could not read the cadence rules."), rows), false)
	}
	op := formLast(c, "op")
	rows, mode, err := applyCadenceOp(op, rows)
	if err != nil {
		return ui.writeCadence(c, username, ui.cadenceBoard(c, publicErr(err, "Could not update the cadence rules."), rows), false)
	}
	if mode != "save" {
		notice := "Added a short interval. Save cadence to replace this channel's rules."
		if op == "add-long" {
			notice = "Added a long fixed time. Save cadence to replace this channel's rules."
		}
		if strings.HasPrefix(op, "remove:") {
			notice = "Removed a rule. Save cadence to replace this channel's rules."
		}
		return ui.writeCadence(c, username, ui.cadenceBoard(c, notice, rows), false)
	}
	if ui.svc == nil {
		return ui.writeCadence(c, username, ui.cadenceBoard(c, "Calendar is unavailable.", rows), false)
	}
	rules, err := cadenceRulesForSave(rows)
	if err != nil {
		return ui.writeCadence(c, username, ui.cadenceBoard(c, publicErr(err, "Could not save the cadence rules."), rows), false)
	}
	channelID, _, _, chErr := ui.channelID(c.Request().Context(), strings.TrimSpace(c.FormValue("channel")))
	if chErr != nil || channelID == "" {
		return ui.writeCadence(c, username, ui.cadenceBoard(c, publicErr(chErr, "Could not load the cadence rules."), rows), false)
	}
	saved, err := ui.svc.SetCadence(c.Request().Context(), calendar.Human(username), channelID, rules)
	if err != nil {
		return ui.writeCadence(c, username, ui.cadenceBoard(c, publicErr(err, "Could not save the cadence rules."), rows), false)
	}
	board := ui.cadenceBoard(c, "Cadence saved.", draftsFromRules(saved))
	board.ChannelID = channelID
	return ui.writeCadence(c, username, board, true)
}

func (ui *calendarUI) writeCadence(c echo.Context, username string, board templates.CadenceBoard, redirect bool) error {
	if datastarRequest(c) {
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
			templates.CadenceRules(board), datastar.WithSelectorID("cadence-rules"),
		)
	}
	if redirect {
		return c.Redirect(http.StatusSeeOther, cadencePageURL(c, board.Notice))
	}
	screen := ui.loadSeries(c, "")
	return templates.SeriesPage(username, screen, board).Render(c.Request().Context(), c.Response())
}

func (ui *calendarUI) post(c echo.Context, fn func(context.Context, calendar.Actor) error) error {
	username, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	if ui.svc == nil {
		return ui.finish(c, username, "Calendar is unavailable.")
	}
	_ = c.Request().ParseForm()
	notice := ""
	if err = fn(c.Request().Context(), calendar.Human(username)); err != nil {
		notice = publicErr(err, "Could not update the calendar.")
	}
	return ui.finish(c, username, notice)
}

func (ui *calendarUI) finish(c echo.Context, username, notice string) error {
	if !datastarRequest(c) {
		return c.Redirect(http.StatusSeeOther, ui.backURL(c, notice))
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if c.FormValue("surface") == "series" {
		screen := ui.loadSeries(c, notice)
		return sse.PatchElementTempl(templates.SeriesManager(screen, ui.loadCadence(c, "")), datastar.WithSelectorID("series-manager"))
	}
	screen, items := ui.loadBoard(c, notice)
	if err := sse.PatchElementTempl(templates.CalendarBoard(screen), datastar.WithSelectorID("calendar-board")); err != nil {
		return err
	}
	if screen.ChannelID != "" {
		ui.loadSide(c.Request().Context(), &screen, items)
	}
	return sse.PatchElementTempl(templates.CalendarSide(screen), datastar.WithSelectorID("calendar-side"))
}

func (ui *calendarUI) events(c echo.Context) error {
	_, ok, err := signedIn(c, ui.sm)
	if !ok {
		return err
	}
	if ui.svc == nil {
		return c.NoContent(http.StatusServiceUnavailable)
	}
	ctx := c.Request().Context()
	channelID, _, _, err := ui.channelID(ctx, strings.TrimSpace(c.QueryParam("channel")))
	if err != nil || channelID == "" {
		return c.NoContent(http.StatusServiceUnavailable)
	}
	common.SetSSEHeaders(c)
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	seen := map[string]bool{}
	cursor := time.Now()
	if rows, loadErr := ui.svc.Activity(ctx, channelID, "", "", time.Time{}, time.Time{}, 100); loadErr == nil {
		for _, row := range rows {
			seen[activityKey(row)] = true
			if ts, ok := parseChicago(row.TS); ok == nil && ts.After(cursor) {
				cursor = ts
			}
		}
	}
	var live []templates.CalendarActivityRow
	poll := time.NewTicker(3 * time.Second)
	beat := time.NewTicker(15 * time.Second)
	defer poll.Stop()
	defer beat.Stop()
	if err = common.WriteSSEKeepalive(c); err != nil {
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-beat.C:
			if err = common.WriteSSEKeepalive(c); err != nil {
				return nil
			}
		case <-poll.C:
			if ctx.Err() != nil {
				return nil
			}
			rows, loadErr := ui.svc.Activity(ctx, channelID, "", "", cursor.Add(-2*time.Second), time.Time{}, 100)
			if loadErr != nil {
				continue
			}
			added := false
			for _, row := range rows {
				key := activityKey(row)
				if seen[key] {
					continue
				}
				ts, tsErr := parseChicago(row.TS)
				if tsErr != nil || !ts.After(cursor.Add(-2*time.Second)) {
					seen[key] = true
					continue
				}
				seen[key] = true
				if ts.After(cursor) {
					cursor = ts
				}
				live = append(live, activityRow(row))
				added = true
			}
			if !added {
				continue
			}
			if len(live) > 50 {
				live = append([]templates.CalendarActivityRow(nil), live[len(live)-50:]...)
			}
			if err = sse.PatchElementTempl(templates.CalendarActivityLive(live), datastar.WithSelectorID("calendar-activity-live")); err != nil {
				return nil
			}
		}
	}
}

func (ui *calendarUI) loadBoard(c echo.Context, notice string) (templates.CalendarScreen, []calendar.Item) {
	ctx := c.Request().Context()
	viewName := normView(c.FormValue("view"))
	anchor := parseAnchor(c.FormValue("date"))
	if notice == "" {
		notice = strings.TrimSpace(c.QueryParam("notice"))
	}
	channelID, channel, channels, chErr := ui.channelID(ctx, strings.TrimSpace(c.FormValue("channel")))
	screen := calendarShell(viewName, anchor, channel, channels)
	if ui.svc == nil {
		screen.Notice = "Calendar is unavailable."
		screen.Days = emptyDays(viewName, anchor)
		return screen, nil
	}
	if channelID == "" {
		screen.Notice = publicErr(chErr, "Could not load the calendar.")
		screen.Days = emptyDays(viewName, anchor)
		return screen, nil
	}
	from, to := calendarSpan(viewName, anchor)
	cal, err := ui.svc.GetCalendar(ctx, channelID, from, to, nil, nil)
	if err != nil {
		if notice == "" {
			notice = publicErr(err, "Could not load the calendar.")
		}
		screen.Notice = notice
		screen.Days = emptyDays(viewName, anchor)
		return screen, nil
	}
	if q, qErr := ui.svc.Quota(ctx, channelID); qErr == nil {
		screen.Quota = quotaText(q)
	} else if notice == "" {
		notice = publicErr(qErr, "Could not load the calendar.")
	}
	var seriesRows []calendar.Series
	if rows, sErr := ui.svc.ListSeries(ctx, channelID, []string{"active", "proposed", "paused", "ended"}); sErr == nil {
		seriesRows = rows
	}
	seriesByID := map[string]calendar.Series{}
	for _, row := range seriesRows {
		seriesByID[row.ID] = row
	}
	flags, _ := ui.svc.ListFlags(ctx, channelID, nil, from, to)
	screen.Flags = flagRows(flags)
	if needs, nErr := ui.svc.ReadSeriesNeeds(ctx, channelID, "", 7); nErr == nil {
		screen.Needs = needRows(needs, channelID)
	}
	screen.Days = buildDays(viewName, anchor, channelID, cal, seriesByID, flags)
	if summary, summaryErr := ui.svc.ClearPreview(ctx, channelID, time.Now()); summaryErr == nil {
		screen.ScheduleSummary = fmt.Sprintf("%d upcoming assignments · %d recurring series · %d posting rules", summary.Assignments, summary.Series, summary.PostingRules)
	}
	screen.Notice = notice
	return screen, cal.Items
}

func (ui *calendarUI) loadSide(ctx context.Context, screen *templates.CalendarScreen, items []calendar.Item) {
	channelID := screen.ChannelID
	from, to := calendarSpan(screen.View, parseAnchor(screen.Date))
	if projects, pErr := ui.svc.ListUnscheduled(ctx, channelID, "", "", 50); pErr == nil {
		screen.Queue = queueRows(projects, items)
	}
	if threads, fErr := ui.svc.ListFeedback(ctx, channelID, "", "", nil, time.Time{}); fErr == nil {
		screen.Threads = feedbackThreads(threads)
	}
	if entries, aErr := ui.svc.Activity(ctx, channelID, "", "", from, to, 100); aErr == nil {
		for _, entry := range entries {
			screen.Activity = append(screen.Activity, activityRow(entry))
		}
	}
}

func (ui *calendarUI) loadSeries(c echo.Context, notice string) templates.SeriesScreen {
	ctx := c.Request().Context()
	anchor := parseAnchor(c.FormValue("date"))
	if notice == "" {
		notice = strings.TrimSpace(c.QueryParam("notice"))
	}
	channelID, channel, channels, chErr := ui.channelID(ctx, strings.TrimSpace(c.FormValue("channel")))
	selected := strings.TrimSpace(c.FormValue("series_id"))
	if selected == "" {
		selected = strings.TrimSpace(c.FormValue("series"))
	}
	screen := templates.SeriesScreen{
		Notice:      notice,
		ChannelID:   channelID,
		ChannelName: channel.Name,
		Date:        anchor.Format("2006-01-02"),
		SelectedID:  selected,
		Channels:    channelChoices(channels),
		CalendarURL: calendarHref("week", anchor, channelID),
	}
	if ui.svc == nil {
		screen.Notice = "Calendar is unavailable."
		return screen
	}
	if channelID == "" {
		screen.Notice = publicErr(chErr, "Could not load the calendar.")
		return screen
	}
	if err := ui.svc.Materialize(ctx, channelID, time.Now()); err != nil && screen.Notice == "" {
		screen.Notice = publicErr(err, "Could not load the calendar.")
	}
	rows, err := ui.svc.ListSeries(ctx, channelID, []string{"active", "proposed", "paused", "ended"})
	if err != nil && screen.Notice == "" {
		screen.Notice = publicErr(err, "Could not load the calendar.")
	}
	for _, row := range rows {
		view := seriesRow(row)
		if row.Status == "proposed" {
			screen.Proposed = append(screen.Proposed, view)
			continue
		}
		screen.Rows = append(screen.Rows, view)
	}
	if needs, nErr := ui.svc.ReadSeriesNeeds(ctx, channelID, "", 7); nErr == nil {
		screen.Needs = needRows(needs, channelID)
	}
	if selected != "" {
		detail, dErr := ui.svc.GetSeries(ctx, selected, anchor.AddDate(0, 0, -14), anchor.AddDate(0, 0, 21))
		if dErr != nil && screen.Notice == "" {
			screen.Notice = publicErr(dErr, "Could not load the calendar.")
		} else if dErr == nil {
			row := seriesRow(detail.Series)
			occurrences := make([]templates.SeriesOccurrence, 0, len(detail.Occurrences))
			for _, occ := range detail.Occurrences {
				occurrences = append(occurrences, seriesOccurrence(occ))
			}
			screen.Selected = &templates.SeriesDetail{SeriesRow: row, Occurrences: occurrences}
			screen.SelectedID = detail.Series.ID
		}
	}
	return screen
}

func (ui *calendarUI) loadCadence(c echo.Context, notice string) templates.CadenceBoard {
	board := ui.cadenceBoard(c, notice, nil)
	if ui.svc == nil {
		board.Notice = "Calendar is unavailable."
		board.CanSave = false
		return board
	}
	if board.ChannelID == "" {
		board.CanSave = false
		if board.Notice == "" {
			board.Notice = "Could not load the cadence rules."
		}
		return board
	}
	rules, err := ui.svc.Cadence(c.Request().Context(), board.ChannelID)
	if err != nil {
		board.CanSave = false
		if board.Notice == "" {
			board.Notice = publicErr(err, "Could not load the cadence rules.")
		}
		return board
	}
	return cadenceView(board.ChannelID, board.ChannelName, board.Date, board.SeriesID, board.Notice, draftsFromRules(rules))
}

func (ui *calendarUI) cadenceBoard(c echo.Context, notice string, rows []cadenceDraft) templates.CadenceBoard {
	anchor := parseAnchor(c.FormValue("date"))
	requested := strings.TrimSpace(c.FormValue("channel"))
	channelID, name := requested, ""
	if ui.svc != nil {
		if id, ch, _, err := ui.channelID(c.Request().Context(), requested); err == nil && id != "" {
			channelID, name = id, ch.Name
		}
	}
	return cadenceView(channelID, name, anchor.Format("2006-01-02"), postedSeriesID(c), notice, rows)
}

func (ui *calendarUI) channelID(ctx context.Context, requested string) (string, calendar.Channel, []calendar.Channel, error) {
	if ui.svc == nil {
		return "", calendar.Channel{}, nil, formError("Calendar is unavailable.")
	}
	var channels []calendar.Channel
	type channelLister interface {
		Channels(context.Context) ([]calendar.Channel, error)
	}
	if lister, ok := any(ui.svc).(channelLister); ok {
		if rows, err := lister.Channels(ctx); err == nil {
			channels = rows
		}
	}
	def, err := ui.svc.DefaultChannel(ctx)
	requested = strings.TrimSpace(requested)
	if requested == "" {
		if err != nil {
			return "", calendar.Channel{}, channels, err
		}
		requested = def.ID
	}
	if def.ID != "" && !channelHas(channels, def.ID) {
		channels = append(channels, def)
	}
	if requested != "" && !channelHas(channels, requested) {
		channels = append(channels, calendar.Channel{ID: requested, Name: "Channel"})
	}
	current := calendar.Channel{ID: requested, Name: "Channel"}
	for _, ch := range channels {
		if ch.ID == requested {
			current = ch
			break
		}
	}
	if current.Name == "" {
		current.Name = "Channel"
	}
	return requested, current, channels, nil
}

func (ui *calendarUI) backURL(c echo.Context, notice string) string {
	anchor := parseAnchor(c.FormValue("date"))
	channelID := strings.TrimSpace(c.FormValue("channel"))
	target := calendarHref(normView(c.FormValue("view")), anchor, channelID)
	if c.FormValue("surface") == "series" {
		target = "/calendar/series"
		q := url.Values{}
		q.Set("date", anchor.Format("2006-01-02"))
		if channelID != "" {
			q.Set("channel", channelID)
		}
		seriesID := strings.TrimSpace(c.FormValue("series_id"))
		if seriesID == "" {
			seriesID = strings.TrimSpace(c.FormValue("series"))
		}
		if seriesID != "" {
			q.Set("series", seriesID)
		}
		target += "?" + q.Encode()
	}
	if notice == "" {
		return target
	}
	if strings.Contains(target, "?") {
		return target + "&notice=" + url.QueryEscape(notice)
	}
	return target + "?notice=" + url.QueryEscape(notice)
}

func calendarShell(viewName string, anchor time.Time, channel calendar.Channel, channels []calendar.Channel) templates.CalendarScreen {
	return templates.CalendarScreen{
		View:        viewName,
		Date:        anchor.Format("2006-01-02"),
		DateLabel:   calendarLabel(viewName, anchor),
		ChannelID:   channel.ID,
		ChannelName: channel.Name,
		Channels:    channelChoices(channels),
		DayURL:      calendarHref("day", anchor, channel.ID),
		WeekURL:     calendarHref("week", anchor, channel.ID),
		MonthURL:    calendarHref("month", anchor, channel.ID),
		PrevURL:     calendarHref(viewName, shiftAnchor(viewName, anchor, -1), channel.ID),
		NextURL:     calendarHref(viewName, shiftAnchor(viewName, anchor, 1), channel.ID),
		TodayURL:    calendarHref(viewName, parseAnchor(""), channel.ID),
		SeriesURL:   seriesHref(channel.ID, anchor, ""),
		EventsInit:  calendarEventsInit(channel.ID),
	}
}

func buildDays(viewName string, anchor time.Time, channelID string, cal calendar.View, seriesByID map[string]calendar.Series, flags []calendar.Flag) []templates.CalendarDay {
	cells := gridDays(viewName, anchor)
	titles := duplicateTitles(cal.Items)
	resolved := resolvedNotes(flags)
	seriesByItem := map[string]string{}
	seriesByProject := map[string]string{}
	for _, occ := range cal.Occurrences {
		name := seriesName(seriesByID, occ.SeriesID)
		if occ.CalendarItemID != "" {
			seriesByItem[occ.CalendarItemID] = name
		}
		if occ.ProjectID != "" {
			seriesByProject[occ.ProjectID] = name
		}
	}
	perDay := map[string][]timedBlock{}
	for _, item := range cal.Items {
		at, err := parseChicago(item.PublishAt)
		if err != nil {
			continue
		}
		block := itemBlock(item, at, seriesByItem, seriesByProject, resolved, titles)
		perDay[dayKey(at)] = append(perDay[dayKey(at)], timedBlock{at: at, block: block})
	}
	occByID := map[string]calendar.Occurrence{}
	for _, occ := range cal.Occurrences {
		occByID[occ.ID] = occ
	}
	addGhost := func(at time.Time, block templates.CalendarBlock) {
		perDay[dayKey(at)] = append(perDay[dayKey(at)], timedBlock{at: at, block: block})
	}
	for _, occ := range cal.Occurrences {
		if !occurrenceOpen(occ.State) {
			continue
		}
		at, err := parseChicago(occ.ScheduledAt)
		if err != nil {
			continue
		}
		addGhost(at, occurrenceGhost(occ, at, seriesByID))
	}
	for _, slot := range cal.OpenSlots {
		if slot.OccurrenceID != "" {
			if _, ok := occByID[slot.OccurrenceID]; ok {
				continue
			}
		}
		// Generic cadence slots are empty hours on the time grid, not events.
		if slot.OccurrenceID == "" && slot.Kind != "series" {
			continue
		}
		at, err := parseChicago(slot.Start)
		if err != nil {
			continue
		}
		addGhost(at, slotGhost(slot, at, seriesByID, true))
	}
	kino := false
	for _, ev := range cal.AirEvents {
		if strings.Contains(strings.ToLower(ev.Show), "kino") {
			kino = true
			break
		}
	}
	hours := dayHours()
	todayKey := dayKey(time.Now())
	days := make([]templates.CalendarDay, 0, len(cells))
	for _, day := range cells {
		row := templates.CalendarDay{
			Key:     day.Format("2006-01-02"),
			Heading: dayHeading(viewName, day),
			Weekday: day.Format("Mon"),
			DayNum:  strconv.Itoa(day.Day()),
			Start:   compactTime(day),
			End:     compactTime(day.AddDate(0, 0, 1)),
			DayURL:  calendarHref("day", day, channelID),
			IsToday: dayKey(day) == todayKey,
		}
		if viewName == "month" && day.Month() != anchor.Month() {
			row.Blank = true
			days = append(days, row)
			continue
		}
		row.Clip = dayClip(day, kino, perDay[row.Key])
		row.Air = dayAirText(day, cal.AirEvents)
		blocks := append([]timedBlock(nil), perDay[row.Key]...)
		sort.Slice(blocks, func(i, j int) bool { return blocks[i].at.Before(blocks[j].at) })
		if viewName == "month" {
			const monthChips = 4
			if len(blocks) > monthChips {
				row.More = len(blocks) - monthChips
				blocks = blocks[:monthChips]
			}
			for _, block := range blocks {
				row.Blocks = append(row.Blocks, block.block)
			}
		} else {
			row.Hours = hourCells(day, hours, cal)
			row.Bands = airBands(day, cal.AirEvents)
			lanes := 3
			if viewName == "day" {
				lanes = 4
			}
			row.Blocks = placeCalendarBlocks(blocks, row.DayURL, lanes, viewName == "day")
		}
		days = append(days, row)
	}
	return days
}

func emptyDays(viewName string, anchor time.Time) []templates.CalendarDay {
	return buildDays(viewName, anchor, "", calendar.View{}, nil, nil)
}

func hourCells(day time.Time, hours []int, cal calendar.View) []templates.CalendarHour {
	out := make([]templates.CalendarHour, 0, len(hours))
	for _, hour := range hours {
		start := time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, day.Location())
		end := time.Date(day.Year(), day.Month(), day.Day(), hour+1, 0, 0, 0, day.Location())
		cell := templates.CalendarHour{
			Hour:  hour,
			Label: strings.ToLower(strings.ReplaceAll(start.Format("3 PM"), " ", "")),
			Start: compactTime(start),
			End:   compactTime(end),
			Style: fmt.Sprintf("top:%.4f%%;height:%.4f%%", float64(hour)/24*100, 100.0/24),
		}
		for _, ev := range cal.AirEvents {
			evStart, evEnd := airSpan(ev)
			if !evStart.IsZero() && overlaps(evStart, evEnd, start, end) {
				cell.Air = true
				break
			}
		}
		var reasons []string
		for _, lock := range cal.SlotLocks {
			lockStart, errStart := parseChicago(lock.Start)
			lockEnd, errEnd := parseChicago(lock.End)
			if errStart != nil || errEnd != nil || !overlaps(lockStart, lockEnd, start, end) {
				continue
			}
			reason := strings.TrimSpace(lock.Reason)
			if reason == "" {
				reason = "reserved"
			}
			reasons = append(reasons, reason)
		}
		cell.Lock = strings.Join(reasons, " · ")
		out = append(out, cell)
	}
	return out
}

// placeCalendarBlocks lays publish instants out as 45-minute blocks.
// A few overlaps sit side by side. A pile that would need more lanes than maxLanes
// is packed into short rows, and the week view links the rest to the day.
func placeCalendarBlocks(rows []timedBlock, dayURL string, maxLanes int, extend bool) []templates.CalendarBlock {
	if len(rows) == 0 {
		return nil
	}
	if maxLanes < 1 {
		maxLanes = 1
	}
	loc := chicagoLoc()
	items := make([]calPlace, 0, len(rows))
	for _, row := range rows {
		local := row.at.In(loc)
		start := local.Hour()*60 + local.Minute()
		if start < 0 {
			start = 0
		}
		if start > calDayMinutes-1 {
			start = calDayMinutes - 1
		}
		end := start + calVisualMinutes
		if end > calDayMinutes {
			end = calDayMinutes
		}
		if end-start < 20 {
			start = calDayMinutes - 20
			end = calDayMinutes
		}
		items = append(items, calPlace{block: row.block, start: start, end: end})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].start != items[j].start {
			return items[i].start < items[j].start
		}
		return items[i].block.Title < items[j].block.Title
	})
	laneEnds := []int{}
	for i := range items {
		lane := -1
		for n, end := range laneEnds {
			if end <= items[i].start {
				lane = n
				laneEnds[n] = items[i].end
				break
			}
		}
		if lane < 0 {
			lane = len(laneEnds)
			laneEnds = append(laneEnds, items[i].end)
		}
		items[i].lane = lane
	}
	var out []templates.CalendarBlock
	cluster := []int{}
	clusterEnd := -1
	flush := func() {
		if len(cluster) == 0 {
			return
		}
		maxLane := 0
		group := make([]calPlace, 0, len(cluster))
		for _, idx := range cluster {
			if items[idx].lane > maxLane {
				maxLane = items[idx].lane
			}
			group = append(group, items[idx])
		}
		cols := maxLane + 1
		if cols <= maxLanes {
			for _, item := range group {
				item.block.Style = calBoxStyle(item.start, item.end, item.lane, cols)
				out = append(out, item.block)
			}
		} else {
			out = append(out, packCalendarCluster(group, dayURL, maxLanes, extend)...)
		}
		cluster = cluster[:0]
	}
	for i := range items {
		if len(cluster) > 0 && items[i].start >= clusterEnd {
			flush()
			clusterEnd = -1
		}
		cluster = append(cluster, i)
		if items[i].end > clusterEnd {
			clusterEnd = items[i].end
		}
	}
	flush()
	return out
}

type calPlace struct {
	block templates.CalendarBlock
	start int
	end   int
	lane  int
}

func packCalendarCluster(items []calPlace, dayURL string, maxLanes int, extend bool) []templates.CalendarBlock {
	spanStart := items[0].start
	spanEnd := items[0].end
	for _, item := range items[1:] {
		if item.start < spanStart {
			spanStart = item.start
		}
		if item.end > spanEnd {
			spanEnd = item.end
		}
	}
	rowsAvail := (spanEnd - spanStart) / calPackRow
	if rowsAvail < 1 {
		rowsAvail = 1
	}
	if extend {
		rowsAvail = (len(items) + maxLanes - 1) / maxLanes
	}
	capacity := rowsAvail * maxLanes
	show := len(items)
	hidden := 0
	if show > capacity {
		show = capacity - 1
		if show < 1 {
			show = 1
		}
		hidden = len(items) - show
	}
	out := make([]templates.CalendarBlock, 0, show+1)
	for i := 0; i < show; i++ {
		item := items[i]
		top := spanStart + (i/maxLanes)*calPackRow
		item.block.Style = calBoxStyle(top, top+calPackHeight, i%maxLanes, maxLanes)
		out = append(out, item.block)
	}
	if hidden > 0 {
		top := spanStart + (show/maxLanes)*calPackRow
		label := fmt.Sprintf("%d more", hidden)
		if hidden == 1 {
			label = "1 more"
		}
		out = append(out, templates.CalendarBlock{
			Title:    label,
			MoreHref: dayURL,
			Style:    calBoxStyle(top, top+calPackHeight, show%maxLanes, maxLanes),
		})
	}
	return out
}

func calBoxStyle(start, end, lane, cols int) string {
	if cols < 1 {
		cols = 1
	}
	if end <= start {
		end = start + calPackHeight
	}
	if end > calDayMinutes {
		end = calDayMinutes
	}
	if start > calDayMinutes-calPackHeight {
		start = calDayMinutes - calPackHeight
	}
	width := 100.0 / float64(cols)
	left := float64(lane) * width
	if width > 2 {
		left += 0.4
		width -= 0.8
	}
	top := float64(start) / float64(calDayMinutes) * 100
	height := float64(end-start) / float64(calDayMinutes) * 100
	return fmt.Sprintf("top:%.4f%%;height:%.4f%%;left:%.4f%%;width:%.4f%%", top, height, left, width)
}

func airBands(day time.Time, events []calendar.AirEvent) []templates.CalendarBand {
	loc := day.Location()
	dayStart := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	dayEnd := dayStart.AddDate(0, 0, 1)
	var bands []templates.CalendarBand
	seen := map[string]bool{}
	for _, ev := range events {
		evStart, evEnd := airSpan(ev)
		if evStart.IsZero() || !overlaps(evStart, evEnd, dayStart, dayEnd) {
			continue
		}
		segStart := evStart.In(loc)
		if segStart.Before(dayStart) {
			segStart = dayStart
		}
		segEnd := evEnd.In(loc)
		if segEnd.After(dayEnd) {
			segEnd = dayEnd
		}
		startMin := int(segStart.Sub(dayStart).Minutes())
		endMin := int(segEnd.Sub(dayStart).Minutes())
		if endMin <= startMin {
			continue
		}
		label := ev.Show
		if label == "" {
			label = "Air"
		}
		key := fmt.Sprintf("%d-%d-%s", startMin, endMin, label)
		if seen[key] {
			continue
		}
		seen[key] = true
		top := float64(startMin) / float64(calDayMinutes) * 100
		height := float64(endMin-startMin) / float64(calDayMinutes) * 100
		bands = append(bands, templates.CalendarBand{
			Label: label,
			Style: fmt.Sprintf("top:%.4f%%;height:%.4f%%", top, height),
		})
	}
	return bands
}

const (
	calDayMinutes    = 24 * 60
	calVisualMinutes = 45
	calPackRow       = 22
	calPackHeight    = 20
)

func dayHours() []int {
	hours := make([]int, 24)
	for hour := range hours {
		hours[hour] = hour
	}
	return hours
}

func itemBlock(item calendar.Item, at time.Time, seriesByItem, seriesByProject map[string]string, resolved map[string]string, titles map[string]string) templates.CalendarBlock {
	publishLocked := item.Status == "published" || item.Status == "scheduled" || item.YouTubeVideoID != ""
	effective := publishLocked || item.HumanLocked || (item.Locked && item.Status != "failed")
	draggable := item.Status == "planned" && !effective
	version := strconv.FormatInt(int64(item.Version), 10)
	block := templates.CalendarBlock{
		ID:             item.ID,
		FormID:         safeID(item.ID),
		Title:          item.Title,
		Kind:           kindLabel(item.Kind),
		Show:           item.Show,
		Status:         item.Status,
		When:           at.In(chicagoLoc()).Format("3:04 PM"),
		Thumbnail:      item.ThumbnailURL,
		Series:         firstText(seriesByItem[item.ID], seriesByProject[item.ProjectID]),
		ProjectID:      item.ProjectID,
		ItemID:         item.ID,
		Version:        version,
		DraggableAttr:  "false",
		Planned:        item.Status == "planned",
		Draggable:      draggable,
		Locked:         effective && item.Status != "failed",
		HumanLocked:    item.HumanLocked,
		MovedByHenry:   movedByHenry(item.LastMovedBy),
		OpenFlag:       item.OpenFlagID != "",
		CanMutate:      item.Status == "planned" && item.YouTubeVideoID == "",
		Comments:       item.OpenFeedbackCount,
		ResolvedFlag:   resolved[item.ID],
		PublishError:   item.PublishError,
		PublishBlocked: item.PublishBlocked,
	}
	if item.LockReason != "" {
		block.LockReason = " · " + item.LockReason
	}
	if draggable {
		block.DraggableAttr = "true"
		block.DragStart = templates.CalendarDragStart("item:" + item.ID + ":" + version)
	}
	block.DuplicateHref, block.DuplicateLabel, block.DuplicateClass = duplicateLink(item.FootageOverlap, item.DuplicateOf, titles)
	block.ParentTitle = item.ParentTitle
	block.RelatedStudioHref = item.RelatedStudioHref
	if block.Title == "" {
		block.Title = "Untitled"
	}
	if block.FormID == "" {
		block.FormID = "item-" + compactTime(at)
	}
	return block
}

func occurrenceGhost(occ calendar.Occurrence, at time.Time, seriesByID map[string]calendar.Series) templates.CalendarBlock {
	series := seriesByID[occ.SeriesID]
	name := series.Name
	if name == "" {
		name = "series"
	}
	return templates.CalendarBlock{
		FormID:        "ghost-" + safeID(occ.ID),
		Title:         "Need: " + name,
		Kind:          kindLabel(series.Format),
		Series:        name,
		When:          at.In(chicagoLoc()).Format("3:04 PM"),
		OccurrenceID:  occ.ID,
		PublishAt:     localInput(at),
		Version:       strconv.FormatInt(int64(occ.Version), 10),
		DraggableAttr: "false",
		Ghost:         true,
		Urgent:        needUrgent(at, series.LeadTimeH),
		FillAction:    "/calendar/occurrence/fill",
	}
}

func slotGhost(slot calendar.OpenSlot, at time.Time, seriesByID map[string]calendar.Series, need bool) templates.CalendarBlock {
	block := templates.CalendarBlock{
		FormID:        "ghost-" + compactTime(at) + "-" + safeID(slot.Kind),
		Title:         "Open slot",
		Kind:          kindLabel(slot.Kind),
		When:          at.In(chicagoLoc()).Format("3:04 PM"),
		PublishAt:     localInput(at),
		Hint:          slot.PriorityHint,
		DraggableAttr: "false",
		Ghost:         true,
	}
	if need {
		name := seriesName(seriesByID, slot.SeriesID)
		block.Title = "Need: " + name
		block.Series = name
		block.OccurrenceID = slot.OccurrenceID
		block.FillAction = "/calendar/occurrence/fill"
		block.FormID = "ghost-" + safeID(firstText(slot.OccurrenceID, compactTime(at)+slot.Kind))
		lead := 24
		if series, ok := seriesByID[slot.SeriesID]; ok && series.LeadTimeH > 0 {
			lead = series.LeadTimeH
		}
		block.Urgent = needUrgent(at, lead)
		if series, ok := seriesByID[slot.SeriesID]; ok {
			block.Kind = kindLabel(firstText(series.Format, slot.Kind))
		}
	}
	return block
}

func duplicateTitles(items []calendar.Item) map[string]string {
	out := map[string]string{}
	for _, item := range items {
		if item.ProjectID == "" || strings.TrimSpace(item.Title) == "" {
			continue
		}
		out[strings.ToLower(item.ProjectID)] = item.Title
	}
	return out
}

func duplicateLink(hit *calendar.FootageOverlap, duplicateID string, titles map[string]string) (href, label, class string) {
	if hit != nil && hit.ProjectID != "" {
		label, kind := calendar.OverlapLink(*hit, titles[strings.ToLower(hit.ProjectID)])
		class = "text-xs text-amber-300 underline"
		if kind == "block" {
			class = "text-xs text-red-500 underline"
		}
		return "/stitch/" + hit.ProjectID, label, class
	}
	duplicateID = strings.TrimSpace(duplicateID)
	if duplicateID == "" {
		return "", "", ""
	}
	return "/stitch/" + duplicateID, calendar.DuplicateLabelWithoutDuration(titles[strings.ToLower(duplicateID)]), "text-xs text-red-500 underline"
}

func queueRows(projects []calendar.Unscheduled, items []calendar.Item) []templates.CalendarQueueItem {
	titles := duplicateTitles(items)
	rows := make([]templates.CalendarQueueItem, 0, len(projects))
	for _, project := range projects {
		show := ""
		if project.Show != "" {
			show = " · " + project.Show
		}
		row := templates.CalendarQueueItem{
			ProjectID: project.ProjectID,
			Title:     project.Title,
			Kind:      kindLabel(project.Kind),
			Show:      show,
			Duration:  durationLabel(project.DurationS),
			DragStart: templates.CalendarDragStart("project:" + project.ProjectID),
		}
		if row.Title == "" {
			row.Title = "Untitled"
		}
		row.DuplicateHref, row.DuplicateLabel, row.DuplicateClass = duplicateLink(project.FootageOverlap, project.DuplicateOf, titles)
		row.ParentTitle = project.ParentTitle
		rows = append(rows, row)
	}
	return rows
}

func needRows(needs []calendar.Need, channelID string) []templates.CalendarNeed {
	rows := make([]templates.CalendarNeed, 0, len(needs))
	for _, need := range needs {
		summary := need.Summary
		if summary == "" {
			summary = fmt.Sprintf("%s needs %d", need.Name, need.OpenCount)
		}
		rows = append(rows, templates.CalendarNeed{Summary: summary, Href: seriesHref(channelID, time.Time{}, need.SeriesID)})
	}
	return rows
}

func feedbackThreads(rows []calendar.Feedback) []templates.CalendarThread {
	children := map[string][]calendar.Feedback{}
	var roots []calendar.Feedback
	for _, row := range rows {
		if row.ParentID != "" {
			children[row.ParentID] = append(children[row.ParentID], row)
			continue
		}
		roots = append(roots, row)
	}
	if len(roots) == 0 {
		roots = rows
	}
	out := make([]templates.CalendarThread, 0, len(roots))
	for _, row := range roots {
		replies := row.Replies
		if len(replies) == 0 {
			replies = children[row.ID]
		}
		thread := templates.CalendarThread{
			ID:         row.ID,
			TargetType: row.TargetType,
			TargetRef:  row.TargetRef,
			Target:     strings.TrimSpace(row.TargetType + " " + row.TargetRef),
			Author:     row.Author,
			Body:       row.Body,
			When:       shortStamp(row.CreatedAt),
			Status:     row.Status,
		}
		for _, reply := range replies {
			thread.Replies = append(thread.Replies, templates.CalendarReply{Author: reply.Author, Body: reply.Body, When: shortStamp(reply.CreatedAt)})
		}
		out = append(out, thread)
	}
	return out
}

func flagRows(flags []calendar.Flag) []templates.CalendarFlagRow {
	rows := make([]templates.CalendarFlagRow, 0, len(flags))
	for _, flag := range flags {
		title := flag.ItemTitle
		if title == "" {
			title = "Flag"
		}
		who := strings.TrimSpace(flag.CreatedBy)
		if flag.ClaimedBy != "" {
			if who != "" {
				who += " · "
			}
			who += flag.ClaimedBy
		}
		window := strings.TrimSpace(shortStamp(flag.TargetFrom) + " – " + shortStamp(flag.TargetTo))
		window = strings.Trim(window, " –")
		if flag.TargetFrom == "" && flag.TargetTo == "" {
			window = ""
		}
		rows = append(rows, templates.CalendarFlagRow{
			ID:     flag.ID,
			Title:  title,
			When:   shortStamp(flag.PublishAt),
			Reason: flag.Reason,
			Window: window,
			Status: flag.Status,
			Who:    who,
			Note:   flag.ResolutionNote,
		})
	}
	return rows
}

func resolvedNotes(flags []calendar.Flag) map[string]string {
	out := map[string]string{}
	for _, flag := range flags {
		if flag.Status != "resolved" || flag.CalendarItemID == "" || flag.ResolutionNote == "" {
			continue
		}
		out[flag.CalendarItemID] = flag.ResolutionNote
	}
	return out
}

func activityRow(entry calendar.ActivityEntry) templates.CalendarActivityRow {
	return templates.CalendarActivityRow{
		When:   shortStamp(entry.TS),
		Actor:  entry.Actor,
		Kind:   actorKind(entry.Actor),
		Action: entry.Action,
		Target: strings.TrimSpace(entry.TargetType + " " + entry.TargetRef),
		Note:   entry.Note,
		Before: jsonText(entry.Before),
		After:  jsonText(entry.After),
	}
}

func seriesRow(row calendar.Series) templates.SeriesRow {
	endType, endRef := endParts(row.EndScreen)
	tags := strings.Join(row.Templates.Tags, ", ")
	return templates.SeriesRow{
		ID:                  row.ID,
		Name:                row.Name,
		Status:              row.Status,
		Format:              row.Format,
		Source:              row.Source,
		RRule:               row.RRULE,
		TitleTemplate:       row.Templates.Title,
		DescriptionTemplate: row.Templates.Description,
		Preview:             seriesPreview(row.Templates.Title),
		Playlist:            row.Templates.PlaylistID,
		Tags:                tags,
		Thumb:               row.ThumbnailStyle,
		EndType:             endType,
		EndRef:              endRef,
		Lead:                row.LeadTimeH,
		Version:             strconv.FormatInt(int64(row.Version), 10),
		Locked:              row.HumanLocked,
		Next:                shortStamp(row.NextOccurrenceAt),
		OpenCount:           openCount(row.OpenCount7d),
		Censor:              row.Censor,
	}
}

func seriesOccurrence(occ calendar.Occurrence) templates.SeriesOccurrence {
	when := occ.ScheduledAt
	local := ""
	if ts, err := parseChicago(occ.ScheduledAt); err == nil {
		when = ts.In(chicagoLoc()).Format("Mon Jan 2, 3:04 PM")
		local = localInput(ts)
	}
	return templates.SeriesOccurrence{
		ID:         occ.ID,
		When:       when,
		State:      occ.State,
		ProjectID:  occ.ProjectID,
		ItemID:     occ.CalendarItemID,
		Version:    strconv.FormatInt(int64(occ.Version), 10),
		Local:      local,
		Pinned:     occ.HumanPinned,
		Locked:     occ.HumanLocked,
		Overridden: occ.Overridden,
	}
}

type seriesForm struct {
	name, rrule, format, source, title, desc, playlist, thumb string
	filter                                                    map[string]any
	tags                                                      []string
	end                                                       map[string]any
	lead                                                      int
	censor                                                    bool
}

func (form seriesForm) patch() map[string]any {
	patch := map[string]any{
		"name":        form.name,
		"rrule":       form.rrule,
		"format":      form.format,
		"source":      form.source,
		"templates":   map[string]any{"title": form.title, "description": form.desc, "playlist_id": form.playlist, "tags": form.tags},
		"lead_time_h": form.lead,
		"censor":      form.censor,
	}
	if form.thumb != "" {
		patch["thumbnail_style"] = form.thumb
	}
	if len(form.filter) > 0 {
		patch["filter"] = form.filter
	}
	if len(form.end) > 0 {
		patch["end_screen"] = form.end
	}
	return patch
}

func readSeriesForm(c echo.Context) (seriesForm, error) {
	form := seriesForm{
		name:     strings.TrimSpace(c.FormValue("name")),
		format:   strings.TrimSpace(c.FormValue("format")),
		source:   strings.TrimSpace(c.FormValue("source")),
		title:    strings.TrimSpace(c.FormValue("title_template")),
		desc:     strings.TrimSpace(c.FormValue("description_template")),
		playlist: strings.TrimSpace(c.FormValue("playlist_id")),
		thumb:    strings.TrimSpace(c.FormValue("thumbnail_style")),
		censor:   formBool(c, "censor"),
		lead:     24,
		filter:   map[string]any{},
	}
	if form.name == "" {
		return form, formError("Name is required.")
	}
	if form.title == "" || form.desc == "" {
		return form, formError("Title template and description template are required.")
	}
	if form.format != "long" {
		form.format = "short"
	}
	if form.source != "timeline" {
		form.source = "approved_projects"
	}
	if raw := strings.TrimSpace(c.FormValue("lead_time_h")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return form, formError("Lead hours must be a positive number.")
		}
		form.lead = n
	}
	form.rrule = buildRRULE(c, parseAnchor(c.FormValue("date")))
	if strings.TrimSpace(form.rrule) == "" {
		return form, formError("A repeat rule is required.")
	}
	form.tags = splitList(c.FormValue("tags"))
	if show := strings.TrimSpace(c.FormValue("show")); show != "" {
		if looksUUID(show) {
			form.filter["show_ids"] = []string{show}
		} else {
			form.filter["show"] = show
		}
	}
	if topic := strings.TrimSpace(c.FormValue("topic")); topic != "" {
		form.filter["topic_ids"] = splitList(topic)
	}
	if person := strings.TrimSpace(c.FormValue("person")); person != "" {
		form.filter["person_ids"] = splitList(person)
	}
	if n, ok := formInt(c, "min_duration_s"); ok {
		form.filter["min_duration_s"] = n
	}
	if n, ok := formInt(c, "max_duration_s"); ok {
		form.filter["max_duration_s"] = n
	}
	if v := strings.TrimSpace(c.FormValue("window_start")); v != "" {
		form.filter["window_start"] = v
	}
	if v := strings.TrimSpace(c.FormValue("window_end")); v != "" {
		form.filter["window_end"] = v
	}
	if n, ok := formInt(c, "interval_min"); ok && n > 0 {
		form.filter["interval_min"] = n
	}
	if endType := strings.TrimSpace(c.FormValue("end_type")); endType != "" {
		form.end = map[string]any{"type": endType}
		if ref := strings.TrimSpace(c.FormValue("end_ref")); ref != "" {
			form.end["ref"] = ref
		}
	}
	return form, nil
}

func buildRRULE(c echo.Context, anchor time.Time) string {
	if raw := strings.TrimSpace(c.FormValue("rrule")); raw != "" {
		return raw
	}
	freq := strings.ToUpper(strings.TrimSpace(c.FormValue("freq")))
	if freq != "DAILY" {
		freq = "WEEKLY"
	}
	hour, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("hour")))
	minute, _ := strconv.Atoi(strings.TrimSpace(c.FormValue("minute")))
	if hour < 0 || hour > 23 {
		hour = 8
	}
	if minute < 0 || minute > 59 {
		minute = 0
	}
	interval := 1
	if n, err := strconv.Atoi(strings.TrimSpace(c.FormValue("interval"))); err == nil && n > 0 {
		interval = n
	}
	loc := chicagoLoc()
	start := time.Date(anchor.In(loc).Year(), anchor.In(loc).Month(), anchor.In(loc).Day(), hour, minute, 0, 0, loc)
	rule := fmt.Sprintf("DTSTART;TZID=America/Chicago:%s\nRRULE:FREQ=%s;INTERVAL=%d;BYHOUR=%d;BYMINUTE=%d", start.Format("20060102T150405"), freq, interval, hour, minute)
	if freq == "WEEKLY" {
		days := c.Request().Form["day"]
		if len(days) > 0 {
			rule += ";BYDAY=" + strings.Join(days, ",")
		}
	}
	if until := strings.TrimSpace(c.FormValue("until")); until != "" {
		if t, err := time.Parse("2006-01-02", until); err == nil {
			rule += ";UNTIL=" + t.Format("20060102") + "T235959Z"
		}
	}
	return rule
}

func dayClip(day time.Time, kino bool, blocks []timedBlock) bool {
	priority := false
	for _, block := range blocks {
		if block.block.Hint == "kino_priority" {
			priority = true
			break
		}
	}
	clipWeekday := false
	switch day.Weekday() {
	case time.Tuesday, time.Thursday, time.Saturday, time.Sunday:
		clipWeekday = true
	}
	return (clipWeekday && kino) || priority
}

func dayAirText(day time.Time, events []calendar.AirEvent) string {
	start := day
	end := day.AddDate(0, 0, 1)
	var labels []string
	seen := map[string]bool{}
	for _, ev := range events {
		evStart, evEnd := airSpan(ev)
		if evStart.IsZero() || !overlaps(evStart, evEnd, start, end) {
			continue
		}
		label := ev.Show
		if label == "" {
			label = "Air"
		}
		label += " " + evStart.In(chicagoLoc()).Format("3:04 PM") + "–" + evEnd.In(chicagoLoc()).Format("3:04 PM")
		if seen[label] {
			continue
		}
		seen[label] = true
		labels = append(labels, label)
	}
	return strings.Join(labels, " · ")
}

func gridDays(viewName string, anchor time.Time) []time.Time {
	loc := chicagoLoc()
	anchor = time.Date(anchor.In(loc).Year(), anchor.In(loc).Month(), anchor.In(loc).Day(), 0, 0, 0, 0, loc)
	switch viewName {
	case "day":
		return []time.Time{anchor}
	case "month":
		first := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, loc)
		lead := (int(first.Weekday()) + 6) % 7
		start := first.AddDate(0, 0, -lead)
		last := first.AddDate(0, 1, -1)
		trail := (7 - int(last.Weekday())) % 7
		return eachDay(start, last.AddDate(0, 0, trail+1))
	default:
		start := weekStart(anchor)
		return eachDay(start, start.AddDate(0, 0, 7))
	}
}

func eachDay(from, to time.Time) []time.Time {
	var days []time.Time
	for day := from; day.Before(to); day = day.AddDate(0, 0, 1) {
		days = append(days, day)
	}
	return days
}

func calendarSpan(viewName string, anchor time.Time) (time.Time, time.Time) {
	loc := chicagoLoc()
	anchor = time.Date(anchor.In(loc).Year(), anchor.In(loc).Month(), anchor.In(loc).Day(), 0, 0, 0, 0, loc)
	switch viewName {
	case "day":
		return anchor, anchor.AddDate(0, 0, 1)
	case "month":
		first := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, loc)
		return first, first.AddDate(0, 1, 0)
	default:
		start := weekStart(anchor)
		return start, start.AddDate(0, 0, 7)
	}
}

func calendarLabel(viewName string, anchor time.Time) string {
	loc := chicagoLoc()
	anchor = anchor.In(loc)
	switch viewName {
	case "day":
		return anchor.Format("Monday, January 2")
	case "month":
		return anchor.Format("January 2006")
	default:
		// The week title is the month of Thursday, so a week that crosses months
		// takes the month that owns most of its days.
		return weekStart(anchor).AddDate(0, 0, 3).Format("January 2006")
	}
}

func dayHeading(viewName string, day time.Time) string {
	switch viewName {
	case "month":
		return day.Format("2")
	case "day":
		return day.Format("Monday, Jan 2")
	default:
		return day.Format("Mon 2")
	}
}

func shiftAnchor(viewName string, anchor time.Time, dir int) time.Time {
	loc := chicagoLoc()
	anchor = anchor.In(loc)
	switch viewName {
	case "day":
		return anchor.AddDate(0, 0, dir)
	case "month":
		first := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, loc)
		return first.AddDate(0, dir, 0)
	default:
		return anchor.AddDate(0, 0, 7*dir)
	}
}

func weekStart(day time.Time) time.Time {
	loc := chicagoLoc()
	day = time.Date(day.In(loc).Year(), day.In(loc).Month(), day.In(loc).Day(), 0, 0, 0, 0, loc)
	return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
}

func parseAnchor(raw string) time.Time {
	loc := chicagoLoc()
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return today
	}
	parsed, err := time.ParseInLocation("2006-01-02", raw, loc)
	if err != nil {
		return today
	}
	return parsed
}

func calendarHref(viewName string, anchor time.Time, channelID string) string {
	q := url.Values{}
	q.Set("view", normView(viewName))
	q.Set("date", anchor.Format("2006-01-02"))
	if channelID != "" {
		q.Set("channel", channelID)
	}
	return "/calendar?" + q.Encode()
}

func seriesHref(channelID string, anchor time.Time, seriesID string) string {
	q := url.Values{}
	if !anchor.IsZero() {
		q.Set("date", anchor.In(chicagoLoc()).Format("2006-01-02"))
	}
	if channelID != "" {
		q.Set("channel", channelID)
	}
	if seriesID != "" {
		q.Set("series", seriesID)
	}
	if len(q) == 0 {
		return "/calendar/series"
	}
	return "/calendar/series?" + q.Encode()
}

func calendarEventsInit(channelID string) string {
	q := url.Values{}
	if channelID != "" {
		q.Set("channel", channelID)
	}
	target := "/api/calendar/events"
	if encoded := q.Encode(); encoded != "" {
		target += "?" + encoded
	}
	return "@get('" + target + "', {openWhenHidden:false, retry:'always', filterSignals:{exclude:/.*/}})"
}

func channelChoices(channels []calendar.Channel) []templates.CalendarChoice {
	out := make([]templates.CalendarChoice, 0, len(channels))
	for _, channel := range channels {
		name := channel.Name
		if name == "" {
			name = "Channel"
		}
		out = append(out, templates.CalendarChoice{ID: channel.ID, Name: name})
	}
	return out
}

func channelHas(channels []calendar.Channel, id string) bool {
	for _, channel := range channels {
		if channel.ID == id {
			return true
		}
	}
	return false
}

func quotaText(q calendar.Quota) string {
	if q.LimitHitAt != nil && strings.TrimSpace(*q.LimitHitAt) != "" {
		return fmt.Sprintf("Uploads today: %d · Limit hit %s · Resets ~%s CT.", q.UploadsToday, clockText(*q.LimitHitAt), clockText(q.ResetsAt))
	}
	text := fmt.Sprintf("Uploads today: %d", q.UploadsToday)
	if !q.CanUpload {
		return text + " · Upload paused"
	}
	return text
}

func clockText(raw string) string {
	ts, err := parseChicago(raw)
	if err != nil {
		return strings.TrimSpace(raw)
	}
	return ts.In(chicagoLoc()).Format("3:04 PM")
}

func shortStamp(raw string) string {
	ts, err := parseChicago(raw)
	if err != nil {
		return strings.TrimSpace(raw)
	}
	return ts.In(chicagoLoc()).Format("Jan 2, 3:04 PM")
}

func airSpan(ev calendar.AirEvent) (time.Time, time.Time) {
	start, err := parseChicago(ev.Start)
	if err != nil {
		return time.Time{}, time.Time{}
	}
	endRaw := ev.EndLatest
	if strings.TrimSpace(endRaw) == "" {
		endRaw = ev.EndEarliest
	}
	end, err := parseChicago(endRaw)
	if err != nil || !end.After(start) {
		end = start.Add(4 * time.Hour)
	}
	return start, end
}

func overlaps(a0, a1, b0, b1 time.Time) bool {
	return a0.Before(b1) && b0.Before(a1)
}

func needUrgent(at time.Time, leadH int) bool {
	if leadH <= 0 {
		leadH = 24
	}
	return !at.After(time.Now().Add(time.Duration(leadH) * time.Hour))
}

func occurrenceOpen(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "open":
		return true
	default:
		return false
	}
}

func seriesName(seriesByID map[string]calendar.Series, id string) string {
	if row, ok := seriesByID[id]; ok && row.Name != "" {
		return row.Name
	}
	if id == "" {
		return "series"
	}
	return "series"
}

func movedByHenry(raw string) bool {
	raw = strings.ToLower(strings.TrimSpace(raw))
	return raw == "human" || raw == "henry" || strings.Contains(raw, "henry")
}

func actorKind(actor string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(actor)), "agent:") {
		return "agent"
	}
	return "human"
}

func kindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "short":
		return "Short"
	case "long":
		return "Long"
	case "":
		return "Slot"
	default:
		return kind
	}
}

func durationLabel(seconds float64) string {
	if seconds <= 0 {
		return ""
	}
	if seconds < 60 {
		return fmt.Sprintf(" · %ds", int(seconds+0.5))
	}
	return fmt.Sprintf(" · %dm", int(seconds/60+0.5))
}

func openCount(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func seriesPreview(title string) string {
	if strings.TrimSpace(title) == "" {
		return ""
	}
	return strings.NewReplacer(
		"{show}", "Kino Casino",
		"{date}", "Nov 3",
		"{people}", "PPP",
		"{topic}", "Quartering",
		"{episode}", "12",
		"{n}", "3",
	).Replace(title)
}

func endParts(raw map[string]any) (string, string) {
	if raw == nil {
		return "", ""
	}
	kind, _ := raw["type"].(string)
	ref, _ := raw["ref"].(string)
	return kind, ref
}

func jsonText(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	text := string(b)
	if text == "null" || text == "{}" || text == "[]" {
		return ""
	}
	return text
}

func activityKey(row calendar.ActivityEntry) string {
	return row.TS + "|" + row.Actor + "|" + row.Action + "|" + row.TargetType + "|" + row.TargetRef + "|" + row.Note
}

func normView(viewName string) string {
	switch viewName {
	case "day", "month":
		return viewName
	default:
		return "week"
	}
}

type cadenceDraft struct {
	ID, Kind, Start, End, Interval, IntervalMax, Fixed string
	Days                                               []int
	Enabled                                            bool
}

func postedSeriesID(c echo.Context) string {
	seriesID := strings.TrimSpace(c.FormValue("series_id"))
	if seriesID == "" {
		seriesID = strings.TrimSpace(c.FormValue("series"))
	}
	return seriesID
}

func cadencePageURL(c echo.Context, notice string) string {
	target := seriesHref(strings.TrimSpace(c.FormValue("channel")), parseAnchor(c.FormValue("date")), postedSeriesID(c))
	if notice != "" {
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + "notice=" + url.QueryEscape(notice)
	}
	return target + "#cadence-rules"
}

func cadenceView(channelID, channelName, date, seriesID, notice string, rows []cadenceDraft) templates.CadenceBoard {
	rules := make([]templates.CadenceRuleRow, len(rows))
	for i, row := range rows {
		rules[i] = templates.CadenceRuleRow{
			Index:       strconv.Itoa(i),
			ID:          row.ID,
			Kind:        row.Kind,
			Start:       displayClock(row.Start),
			End:         displayClock(row.End),
			Interval:    row.Interval,
			IntervalMax: row.IntervalMax,
			Fixed:       row.Fixed,
			Days:        append([]int(nil), row.Days...),
			Enabled:     row.Enabled,
		}
	}
	return templates.CadenceBoard{
		Notice:      notice,
		ChannelID:   channelID,
		ChannelName: channelName,
		Date:        date,
		SeriesID:    seriesID,
		Rules:       rules,
		CanSave:     true,
	}
}

func draftsFromRules(rules []calendar.CadenceRule) []cadenceDraft {
	rows := make([]cadenceDraft, 0, len(rules))
	for _, rule := range rules {
		enabled := true
		if rule.Enabled != nil {
			enabled = *rule.Enabled
		}
		interval, max := "", ""
		if rule.IntervalMin > 0 {
			interval = strconv.Itoa(rule.IntervalMin)
		}
		if rule.IntervalMaxMin > 0 {
			max = strconv.Itoa(rule.IntervalMaxMin)
		}
		rows = append(rows, cadenceDraft{
			ID:          rule.ID,
			Kind:        rule.Kind,
			Start:       displayClock(rule.StartTime),
			End:         displayClock(rule.EndTime),
			Interval:    interval,
			IntervalMax: max,
			Fixed:       joinClocks(rule.FixedTimes),
			Days:        sortedDays(rule.DaysOfWeek),
			Enabled:     enabled,
		})
	}
	return rows
}

func readCadenceDrafts(c echo.Context) ([]cadenceDraft, error) {
	if err := c.Request().ParseForm(); err != nil {
		return nil, formError("Could not read the cadence form.")
	}
	var rows []cadenceDraft
	for i := 0; ; i++ {
		key := strconv.Itoa(i)
		vals, ok := c.Request().PostForm["rule_kind_"+key]
		if !ok {
			break
		}
		kind := ""
		if len(vals) > 0 {
			kind = strings.TrimSpace(vals[len(vals)-1])
		}
		if kind == "" {
			return rows, formError("Cadence form is incomplete.")
		}
		row, err := readCadenceDraft(c, key, kind)
		if err != nil {
			return rows, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func readCadenceDraft(c echo.Context, key, kind string) (cadenceDraft, error) {
	days, err := readCadenceDays(c, "rule_day_"+key)
	if err != nil {
		return cadenceDraft{}, err
	}
	enabled := true
	if vals, ok := c.Request().PostForm["rule_enabled_"+key]; ok && len(vals) > 0 {
		enabled = cadenceChecked(vals[len(vals)-1])
	}
	return cadenceDraft{
		ID:          strings.TrimSpace(formLast(c, "rule_id_"+key)),
		Kind:        kind,
		Start:       strings.TrimSpace(formLast(c, "rule_start_"+key)),
		End:         strings.TrimSpace(formLast(c, "rule_end_"+key)),
		Interval:    strings.TrimSpace(formLast(c, "rule_interval_"+key)),
		IntervalMax: strings.TrimSpace(formLast(c, "rule_interval_max_"+key)),
		Fixed:       strings.TrimSpace(formLast(c, "rule_fixed_"+key)),
		Days:        days,
		Enabled:     enabled,
	}, nil
}

func readCadenceDays(c echo.Context, name string) ([]int, error) {
	seen := map[int]bool{}
	var days []int
	for _, raw := range c.Request().PostForm[name] {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 7 {
			return nil, formError("Days are Monday through Sunday.")
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		days = append(days, n)
	}
	sort.Ints(days)
	return days, nil
}

func formLast(c echo.Context, name string) string {
	if c.Request().PostForm == nil {
		_ = c.Request().ParseForm()
	}
	vals := c.Request().PostForm[name]
	if len(vals) == 0 {
		return ""
	}
	return strings.TrimSpace(vals[len(vals)-1])
}

func cadenceChecked(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

func applyCadenceOp(op string, rows []cadenceDraft) ([]cadenceDraft, string, error) {
	switch op {
	case "save":
		return rows, "save", nil
	case "add-short":
		return append(rows, shortCadenceDraft()), "edit", nil
	case "add-long":
		return append(rows, longCadenceDraft()), "edit", nil
	}
	if !strings.HasPrefix(op, "remove:") {
		return rows, "", formError("Choose save, add, or remove.")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(op, "remove:"))
	if err != nil || n < 0 || n >= len(rows) {
		return rows, "", formError("Choose a rule to remove.")
	}
	out := make([]cadenceDraft, 0, len(rows)-1)
	out = append(out, rows[:n]...)
	out = append(out, rows[n+1:]...)
	return out, "edit", nil
}

func shortCadenceDraft() cadenceDraft {
	return cadenceDraft{
		Kind:        "short",
		Start:       "08:00",
		End:         "23:00",
		Interval:    "60",
		IntervalMax: "90",
		Days:        []int{1, 2, 3, 4, 5, 6, 7},
		Enabled:     true,
	}
}

func longCadenceDraft() cadenceDraft {
	return cadenceDraft{
		Kind:        "long",
		Start:       "09:00",
		End:         "21:00",
		Interval:    "60",
		IntervalMax: "60",
		Fixed:       "09:00, 12:00, 15:00, 18:00, 21:00",
		Days:        []int{1, 2, 3, 4, 5, 6, 7},
		Enabled:     true,
	}
}

func cadenceRulesForSave(rows []cadenceDraft) ([]calendar.CadenceRule, error) {
	out := make([]calendar.CadenceRule, 0, len(rows))
	for i, row := range rows {
		rule, err := row.rule(i)
		if err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, nil
}

func (row cadenceDraft) rule(index int) (calendar.CadenceRule, error) {
	label := "Rule " + strconv.Itoa(index+1)
	kind := strings.TrimSpace(row.Kind)
	if kind != "short" && kind != "long" {
		return calendar.CadenceRule{}, formError(label + " must be short or long.")
	}
	if len(row.Days) == 0 {
		return calendar.CadenceRule{}, formError(label + " needs at least one day.")
	}
	start, err := optionalClock(row.Start, label+" window start")
	if err != nil {
		return calendar.CadenceRule{}, err
	}
	end, err := optionalClock(row.End, label+" window end")
	if err != nil {
		return calendar.CadenceRule{}, err
	}
	if kind == "short" {
		if start == "" {
			start = "08:00"
		}
		if end == "" {
			end = "23:00"
		}
		if clockMinutes(end) <= clockMinutes(start) {
			return calendar.CadenceRule{}, formError(label + " window end must be after the start.")
		}
	}
	min, ok := parseMinutes(row.Interval)
	if !ok {
		return calendar.CadenceRule{}, formError(label + " interval must be a whole number of minutes.")
	}
	max, ok := parseMinutes(row.IntervalMax)
	if !ok {
		return calendar.CadenceRule{}, formError(label + " maximum must be a whole number of minutes.")
	}
	if min == 0 {
		min = 60
	}
	if max == 0 {
		max = min
	}
	if max < min {
		return calendar.CadenceRule{}, formError(label + " maximum must be at least the minimum.")
	}
	var fixed []string
	if kind == "long" {
		fixed, err = splitCadenceClocks(row.Fixed)
		if err != nil {
			return calendar.CadenceRule{}, formError(label + " clock times use HH:MM.")
		}
		if len(fixed) == 0 {
			return calendar.CadenceRule{}, formError(label + " needs at least one clock time.")
		}
	}
	enabled := row.Enabled
	rule := calendar.CadenceRule{
		Kind:           kind,
		DaysOfWeek:     sortedDays(row.Days),
		StartTime:      start,
		EndTime:        end,
		IntervalMin:    min,
		IntervalMaxMin: max,
		FixedTimes:     fixed,
		Enabled:        &enabled,
	}
	if looksUUID(row.ID) {
		rule.ID = row.ID
	}
	return rule, nil
}

func optionalClock(raw, label string) (string, error) {
	clock, ok := normalizeClock(raw)
	if !ok {
		return "", formError(label + " must be HH:MM.")
	}
	return clock, nil
}

func normalizeClock(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if len(raw) == 4 && raw[1] == ':' {
		raw = "0" + raw
	}
	for _, layout := range []string{"15:04", "15:04:05"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.Format("15:04"), true
		}
	}
	if len(raw) >= 8 {
		if ts, err := time.Parse("15:04:05", raw[:8]); err == nil {
			return ts.Format("15:04"), true
		}
	}
	return strings.TrimSpace(raw), false
}

func displayClock(raw string) string {
	if clock, ok := normalizeClock(raw); ok {
		return clock
	}
	return strings.TrimSpace(raw)
}

func clockMinutes(raw string) int {
	clock, ok := normalizeClock(raw)
	if !ok || len(clock) < 5 {
		return 0
	}
	h, _ := strconv.Atoi(clock[:2])
	m, _ := strconv.Atoi(clock[3:5])
	return h*60 + m
}

func parseMinutes(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func splitCadenceClocks(raw string) ([]string, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == ' ' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		clock, ok := normalizeClock(part)
		if !ok || clock == "" {
			return nil, formError("Clock times use HH:MM.")
		}
		if seen[clock] {
			continue
		}
		seen[clock] = true
		out = append(out, clock)
	}
	return out, nil
}

func sortedDays(days []int) []int {
	out := append([]int(nil), days...)
	sort.Ints(out)
	return out
}

func joinClocks(times []string) string {
	out := make([]string, 0, len(times))
	for _, raw := range times {
		if clock := displayClock(raw); clock != "" {
			out = append(out, clock)
		}
	}
	return strings.Join(out, ", ")
}

func formBool(c echo.Context, name string) bool {
	switch strings.ToLower(strings.TrimSpace(c.FormValue(name))) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

func formVersion(c echo.Context) *int32 {
	raw := strings.TrimSpace(c.FormValue("version"))
	if raw == "" {
		return nil
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return nil
	}
	v := int32(n)
	return &v
}

func formInt(c echo.Context, name string) (int, bool) {
	raw := strings.TrimSpace(c.FormValue(name))
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return n, true
}

func requiredTime(raw, msg string) (time.Time, error) {
	ts, err := parseChicago(raw)
	if err != nil {
		return time.Time{}, formError(msg)
	}
	return ts, nil
}

func optionalTime(raw, msg string) (*time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	ts, err := parseChicago(raw)
	if err != nil {
		return nil, formError(msg)
	}
	return &ts, nil
}

func parseChicago(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, formError("time is required")
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts, nil
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts, nil
	}
	loc := chicagoLoc()
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "20060102T1504"} {
		if ts, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return ts, nil
		}
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 1_000_000_000 {
		return time.Unix(n, 0), nil
	}
	return time.Time{}, formError("time is not valid")
}

func chicagoLoc() *time.Location {
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.FixedZone("CT", -6*3600)
	}
	return loc
}

func localInput(ts time.Time) string {
	return ts.In(chicagoLoc()).Format("2006-01-02T15:04")
}

func compactTime(ts time.Time) string {
	return ts.In(chicagoLoc()).Format("20060102T1504")
}

func dayKey(ts time.Time) string {
	return ts.In(chicagoLoc()).Format("2006-01-02")
}

func safeID(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "row"
	}
	return b.String()
}

func looksUUID(raw string) bool {
	if len(raw) != 36 {
		return false
	}
	for i, r := range raw {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}

func splitList(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func firstText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func publicErr(err error, defaultMsg string) string {
	if err == nil {
		return ""
	}
	var form formError
	if errors.As(err, &form) {
		return string(form)
	}
	if te, ok := toolerr.As(err); ok {
		if te.Message != "" {
			return te.Message
		}
		if te.Code != "" {
			return te.Code
		}
	}
	return defaultMsg
}

func signedIn(c echo.Context, sm *auth.SessionManager) (string, bool, error) {
	_, username, err := sm.GetSession(c.Request())
	if err == nil {
		return username, true, nil
	}
	if strings.HasPrefix(c.Request().URL.Path, "/api/") {
		return "", false, c.NoContent(http.StatusUnauthorized)
	}
	return "", false, c.Redirect(http.StatusFound, "/login")
}

func datastarRequest(c echo.Context) bool {
	if strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
		return true
	}
	return strings.Contains(strings.ToLower(c.Request().Header.Get(echo.HeaderAccept)), "text/event-stream")
}
