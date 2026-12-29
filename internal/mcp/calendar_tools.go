package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/calendar"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/toolerr"
)

// RegisterCalendarTools registers the channel calendar, collaboration, and series tools.
func RegisterCalendarTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_calendar",
		Description: "Scheduled, published, and planned items for one publish channel between from and to (RFC3339). Also returns air windows, open slots, slot locks, and series occurrences. Items include human_locked, locked_by, lock_reason, last_moved_by, human_pinned, version, open_flag_id, and open_feedback_count. duplicate_of is set when more than half of the item's source footage is already in one posted upload. footage_overlap is that match, and also a warning when the shared footage is at least 90 seconds. Shared end cards are ignored. A portrait short inside a posted landscape upload is not reported. A short that repeats a posted short still is. Omit channel_id to use the first publish channel created. Refreshes posted items and series occurrences without assigning projects or uploading.",
	}, getCalendar(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "find_open_slots",
		Description: "Next free publish slots. Open series occurrences come first as kind series. Locked windows are omitted. On configured clip days, short slots set priority_hint to kino_priority. Searches 14 days from the requested start. count defaults to 10. Omit channel_id to use the first publish channel created. Refreshes series occurrences without assigning projects or uploading.",
	}, findOpenSlots(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "assign_project_to_slot",
		Description: "Plan an approved project (review status upload) at a publish time. Does not upload. The same time returns state scheduled_in_rewind, allowed_action stop, unchanged true, and does not write. A different time does not move the item: state scheduled_in_rewind, allowed_action reschedule_item. retryable false is final. force is the person calendar-page override. An agent token that sets force still gets state duplicate, allowed_action stop, and retryable false. Agent calls send agent_id and expected_version. Errors include LOCKED, NOT_APPROVED, DUPLICATE, SLOT_TAKEN, SLOT_LOCKED, HUMAN_LOCKED, HUMAN_PINNED, and CONFLICT. Requires mcp:write.",
	}, assignProjectToSlot(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "reschedule_item",
		Description: "Move a planned, unpublished calendar item. A moved item returns state scheduled_in_rewind, allowed_action stop, retryable false. That response is final. Agent calls send agent_id and expected_version. Pinned, human-locked, scheduled, and published items are refused. Errors include LOCKED, HUMAN_LOCKED, HUMAN_PINNED, SLOT_LOCKED, and CONFLICT. Requires mcp:write.",
	}, rescheduleItem(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "unassign_item",
		Description: "Release a planned calendar item so its slot is open again. Scheduled and published items return LOCKED. Agent calls send agent_id and expected_version. Requires mcp:write.",
	}, unassignItem(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_upload_quota",
		Description: "Uploads used today, when the daily limit was hit, when it resets (about 02:00 America/Chicago), and can_upload. Omit channel_id to use the first publish channel created. Read-only.",
	}, getUploadQuota(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_unscheduled_approved",
		Description: "List unscheduled projects whose current cut and selected rendered cover revision are both approved. Set include_awaiting_cover to also return cut-approved projects needing a cover or cover approval in a separate awaiting_cover list. duplicate_of is set when more than half of the project's footage is already in one posted upload. footage_overlap also reports overlaps of at least 90 seconds. Shared end cards and Shorts contained in posted landscape uploads are ignored. limit defaults to 50 per list. Omit channel_id to use the first publish channel created. Read-only.",
	}, listUnscheduledApproved(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_cadence_rules",
		Description: "Cadence rules for a publish channel: short intervals and long fixed times. Omit channel_id to use the first publish channel created. Read-only.",
	}, getCadenceRules(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_cadence_rules",
		Description: "Replace cadence rules for a publish channel. Human only; agents receive FORBIDDEN. Omit channel_id to use the first publish channel created. Requires mcp:write.",
	}, setCadenceRules(dbc))
	registerCalendarCollabTools(srv, dbc)
	registerCalendarSeriesTools(srv, dbc)
}

type getCalendarArgs struct {
	ChannelID string   `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	From      string   `json:"from" jsonschema:"Range start, RFC3339 with offset."`
	To        string   `json:"to" jsonschema:"Range end, RFC3339 with offset."`
	Kinds     []string `json:"kinds,omitempty" jsonschema:"Optional short and long filter."`
	Statuses  []string `json:"statuses,omitempty" jsonschema:"Optional planned, scheduled, published, or failed filter."`
}

type findOpenSlotsArgs struct {
	ChannelID string `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Kind      string `json:"kind" jsonschema:"short or long."`
	From      string `json:"from,omitempty" jsonschema:"Start looking at this RFC3339 time. Empty means now."`
	Count     int    `json:"count,omitempty" jsonschema:"How many slots to return. Default 10."`
	Show      string `json:"show,omitempty" jsonschema:"Optional show name or id. Configured clip days mark short slots as kino_priority."`
}

type assignProjectArgs struct {
	ProjectID       string `json:"project_id" jsonschema:"Stitch project id with review status upload."`
	PublishAt       string `json:"publish_at" jsonschema:"Slot time, RFC3339 with offset."`
	Force           bool   `json:"force,omitempty" jsonschema:"Person calendar-page override. An agent token that sets force still gets state duplicate, allowed_action stop, and retryable false."`
	AgentID         string `json:"agent_id,omitempty" jsonschema:"Set on agent writes. Requires expected_version."`
	ExpectedVersion *int32 `json:"expected_version,omitempty" jsonschema:"Required for agent writes. The item version from get_calendar."`
}

type rescheduleItemArgs struct {
	CalendarItemID  string `json:"calendar_item_id" jsonschema:"Calendar item id."`
	PublishAt       string `json:"publish_at" jsonschema:"New slot time, RFC3339 with offset."`
	AgentID         string `json:"agent_id,omitempty" jsonschema:"Set on agent writes. Requires expected_version."`
	ExpectedVersion *int32 `json:"expected_version,omitempty" jsonschema:"Required for agent writes."`
}

type unassignItemArgs struct {
	CalendarItemID  string `json:"calendar_item_id" jsonschema:"Calendar item id."`
	AgentID         string `json:"agent_id,omitempty" jsonschema:"Set on agent writes. Requires expected_version."`
	ExpectedVersion *int32 `json:"expected_version,omitempty" jsonschema:"Required for agent writes."`
}

type publishChannelArgs struct {
	ChannelID string `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
}

type listUnscheduledArgs struct {
	ChannelID            string `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Kind                 string `json:"kind,omitempty" jsonschema:"Optional short or long."`
	Show                 string `json:"show,omitempty" jsonschema:"Optional show name or id."`
	Limit                int    `json:"limit,omitempty" jsonschema:"Page size. Default 50."`
	IncludeAwaitingCover bool   `json:"include_awaiting_cover,omitempty" jsonschema:"Also return cut-approved projects that need a rendered cover or cover approval in awaiting_cover."`
}

type cadenceRuleInput struct {
	ID             string   `json:"id,omitempty" jsonschema:"Existing rule id. Omit when creating a rule."`
	Kind           string   `json:"kind" jsonschema:"short or long."`
	DaysOfWeek     []int    `json:"days_of_week,omitempty" jsonschema:"ISO weekdays, Monday 1 through Sunday 7."`
	StartTime      string   `json:"start_time,omitempty" jsonschema:"Window start HH:MM or HH:MM:SS."`
	EndTime        string   `json:"end_time,omitempty" jsonschema:"Window end HH:MM or HH:MM:SS."`
	IntervalMin    int      `json:"interval_min,omitempty" jsonschema:"Minimum minutes between short slots."`
	IntervalMaxMin int      `json:"interval_max_min,omitempty" jsonschema:"Maximum minutes between short slots."`
	FixedTimes     []string `json:"fixed_times,omitempty" jsonschema:"Clock times for long-form slots."`
	Enabled        *bool    `json:"enabled,omitempty" jsonschema:"False keeps the rule but does not generate slots. Omitted means enabled."`
}

type setCadenceArgs struct {
	ChannelID string             `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	AgentID   string             `json:"agent_id,omitempty" jsonschema:"Agents cannot change cadence."`
	Rules     []cadenceRuleInput `json:"rules" jsonschema:"Rules that replace the channel cadence."`
}

func getCalendar(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *getCalendarArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *getCalendarArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("from and to are required")
		}
		from, err := parseToolTime(args.From, "from", true)
		if err != nil {
			return nil, nil, err
		}
		to, err := parseToolTime(args.To, "to", true)
		if err != nil {
			return nil, nil, err
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		view, err := svc.GetCalendar(ctx, channelID, from, to, nilIfEmpty(args.Kinds), nilIfEmpty(args.Statuses))
		return finishTool(err, view)
	}
}

func findOpenSlots(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *findOpenSlotsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *findOpenSlotsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.Kind) == "" {
			return nil, nil, fmt.Errorf("kind is required")
		}
		from, err := parseToolTime(args.From, "from", false)
		if err != nil {
			return nil, nil, err
		}
		if from.IsZero() {
			from = time.Now()
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		slots, err := svc.FindOpenSlots(ctx, channelID, strings.TrimSpace(args.Kind), from, positiveOr(args.Count, 10), strings.TrimSpace(args.Show))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("slots", slots))
	}
}

func assignProjectToSlot(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *assignProjectArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *assignProjectArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.ProjectID) == "" {
			return nil, nil, fmt.Errorf("project_id is required")
		}
		publishAt, err := parseToolTime(args.PublishAt, "publish_at", true)
		if err != nil {
			return nil, nil, err
		}
		if err = requireExpectedVersion(args.AgentID, args.ExpectedVersion, false); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		item, err := svc.AssignProject(ctx, actor, strings.TrimSpace(args.ProjectID), publishAt, assignForce(ctx, actor, args.Force), args.ExpectedVersion)
		if err != nil {
			if res, out, callErr, ok := calendarDuplicateResult(ctx, actor, err); ok {
				return res, out, callErr
			}
			return codedErrorResult(err)
		}
		return calendarItemResult(item)
	}
}

func rescheduleItem(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *rescheduleItemArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *rescheduleItemArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.CalendarItemID) == "" {
			return nil, nil, fmt.Errorf("calendar_item_id is required")
		}
		publishAt, err := parseToolTime(args.PublishAt, "publish_at", true)
		if err != nil {
			return nil, nil, err
		}
		if err = requireExpectedVersion(args.AgentID, args.ExpectedVersion, false); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		item, err := svc.Reschedule(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.CalendarItemID), publishAt, args.ExpectedVersion)
		if err != nil {
			return codedErrorResult(err)
		}
		return calendarItemResult(item)
	}
}

func calendarItemResult(item calendar.Item) (*mcpsdk.CallToolResult, any, error) {
	body := map[string]any{"calendar_item": item}
	if item.State != "" {
		body["state"] = item.State
		body["allowed_action"] = item.AllowedAction
		retryable := false
		if item.Retryable != nil {
			retryable = *item.Retryable
		}
		body["retryable"] = retryable
	}
	if item.Unchanged {
		body["unchanged"] = true
	}
	if item.PublishAt != "" {
		body["publish_at"] = item.PublishAt
	}
	return jsonResult(body)
}

func unassignItem(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *unassignItemArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *unassignItemArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.CalendarItemID) == "" {
			return nil, nil, fmt.Errorf("calendar_item_id is required")
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, false); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		if err = svc.Unassign(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.CalendarItemID), args.ExpectedVersion); err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"ok": true})
	}
}

func getUploadQuota(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *publishChannelArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *publishChannelArgs) (*mcpsdk.CallToolResult, any, error) {
		channelID := ""
		if args != nil {
			channelID = args.ChannelID
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, channelID)
		if err != nil {
			return codedErrorResult(err)
		}
		quota, err := svc.Quota(ctx, channelID)
		return finishTool(err, quota)
	}
}

func listUnscheduledApproved(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listUnscheduledArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listUnscheduledArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &listUnscheduledArgs{}
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		kind, show, limit := strings.TrimSpace(args.Kind), strings.TrimSpace(args.Show), positiveOr(args.Limit, 50)
		projects, err := svc.ListUnscheduled(ctx, channelID, kind, show, limit)
		if err != nil {
			return codedErrorResult(err)
		}
		result := jsonList("projects", projects)
		if args.IncludeAwaitingCover {
			waiting, err := svc.ListUnscheduledAwaitingCover(ctx, channelID, kind, show, limit)
			if err != nil {
				return codedErrorResult(err)
			}
			result["awaiting_cover"] = waiting
		}
		return jsonResult(result)
	}
}

func getCadenceRules(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *publishChannelArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *publishChannelArgs) (*mcpsdk.CallToolResult, any, error) {
		channelID := ""
		if args != nil {
			channelID = args.ChannelID
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, channelID)
		if err != nil {
			return codedErrorResult(err)
		}
		rules, err := svc.Cadence(ctx, channelID)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("rules", rules))
	}
}

func setCadenceRules(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setCadenceArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setCadenceArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || args.Rules == nil {
			return nil, nil, fmt.Errorf("rules is required")
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		if err := forbidAgents(actor, "agents cannot change cadence"); err != nil {
			return codedErrorResult(err)
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		rulesIn := append([]cadenceRuleInput(nil), args.Rules...)
		for i := range rulesIn {
			if rulesIn[i].Enabled == nil {
				on := true
				rulesIn[i].Enabled = &on
			}
		}
		raw, err := json.Marshal(rulesIn)
		if err != nil {
			return nil, nil, err
		}
		var rules []calendar.CadenceRule
		if err = json.Unmarshal(raw, &rules); err != nil {
			return nil, nil, fmt.Errorf("rules: %w", err)
		}
		saved, err := svc.SetCadence(ctx, actor, channelID, rules)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("rules", saved))
	}
}

func newCalendar(dbc *db.DatabaseConnection) (*calendar.Service, error) {
	if dbc == nil {
		return nil, fmt.Errorf("database is required")
	}
	svc := calendar.New(dbc)
	if svc == nil {
		return nil, fmt.Errorf("database is required")
	}
	return svc, nil
}

func calendarWithChannel(ctx context.Context, dbc *db.DatabaseConnection, channelID string) (*calendar.Service, string, error) {
	svc, err := newCalendar(dbc)
	if err != nil {
		return nil, "", err
	}
	id, err := calendarChannelID(ctx, svc, channelID)
	if err != nil {
		return nil, "", err
	}
	return svc, id, nil
}

func calendarChannelID(ctx context.Context, svc *calendar.Service, channelID string) (string, error) {
	channelID = strings.TrimSpace(channelID)
	if channelID != "" {
		return channelID, nil
	}
	ch, err := svc.DefaultChannel(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(ch.ID) == "" {
		return "", fmt.Errorf("default channel is missing")
	}
	return ch.ID, nil
}

// assignForce keeps force for a person. An agent actor or an MCP agent token cannot force a duplicate.
func assignForce(ctx context.Context, actor calendar.Actor, force bool) bool {
	if agentCalendarCaller(ctx, actor) {
		return false
	}
	return force
}

func agentCalendarCaller(ctx context.Context, actor calendar.Actor) bool {
	return actor.IsAgent() || ActorFrom(ctx).Kind == ActorAgent
}

// calendarDuplicateResult is the agent stop for a duplicate overlap.
// A person who is not an MCP agent token still gets the coded DUPLICATE error.
func calendarDuplicateResult(ctx context.Context, actor calendar.Actor, err error) (*mcpsdk.CallToolResult, any, error, bool) {
	if !agentCalendarCaller(ctx, actor) {
		return nil, nil, nil, false
	}
	te, ok := toolerr.As(err)
	if !ok || te == nil || te.Code != "DUPLICATE" {
		return nil, nil, nil, false
	}
	body := map[string]any{
		"state":          "duplicate",
		"allowed_action": "stop",
		"retryable":      false,
		"message":        te.Message,
	}
	if te.Current != nil {
		body["current"] = te.Current
	}
	res, data, callErr := jsonResult(body)
	return res, data, callErr, true
}

func calendarActor(ctx context.Context, dbc *db.DatabaseConnection, agentID string) calendar.Actor {
	if id := strings.TrimSpace(agentID); id != "" {
		return calendar.Agent(id)
	}
	return calendar.Human(mcpUsername(ctx, dbc))
}

func mcpUsername(ctx context.Context, dbc *db.DatabaseConnection) string {
	const defaultUser = "henry"
	tok := tokenFrom(ctx)
	if tok == nil || dbc == nil || !tok.UserID.Valid {
		return defaultUser
	}
	user, err := dbc.Queries(ctx).SelectUserByID(ctx, tok.UserID)
	if err != nil || user == nil {
		return defaultUser
	}
	name := strings.TrimSpace(user.UserName)
	if name == "" {
		return defaultUser
	}
	return name
}

func requireAgentID(agentID string) error {
	if strings.TrimSpace(agentID) == "" {
		return fmt.Errorf("agent_id is required")
	}
	return nil
}

func requireExpectedVersion(agentID string, expected *int32, always bool) error {
	if expected != nil {
		return nil
	}
	if always || strings.TrimSpace(agentID) != "" {
		return toolerr.New("CONFLICT", "expected_version is required")
	}
	return nil
}

func forbidAgents(actor calendar.Actor, message string) error {
	if actor.Kind == "agent" || strings.HasPrefix(actor.String(), "agent:") {
		return toolerr.New("FORBIDDEN", message)
	}
	return nil
}

func parseToolTime(raw, field string, required bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if required {
			return time.Time{}, fmt.Errorf("%s is required", field)
		}
		return time.Time{}, nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts, nil
	}
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be RFC3339", field)
	}
	return ts, nil
}

func parseOptionalTimePtr(raw, field string) (*time.Time, error) {
	ts, err := parseToolTime(raw, field, false)
	if err != nil || ts.IsZero() {
		return nil, err
	}
	return &ts, nil
}

func positiveOr(n, defaultVal int) int {
	if n <= 0 {
		return defaultVal
	}
	return n
}

func nilIfEmpty(v []string) []string {
	if len(v) == 0 {
		return nil
	}
	return v
}

func jsonList[T any](key string, rows []T) map[string]any {
	if rows == nil {
		rows = []T{}
	}
	return map[string]any{key: rows}
}

func finishTool(err error, body any) (*mcpsdk.CallToolResult, any, error) {
	if err != nil {
		return codedErrorResult(err)
	}
	return jsonResult(body)
}

// codedErrorResult turns a toolerr business failure into an MCP tool error.
// Other errors are returned unchanged so the SDK reports them as tool failures.
func codedErrorResult(err error) (*mcpsdk.CallToolResult, any, error) {
	if err == nil {
		return nil, nil, nil
	}
	var te *toolerr.Error
	if !errors.As(err, &te) || te == nil {
		return nil, nil, err
	}
	payload := map[string]any{
		"error": map[string]string{
			"code":    te.Code,
			"message": te.Message,
		},
	}
	if te.Current != nil {
		payload["current"] = te.Current
		raw, mErr := json.Marshal(te.Current)
		if mErr == nil {
			var obj map[string]any
			if json.Unmarshal(raw, &obj) == nil && obj != nil {
				if v, ok := obj["resets_at"]; ok {
					payload["resets_at"] = v
				}
			} else {
				var text string
				if json.Unmarshal(raw, &text) == nil && text != "" {
					payload["resets_at"] = text
				}
			}
		}
	}
	body, mErr := json.MarshalIndent(payload, "", "  ")
	if mErr != nil {
		return nil, nil, mErr
	}
	return &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(body)}},
		IsError: true,
	}, nil, nil
}
