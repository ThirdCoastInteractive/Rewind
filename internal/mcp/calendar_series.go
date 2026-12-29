package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/schedule"
)

func registerCalendarSeriesTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_series",
		Description: "Series on a publish channel with status, rules, templates, the next occurrence, and how many are open in the next 7 days. status defaults to active, proposed, and paused. Read-only.",
	}, listSeries(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_series",
		Description: "One series and its occurrences. from and to are optional RFC3339 bounds. Read-only.",
	}, getSeries(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_series_needs",
		Description: "Open occurrences that still need a project. within_days defaults to 7. Each need includes a summary such as needs 3 more by Fri 8 AM. Timeline-source occurrences inside the lead time are built into a review stitch first. Does not upload.",
	}, getSeriesNeeds(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_series_candidates",
		Description: "Approved projects that match one occurrence, highest score first. Each candidate includes footage_overlap when a posted project shares at least 90 seconds, and parent_project_id, parent_title, and parent_youtube_id when this cut has a parent. footage_overlap.blocks is true only above half of this project. A smaller share does not block fill. A short whose parent is posted or already on this channel ranks above an unrelated short. limit defaults to 10. Read-only.",
	}, listSeriesCandidates(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_series",
		Description: "Create a series. Agent calls land as proposed and generate nothing until a human confirms them. Human calls land as active. Requires mcp:write.",
	}, createSeries(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "update_series",
		Description: "Change series rules. scope is series or following. Agent patches stay proposed until a human confirms them. Errors include SERIES_LOCKED and CONFLICT. Requires mcp:write.",
	}, updateSeries(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "confirm_series",
		Description: "Confirm or reject a proposed series. Human only; agents receive FORBIDDEN. Requires mcp:write.",
	}, confirmSeries(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_series_state",
		Description: "Pause, resume, or end a series. state is active, paused, or ended. Human only; agents receive FORBIDDEN. Requires mcp:write.",
	}, setSeriesState(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_series_lock",
		Description: "Lock or unlock a series so agents cannot change its rules or fill its occurrences. Human only; agents receive FORBIDDEN. Requires mcp:write.",
	}, setSeriesLock(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "skip_occurrence",
		Description: "Skip one occurrence. Agents may skip only when no candidate exists inside the lead time, and that skip leaves feedback. Pinned occurrences return HUMAN_PINNED. Requires mcp:write.",
	}, skipOccurrence(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "edit_occurrence",
		Description: "Change one occurrence time or override fields. expected_version is required. Agent edits of a pinned occurrence are refused. Requires mcp:write.",
	}, editOccurrence(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "fill_occurrence",
		Description: "Assign an approved project to an occurrence and copy series templates onto empty project fields. Does not export or upload. Errors include FILTER_MISMATCH, NOT_APPROVED, DUPLICATE, SERIES_LOCKED, HUMAN_LOCKED, and CONFLICT. Requires mcp:write.",
	}, fillOccurrence(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "unfill_occurrence",
		Description: "Remove a project from an occurrence before it is uploaded. Uploaded items return LOCKED. Requires mcp:write.",
	}, unfillOccurrence(dbc))
}

type listSeriesArgs struct {
	ChannelID string   `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Status    []string `json:"status,omitempty" jsonschema:"active, proposed, paused, or ended. Empty means active, proposed, and paused."`
}

type getSeriesArgs struct {
	SeriesID string `json:"series_id" jsonschema:"Series id."`
	From     string `json:"from,omitempty" jsonschema:"Optional RFC3339 start."`
	To       string `json:"to,omitempty" jsonschema:"Optional RFC3339 end."`
}

type seriesNeedsArgs struct {
	ChannelID  string `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	SeriesID   string `json:"series_id,omitempty" jsonschema:"Limit to one series."`
	WithinDays int    `json:"within_days,omitempty" jsonschema:"Open occurrences inside this many days count as needs. Default 7."`
}

type seriesCandidatesArgs struct {
	OccurrenceID string `json:"occurrence_id" jsonschema:"Series occurrence id."`
	Limit        int    `json:"limit,omitempty" jsonschema:"Page size. Default 10."`
}

type createSeriesArgs struct {
	AgentID             string         `json:"agent_id,omitempty" jsonschema:"Set when an agent proposes the series."`
	ChannelID           string         `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Name                string         `json:"name" jsonschema:"Series name."`
	RRULE               string         `json:"rrule" jsonschema:"RFC 5545 recurrence with a CT DTSTART. FREQ is DAILY or WEEKLY."`
	Format              string         `json:"format" jsonschema:"short or long."`
	Source              string         `json:"source,omitempty" jsonschema:"approved_projects or timeline. Default approved_projects."`
	Filter              map[string]any `json:"filter" jsonschema:"show_ids, topic_ids, person_ids, duration bounds, or a short window."`
	TitleTemplate       string         `json:"title_template" jsonschema:"Title template. Variables include {show}, {date}, {people}, {topic}, {episode}, and {n}."`
	DescriptionTemplate string         `json:"description_template" jsonschema:"Description template. Keep the credit line and do not add source links."`
	PlaylistID          string         `json:"playlist_id,omitempty" jsonschema:"YouTube playlist id applied when the project field is empty."`
	Tags                []string       `json:"tags,omitempty" jsonschema:"Tags applied when the project field is empty."`
	ThumbnailStyle      string         `json:"thumbnail_style,omitempty" jsonschema:"Thumbnail preset id."`
	EndScreen           map[string]any `json:"end_screen,omitempty" jsonschema:"End screen {type, ref}. type is related_video, playlist, or latest_in_series."`
	LeadTimeH           *int           `json:"lead_time_h,omitempty" jsonschema:"Hours ahead an occurrence must be filled. Default 24."`
}

type updateSeriesArgs struct {
	SeriesID         string         `json:"series_id" jsonschema:"Series id."`
	AgentID          string         `json:"agent_id,omitempty" jsonschema:"Set when an agent proposes a patch."`
	ExpectedVersion  *int32         `json:"expected_version" jsonschema:"Series version from list_series or get_series."`
	Patch            map[string]any `json:"patch" jsonschema:"Fields to change, such as rrule, filter, or templates."`
	Scope            string         `json:"scope" jsonschema:"series changes the whole series. following changes this occurrence and later ones."`
	FromOccurrenceID string         `json:"from_occurrence_id,omitempty" jsonschema:"Required when scope is following."`
}

type confirmSeriesArgs struct {
	SeriesID string `json:"series_id" jsonschema:"Proposed series id."`
	Approve  *bool  `json:"approve" jsonschema:"True confirms the series. False rejects it."`
	Note     string `json:"note,omitempty" jsonschema:"Optional note stored with the decision."`
	AgentID  string `json:"agent_id,omitempty" jsonschema:"Agents cannot confirm series."`
}

type seriesStateArgs struct {
	SeriesID string `json:"series_id" jsonschema:"Series id."`
	State    string `json:"state" jsonschema:"active, paused, or ended."`
	AgentID  string `json:"agent_id,omitempty" jsonschema:"Agents cannot change series state."`
}

type seriesLockArgs struct {
	SeriesID string `json:"series_id" jsonschema:"Series id."`
	Locked   *bool  `json:"locked" jsonschema:"True locks the series. False clears the lock."`
	Reason   string `json:"reason,omitempty" jsonschema:"Why the series is locked."`
	AgentID  string `json:"agent_id,omitempty" jsonschema:"Agents cannot lock or unlock a series."`
}

type skipOccurrenceArgs struct {
	OccurrenceID    string `json:"occurrence_id" jsonschema:"Occurrence id."`
	AgentID         string `json:"agent_id,omitempty" jsonschema:"Set when an agent skips. Requires expected_version."`
	Reason          string `json:"reason" jsonschema:"Why this occurrence is skipped."`
	ExpectedVersion *int32 `json:"expected_version,omitempty" jsonschema:"Required for agent writes."`
}

type editOccurrenceArgs struct {
	OccurrenceID    string         `json:"occurrence_id" jsonschema:"Occurrence id."`
	AgentID         string         `json:"agent_id,omitempty" jsonschema:"Set when an agent edits. Pinned occurrences are refused."`
	ExpectedVersion *int32         `json:"expected_version" jsonschema:"Occurrence version."`
	ScheduledAt     string         `json:"scheduled_at,omitempty" jsonschema:"New time, RFC3339."`
	OverrideFields  map[string]any `json:"override_fields,omitempty" jsonschema:"Fields that override the series template for this occurrence only."`
}

type fillOccurrenceArgs struct {
	OccurrenceID    string `json:"occurrence_id" jsonschema:"Occurrence id."`
	ProjectID       string `json:"project_id" jsonschema:"Approved project id."`
	AgentID         string `json:"agent_id" jsonschema:"Agent filling the occurrence."`
	ExpectedVersion *int32 `json:"expected_version" jsonschema:"Occurrence version."`
}

type unfillOccurrenceArgs struct {
	OccurrenceID    string `json:"occurrence_id" jsonschema:"Occurrence id."`
	AgentID         string `json:"agent_id,omitempty" jsonschema:"Set when an agent unfills. Requires expected_version."`
	Reason          string `json:"reason" jsonschema:"Why the project is removed."`
	ExpectedVersion *int32 `json:"expected_version,omitempty" jsonschema:"Required for agent writes."`
}

func listSeries(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &listSeriesArgs{}
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		rows, err := svc.ListSeries(ctx, channelID, nilIfEmpty(args.Status))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("series", rows))
	}
}

func getSeries(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *getSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *getSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.SeriesID) == "" {
			return nil, nil, fmt.Errorf("series_id is required")
		}
		from, err := parseToolTime(args.From, "from", false)
		if err != nil {
			return nil, nil, err
		}
		to, err := parseToolTime(args.To, "to", false)
		if err != nil {
			return nil, nil, err
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.GetSeries(ctx, strings.TrimSpace(args.SeriesID), from, to)
		return finishTool(err, out)
	}
}

func getSeriesNeeds(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *seriesNeedsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *seriesNeedsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &seriesNeedsArgs{}
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		// Timeline-source occurrences get a review stitch before needs are counted.
		if err = schedule.EnsureTimelineBuilds(ctx, dbc, time.Now()); err != nil {
			return codedErrorResult(err)
		}
		needs, err := svc.SeriesNeeds(ctx, channelID, strings.TrimSpace(args.SeriesID), positiveOr(args.WithinDays, 7))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("needs", needs))
	}
}

func listSeriesCandidates(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *seriesCandidatesArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *seriesCandidatesArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.OccurrenceID) == "" {
			return nil, nil, fmt.Errorf("occurrence_id is required")
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		projects, err := svc.ListCandidates(ctx, strings.TrimSpace(args.OccurrenceID), positiveOr(args.Limit, 10))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("projects", projects))
	}
}

func createSeries(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.Name) == "" || strings.TrimSpace(args.RRULE) == "" {
			return nil, nil, fmt.Errorf("name and rrule are required")
		}
		if strings.TrimSpace(args.Format) == "" || strings.TrimSpace(args.TitleTemplate) == "" || strings.TrimSpace(args.DescriptionTemplate) == "" {
			return nil, nil, fmt.Errorf("format, title_template, and description_template are required")
		}
		if args.Filter == nil {
			return nil, nil, fmt.Errorf("filter is required")
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		series, err := svc.CreateSeries(ctx, calendarActor(ctx, dbc, args.AgentID), channelID, strings.TrimSpace(args.Name), strings.TrimSpace(args.RRULE), strings.TrimSpace(args.Format), strings.TrimSpace(args.Source), args.Filter, strings.TrimSpace(args.TitleTemplate), strings.TrimSpace(args.DescriptionTemplate), strings.TrimSpace(args.PlaylistID), args.Tags, strings.TrimSpace(args.ThumbnailStyle), args.EndScreen, args.LeadTimeH)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"series": series})
	}
}

func updateSeries(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *updateSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *updateSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.SeriesID) == "" {
			return nil, nil, fmt.Errorf("series_id is required")
		}
		switch strings.TrimSpace(args.Scope) {
		case "series":
		case "following":
			if strings.TrimSpace(args.FromOccurrenceID) == "" {
				return nil, nil, fmt.Errorf("from_occurrence_id is required when scope is following")
			}
		default:
			return nil, nil, fmt.Errorf("scope must be series or following")
		}
		if args.Patch == nil {
			return nil, nil, fmt.Errorf("patch is required")
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, true); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.UpdateSeries(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.SeriesID), args.ExpectedVersion, args.Patch, strings.TrimSpace(args.Scope), strings.TrimSpace(args.FromOccurrenceID))
		return finishTool(err, out)
	}
}

func confirmSeries(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *confirmSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *confirmSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.SeriesID) == "" {
			return nil, nil, fmt.Errorf("series_id is required")
		}
		if args.Approve == nil {
			return nil, nil, fmt.Errorf("approve is required")
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		if err := forbidAgents(actor, "agents cannot confirm series"); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		series, err := svc.ConfirmSeries(ctx, actor, strings.TrimSpace(args.SeriesID), *args.Approve, strings.TrimSpace(args.Note))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"series": series})
	}
}

func setSeriesState(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *seriesStateArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *seriesStateArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.SeriesID) == "" {
			return nil, nil, fmt.Errorf("series_id is required")
		}
		switch strings.TrimSpace(args.State) {
		case "active", "paused", "ended":
		default:
			return nil, nil, fmt.Errorf("state must be active, paused, or ended")
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		if err := forbidAgents(actor, "agents cannot change series state"); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		series, err := svc.SetSeriesState(ctx, actor, strings.TrimSpace(args.SeriesID), strings.TrimSpace(args.State))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"series": series})
	}
}

func setSeriesLock(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *seriesLockArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *seriesLockArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.SeriesID) == "" {
			return nil, nil, fmt.Errorf("series_id is required")
		}
		if args.Locked == nil {
			return nil, nil, fmt.Errorf("locked is required")
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		if err := forbidAgents(actor, "agents cannot lock series"); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		series, err := svc.SetSeriesLock(ctx, actor, strings.TrimSpace(args.SeriesID), *args.Locked, strings.TrimSpace(args.Reason))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"series": series})
	}
}

func skipOccurrence(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *skipOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *skipOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.OccurrenceID) == "" {
			return nil, nil, fmt.Errorf("occurrence_id is required")
		}
		if strings.TrimSpace(args.Reason) == "" {
			return nil, nil, fmt.Errorf("reason is required")
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, false); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		occ, err := svc.SkipOccurrence(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.OccurrenceID), strings.TrimSpace(args.Reason), args.ExpectedVersion)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"occurrence": occ})
	}
}

func editOccurrence(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *editOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *editOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.OccurrenceID) == "" {
			return nil, nil, fmt.Errorf("occurrence_id is required")
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, true); err != nil {
			return codedErrorResult(err)
		}
		when, err := parseOptionalTimePtr(args.ScheduledAt, "scheduled_at")
		if err != nil {
			return nil, nil, err
		}
		if when == nil && len(args.OverrideFields) == 0 {
			return nil, nil, fmt.Errorf("scheduled_at or override_fields is required")
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		occ, err := svc.EditOccurrence(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.OccurrenceID), args.ExpectedVersion, when, args.OverrideFields)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"occurrence": occ})
	}
}

func fillOccurrence(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *fillOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *fillOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.OccurrenceID) == "" || strings.TrimSpace(args.ProjectID) == "" {
			return nil, nil, fmt.Errorf("occurrence_id and project_id are required")
		}
		if err := requireAgentID(args.AgentID); err != nil {
			return nil, nil, err
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, true); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		out, err := svc.FillOccurrence(ctx, actor, strings.TrimSpace(args.OccurrenceID), strings.TrimSpace(args.ProjectID), args.ExpectedVersion)
		if err != nil {
			if res, data, callErr, ok := calendarDuplicateResult(ctx, actor, err); ok {
				return res, data, callErr
			}
			return codedErrorResult(err)
		}
		return jsonResult(out)
	}
}

func unfillOccurrence(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *unfillOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *unfillOccurrenceArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.OccurrenceID) == "" {
			return nil, nil, fmt.Errorf("occurrence_id is required")
		}
		if strings.TrimSpace(args.Reason) == "" {
			return nil, nil, fmt.Errorf("reason is required")
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, false); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		occ, err := svc.UnfillOccurrence(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.OccurrenceID), strings.TrimSpace(args.Reason), args.ExpectedVersion)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"occurrence": occ})
	}
}
