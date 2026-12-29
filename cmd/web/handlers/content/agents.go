package content

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

func HandleAgents(sm *auth.SessionManager, dbc *db.DatabaseConnection, stream bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		user, err := dbc.Queries(ctx).SelectUserByID(ctx, owner)
		if err != nil || !user.Enabled {
			return echo.NewHTTPError(http.StatusForbidden)
		}
		// Tenant-scoped requests never inherit installation-wide administrator access.
		admin := user.Role == db.UserRoleAdmin && common.ActorTenantID(c) == ""
		before, _ := strconv.ParseInt(c.QueryParam("before"), 10, 64)
		after, _ := strconv.ParseInt(c.QueryParam("after"), 10, 64)
		if stream {
			if resumed, e := strconv.ParseInt(c.Request().Header.Get("Last-Event-ID"), 10, 64); e == nil && resumed > after {
				after = resumed
			}
		}
		view := templates.ActivityView{After: after, Session: c.QueryParam("session"), Status: c.QueryParam("status"), Before: before}
		load := func() error { return loadAgentActivity(ctx, dbc, owner, admin, common.ActorTenantID(c), &view) }
		if err := load(); err != nil {
			return err
		}
		if c.Request().URL.Path == "/agents/events" {
			cursor := after
			for _, e := range view.Events {
				if e.ID > cursor {
					cursor = e.ID
				}
			}
			return c.JSON(200, map[string]any{"events": view.Events, "next_cursor": cursor, "has_more": len(view.Events) == 50})
		}
		if !stream {
			return templates.AgentsPage(username, view).Render(ctx, c.Response())
		}
		sse := datastar.NewSSE(c.Response(), c.Request())
		cursor := activityCursor(after, view.Events)
		view.Events = mergeActivityEvents(nil, view.Events)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			if err := sse.PatchElementTempl(templates.AgentsActivity(view), datastar.WithPatchElementsEventID(strconv.FormatInt(cursor, 10))); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
			}
			previous := view.Events
			view.After = cursor
			if err := load(); err != nil {
				return err
			}
			cursor = activityCursor(cursor, view.Events)
			view.Events = mergeActivityEvents(previous, view.Events)
		}
	}
}

func activityCursor(cursor int64, events []templates.ActivityEvent) int64 {
	for _, e := range events {
		if e.ID > cursor {
			cursor = e.ID
		}
	}
	return cursor
}
func mergeActivityEvents(previous, current []templates.ActivityEvent) []templates.ActivityEvent {
	seen := map[int64]bool{}
	out := make([]templates.ActivityEvent, 0, 100)
	for _, batch := range [][]templates.ActivityEvent{current, previous} {
		for _, e := range batch {
			if !seen[e.ID] {
				out = append(out, e)
				seen[e.ID] = true
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if len(out) > 50 {
		out = out[:50]
	}
	return out
}

func loadAgentActivity(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, admin bool, tenant string, v *templates.ActivityView) error {
	v.Sessions = nil
	v.Events = nil
	rows, err := sqlcQueries(dbc).AgentsLoadAgentActivityArgs(ctx, owner, admin, tenant)
	if err != nil {
		return err
	}
	for _, sqlcRow := range rows {
		var s templates.ActivitySession
		var profile []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&s.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&s.Client, sqlcRow.Client); err != nil {
				return err
			}
			if err := sqlcAssign(&s.LastSeen, sqlcRow.LastSeenAt); err != nil {
				return err
			}
			if err := sqlcAssign(&s.State, sqlcRow.Column4); err != nil {
				return err
			}
			if err := sqlcAssign(&s.CurrentTool, sqlcRow.Tool); err != nil {
				return err
			}
			if err := sqlcAssign(&s.ElapsedMS, sqlcRow.Coalesce); err != nil {
				return err
			}
			if err := sqlcAssign(&profile, sqlcRow.Profile); err != nil {
				return err
			}
			if err := sqlcAssign(&s.ProfileUpdated, sqlcRow.Coalesce_2); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		_ = json.Unmarshal(profile, &s.Profile)
		v.Sessions = append(v.Sessions, s)
	}
	if err != nil {
		return err
	}
	if tenant == "" {
		if err := loadBuiltinAgentSessions(ctx, dbc, owner, admin, v); err != nil {
			return err
		}
		if strings.HasPrefix(v.Session, "run:") {
			return loadBuiltinAgentEvents(ctx, dbc, owner, admin, v)
		}
	}
	events, err := sqlcQueries(dbc).AgentsLoadAgentActivity2Args(ctx, owner, admin, v.Session, v.Status, v.Before, tenant, v.After)
	if err != nil {
		return err
	}
	for _, sqlcRow := range events {
		var e templates.ActivityEvent
		var raw, profile []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&e.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Session, sqlcRow.SessionID); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Tool, sqlcRow.Tool); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Status, sqlcRow.Status); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Duration, sqlcRow.DurationMs); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Created, sqlcRow.CreatedAt); err != nil {
				return err
			}
			if err := sqlcAssign(&raw, sqlcRow.Resources); err != nil {
				return err
			}
			if err := sqlcAssign(&profile, sqlcRow.Profile); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		e.Links = activityLinks(raw)
		_ = json.Unmarshal(profile, &e.Profile)
		v.Events = append(v.Events, e)
	}
	return err
}

func activityLinks(raw []byte) map[string]string {
	fields := map[string]string{}
	_ = json.Unmarshal(raw, &fields)
	out := map[string]string{}
	for k, id := range fields {
		if _, err := uuid.Parse(id); err != nil {
			continue
		}
		switch k {
		case "video_id":
			out["Video"] = "/videos/" + id
		case "project_id", "parent_project_id":
			out["Project"] = "/stitch/" + id
		case "person_id":
			out["Person"] = "/people/" + id
		case "export_id", "job_id":
			out["Jobs"] = "/exports"
		}
	}
	return out
}

func loadBuiltinAgentSessions(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, admin bool, v *templates.ActivityView) error {
	rows, err := sqlcQueries(dbc).AgentsLoadBuiltinAgentSessionsArgs(ctx, owner, admin)
	if err != nil {
		return err
	}
	for _, sqlcRow := range rows {
		var s templates.ActivitySession
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&s.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&s.State, sqlcRow.Status); err != nil {
				return err
			}
			if err := sqlcAssign(&s.LastSeen, sqlcRow.UpdatedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		s.ID = "run:" + s.ID
		s.Client = "Rewind assistant"
		v.Sessions = append(v.Sessions, s)
	}
	return err
}
func loadBuiltinAgentEvents(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, admin bool, v *templates.ActivityView) error {
	id, err := uuid.Parse(strings.TrimPrefix(v.Session, "run:"))
	if err != nil {
		return echo.NewHTTPError(400, "invalid run")
	}
	rows, err := dbc.Query(ctx, `SELECT e.id,e.kind,e.created_at,e.data FROM agent_events e JOIN agent_runs r ON r.id=e.run_id
 WHERE r.id=$1 AND ($3 OR r.user_id=$2) AND ($4::bigint<=0 OR e.id<$4) AND ($5::bigint<=0 OR e.id>$5)
 AND ($6='' OR CASE WHEN e.kind LIKE '%failed%' THEN 'failed' WHEN e.kind LIKE '%started%' THEN 'started' ELSE 'completed' END=$6)
 ORDER BY CASE WHEN $5::bigint>0 THEN e.id END ASC,e.id DESC LIMIT 50`, id.String(), owner, admin, v.Before, v.After, v.Status)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e templates.ActivityEvent
		var raw []byte
		if err := rows.Scan(&e.ID, &e.Tool, &e.Created, &raw); err != nil {
			return err
		}
		e.Session = v.Session
		e.Status = "completed"
		if strings.Contains(e.Tool, "started") {
			e.Status = "started"
		}
		if strings.Contains(e.Tool, "failed") {
			e.Status = "failed"
		}
		if v.Status != "" && v.Status != e.Status {
			continue
		}
		e.Links = activityLinks(raw)
		v.Events = append(v.Events, e)
	}
	return rows.Err()
}
