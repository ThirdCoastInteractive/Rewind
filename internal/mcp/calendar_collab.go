package mcp

import (
	"context"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func registerCalendarCollabTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_collab_feed",
		Description: "Flags, feedback, displacements, and locks addressed to agents since since_cursor. next_cursor is the last activity id. Pass it back on the next poll. Read-only.",
	}, getCollabFeed(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_calendar_flags",
		Description: "Needs-to-move flags. status defaults to open and claimed. Omit channel_id to use the first publish channel created. Read-only.",
	}, getCalendarFlags(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "claim_flag",
		Description: "Claim an open flag so another agent does not take it. Returns ALREADY_CLAIMED when someone else holds it. Requires mcp:write.",
	}, claimFlag(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "resolve_flag",
		Description: "Move the flagged item and close the flag. A target window requires new_publish_at inside it. Agent calls send agent_id and expected_version. Errors include OUTSIDE_TARGET_WINDOW, HUMAN_LOCKED, and CONFLICT. Requires mcp:write.",
	}, resolveFlag(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "dismiss_flag",
		Description: "Close a flag without moving the item. reason is shown to the human. Requires mcp:write.",
	}, dismissFlag(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_flag",
		Description: "Flag an item, occurrence, or series that needs to move. Optional target_from and target_to are RFC3339. Requires mcp:write.",
	}, createFlag(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_feedback",
		Description: "Feedback threads on an item, slot, day, occurrence, or series. status defaults to open and acked. Omit channel_id to use the first publish channel created. Read-only.",
	}, listFeedback(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "reply_feedback",
		Description: "Add a threaded reply to a feedback note. Requires mcp:write.",
	}, replyFeedback(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "ack_feedback",
		Description: "Mark a feedback thread seen. Status becomes acked. Requires mcp:write.",
	}, ackFeedback(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_feedback",
		Description: "Comment on an item, slot, day, occurrence, or series. parent_id continues a thread. Agents send agent_id. Requires mcp:write.",
	}, createFeedback(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "resolve_feedback",
		Description: "Resolve a feedback thread. Agents may resolve only threads they opened. Requires mcp:write.",
	}, resolveFeedback(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_item_lock",
		Description: "Set or clear a human lock on a calendar item. Agents receive FORBIDDEN when unlocking. Agent locks send agent_id and expected_version. Requires mcp:write.",
	}, setItemLock(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_slot_lock",
		Description: "Reserve or release a publish window. Human only; agents receive FORBIDDEN. Omit channel_id to use the first publish channel created. Requires mcp:write.",
	}, setSlotLock(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_activity",
		Description: "Append-only log of calendar, flag, lock, feedback, and series writes. actor filters human or agent. limit defaults to 100. Omit channel_id to use the first publish channel created. Read-only.",
	}, getActivity(dbc))
}

type collabFeedArgs struct {
	AgentID     string   `json:"agent_id" jsonschema:"Agent id this poll is for."`
	SinceCursor string   `json:"since_cursor,omitempty" jsonschema:"Last next_cursor. Empty starts at the beginning."`
	ChannelID   string   `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Types       []string `json:"types,omitempty" jsonschema:"Optional event types, such as calendar.flag_created."`
}

type calendarFlagsArgs struct {
	ChannelID string   `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Status    []string `json:"status,omitempty" jsonschema:"open, claimed, resolved, or dismissed. Empty means open and claimed."`
	From      string   `json:"from,omitempty" jsonschema:"Optional RFC3339 start."`
	To        string   `json:"to,omitempty" jsonschema:"Optional RFC3339 end."`
}

type claimFlagArgs struct {
	FlagID  string `json:"flag_id" jsonschema:"Flag id."`
	AgentID string `json:"agent_id" jsonschema:"Agent claiming the flag."`
}

type resolveFlagArgs struct {
	FlagID          string `json:"flag_id" jsonschema:"Flag id."`
	AgentID         string `json:"agent_id" jsonschema:"Agent resolving the flag."`
	NewPublishAt    string `json:"new_publish_at,omitempty" jsonschema:"New slot, RFC3339. Required when the flag has a target window."`
	ResolutionNote  string `json:"resolution_note,omitempty" jsonschema:"Why the item moved, or why a window could not be met."`
	ExpectedVersion *int32 `json:"expected_version,omitempty" jsonschema:"Required. Version of the calendar item being moved."`
}

type dismissFlagArgs struct {
	FlagID  string `json:"flag_id" jsonschema:"Flag id."`
	AgentID string `json:"agent_id" jsonschema:"Agent dismissing the flag."`
	Reason  string `json:"reason" jsonschema:"Why the item cannot be moved."`
}

type createFlagArgs struct {
	CalendarItemID string `json:"calendar_item_id,omitempty" jsonschema:"Item to flag."`
	OccurrenceID   string `json:"occurrence_id,omitempty" jsonschema:"Series occurrence to flag."`
	SeriesID       string `json:"series_id,omitempty" jsonschema:"Series to flag."`
	TargetType     string `json:"target_type,omitempty" jsonschema:"item, occurrence, or series. Used with target_ref."`
	TargetRef      string `json:"target_ref,omitempty" jsonschema:"Id for target_type when the specific id field is omitted."`
	Reason         string `json:"reason,omitempty" jsonschema:"Why it needs to move."`
	TargetFrom     string `json:"target_from,omitempty" jsonschema:"Earliest acceptable RFC3339 time."`
	TargetTo       string `json:"target_to,omitempty" jsonschema:"Latest acceptable RFC3339 time."`
	AgentID        string `json:"agent_id,omitempty" jsonschema:"Set when an agent creates the flag."`
}

type listFeedbackArgs struct {
	ChannelID  string   `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	TargetType string   `json:"target_type,omitempty" jsonschema:"item, slot, day, occurrence, or series."`
	TargetRef  string   `json:"target_ref,omitempty" jsonschema:"Item id, ISO slot start, date, occurrence id, or series id."`
	Status     []string `json:"status,omitempty" jsonschema:"open, acked, or resolved. Empty means open and acked."`
	Since      string   `json:"since,omitempty" jsonschema:"Only threads created after this RFC3339 time."`
}

type replyFeedbackArgs struct {
	FeedbackID string `json:"feedback_id" jsonschema:"Thread id to reply to."`
	AgentID    string `json:"agent_id" jsonschema:"Agent writing the reply."`
	Body       string `json:"body" jsonschema:"Reply text."`
}

type ackFeedbackArgs struct {
	FeedbackID string `json:"feedback_id" jsonschema:"Thread id."`
	AgentID    string `json:"agent_id" jsonschema:"Agent acknowledging the thread."`
}

type createFeedbackArgs struct {
	ChannelID  string `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	TargetType string `json:"target_type" jsonschema:"item, slot, day, occurrence, or series."`
	TargetRef  string `json:"target_ref" jsonschema:"Item id, ISO slot start, date, occurrence id, or series id."`
	Body       string `json:"body" jsonschema:"Comment text."`
	ParentID   string `json:"parent_id,omitempty" jsonschema:"Parent feedback id when this continues a thread."`
	AgentID    string `json:"agent_id,omitempty" jsonschema:"Set when an agent opens the thread."`
}

type resolveFeedbackArgs struct {
	FeedbackID string `json:"feedback_id" jsonschema:"Thread id."`
	Note       string `json:"note,omitempty" jsonschema:"Optional resolution note."`
	AgentID    string `json:"agent_id,omitempty" jsonschema:"Set when an agent resolves a thread it opened."`
}

type setItemLockArgs struct {
	CalendarItemID  string `json:"calendar_item_id" jsonschema:"Calendar item id."`
	Locked          *bool  `json:"locked" jsonschema:"True locks the item. False clears a human lock."`
	Reason          string `json:"reason,omitempty" jsonschema:"Why the item is locked."`
	AgentID         string `json:"agent_id,omitempty" jsonschema:"Agents cannot unlock."`
	ExpectedVersion *int32 `json:"expected_version,omitempty" jsonschema:"Required for agent writes."`
}

type setSlotLockArgs struct {
	ChannelID string `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Start     string `json:"start" jsonschema:"Window start, RFC3339."`
	End       string `json:"end" jsonschema:"Window end, RFC3339."`
	Kind      string `json:"kind,omitempty" jsonschema:"Optional short or long. Empty locks every kind."`
	Locked    *bool  `json:"locked" jsonschema:"True reserves the window. False removes that reservation."`
	Reason    string `json:"reason,omitempty" jsonschema:"Why the window is reserved."`
	AgentID   string `json:"agent_id,omitempty" jsonschema:"Agents cannot lock or unlock slots."`
}

type activityArgs struct {
	ChannelID string `json:"channel_id,omitempty" jsonschema:"Publish channel id. Empty uses the first publish channel created."`
	Actor     string `json:"actor,omitempty" jsonschema:"Optional human or agent filter."`
	TargetRef string `json:"target_ref,omitempty" jsonschema:"Optional item, flag, occurrence, or series id."`
	From      string `json:"from,omitempty" jsonschema:"Optional RFC3339 start."`
	To        string `json:"to,omitempty" jsonschema:"Optional RFC3339 end."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Page size. Default 100."`
}

func getCollabFeed(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *collabFeedArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *collabFeedArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("agent_id is required")
		}
		if err := requireAgentID(args.AgentID); err != nil {
			return nil, nil, err
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		feed, err := svc.CollabFeed(ctx, strings.TrimSpace(args.AgentID), strings.TrimSpace(args.SinceCursor), channelID, nilIfEmpty(args.Types))
		return finishTool(err, feed)
	}
}

func getCalendarFlags(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *calendarFlagsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *calendarFlagsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &calendarFlagsArgs{}
		}
		from, err := parseToolTime(args.From, "from", false)
		if err != nil {
			return nil, nil, err
		}
		to, err := parseToolTime(args.To, "to", false)
		if err != nil {
			return nil, nil, err
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		flags, err := svc.ListFlags(ctx, channelID, nilIfEmpty(args.Status), from, to)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("flags", flags))
	}
}

func claimFlag(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *claimFlagArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *claimFlagArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.FlagID) == "" {
			return nil, nil, fmt.Errorf("flag_id is required")
		}
		if err := requireAgentID(args.AgentID); err != nil {
			return nil, nil, err
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		flag, err := svc.ClaimFlag(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.FlagID))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"flag": flag})
	}
}

func resolveFlag(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *resolveFlagArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *resolveFlagArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.FlagID) == "" {
			return nil, nil, fmt.Errorf("flag_id is required")
		}
		if err := requireAgentID(args.AgentID); err != nil {
			return nil, nil, err
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, false); err != nil {
			return codedErrorResult(err)
		}
		publishAt, err := parseOptionalTimePtr(args.NewPublishAt, "new_publish_at")
		if err != nil {
			return nil, nil, err
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.ResolveFlag(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.FlagID), publishAt, strings.TrimSpace(args.ResolutionNote), args.ExpectedVersion)
		return finishTool(err, out)
	}
}

func dismissFlag(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *dismissFlagArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *dismissFlagArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.FlagID) == "" {
			return nil, nil, fmt.Errorf("flag_id is required")
		}
		if err := requireAgentID(args.AgentID); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(args.Reason) == "" {
			return nil, nil, fmt.Errorf("reason is required")
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		flag, err := svc.DismissFlag(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.FlagID), strings.TrimSpace(args.Reason))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"flag": flag})
	}
}

func createFlag(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createFlagArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createFlagArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("calendar_item_id, occurrence_id, or series_id is required")
		}
		itemID, occID, seriesID, err := flagTarget(args)
		if err != nil {
			return nil, nil, err
		}
		from, err := parseOptionalTimePtr(args.TargetFrom, "target_from")
		if err != nil {
			return nil, nil, err
		}
		to, err := parseOptionalTimePtr(args.TargetTo, "target_to")
		if err != nil {
			return nil, nil, err
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		flag, err := svc.CreateFlag(ctx, calendarActor(ctx, dbc, args.AgentID), itemID, occID, seriesID, strings.TrimSpace(args.Reason), from, to)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"flag": flag})
	}
}

func flagTarget(args *createFlagArgs) (string, string, string, error) {
	itemID := strings.TrimSpace(args.CalendarItemID)
	occID := strings.TrimSpace(args.OccurrenceID)
	seriesID := strings.TrimSpace(args.SeriesID)
	ref := strings.TrimSpace(args.TargetRef)
	switch strings.TrimSpace(args.TargetType) {
	case "":
	case "item", "calendar_item":
		if itemID == "" {
			itemID = ref
		}
	case "occurrence":
		if occID == "" {
			occID = ref
		}
	case "series":
		if seriesID == "" {
			seriesID = ref
		}
	default:
		return "", "", "", fmt.Errorf("target_type must be item, occurrence, or series")
	}
	if itemID == "" && occID == "" && seriesID == "" {
		return "", "", "", fmt.Errorf("calendar_item_id, occurrence_id, or series_id is required")
	}
	return itemID, occID, seriesID, nil
}

func listFeedback(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &listFeedbackArgs{}
		}
		since, err := parseToolTime(args.Since, "since", false)
		if err != nil {
			return nil, nil, err
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		threads, err := svc.ListFeedback(ctx, channelID, strings.TrimSpace(args.TargetType), strings.TrimSpace(args.TargetRef), nilIfEmpty(args.Status), since)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("threads", threads))
	}
}

func replyFeedback(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *replyFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *replyFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.FeedbackID) == "" {
			return nil, nil, fmt.Errorf("feedback_id is required")
		}
		if err := requireAgentID(args.AgentID); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(args.Body) == "" {
			return nil, nil, fmt.Errorf("body is required")
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		reply, err := svc.ReplyFeedback(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.FeedbackID), strings.TrimSpace(args.Body))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"reply": reply})
	}
}

func ackFeedback(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *ackFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *ackFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.FeedbackID) == "" {
			return nil, nil, fmt.Errorf("feedback_id is required")
		}
		if err := requireAgentID(args.AgentID); err != nil {
			return nil, nil, err
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		row, err := svc.AckFeedback(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.FeedbackID))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"feedback": row})
	}
}

func createFeedback(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.TargetType) == "" || strings.TrimSpace(args.TargetRef) == "" {
			return nil, nil, fmt.Errorf("target_type and target_ref are required")
		}
		if strings.TrimSpace(args.Body) == "" {
			return nil, nil, fmt.Errorf("body is required")
		}
		switch strings.TrimSpace(args.TargetType) {
		case "item", "slot", "day", "occurrence", "series":
		default:
			return nil, nil, fmt.Errorf("target_type must be item, slot, day, occurrence, or series")
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		row, err := svc.CreateFeedback(ctx, calendarActor(ctx, dbc, args.AgentID), channelID, strings.TrimSpace(args.TargetType), strings.TrimSpace(args.TargetRef), strings.TrimSpace(args.Body), strings.TrimSpace(args.ParentID))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"feedback": row})
	}
}

func resolveFeedback(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *resolveFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *resolveFeedbackArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.FeedbackID) == "" {
			return nil, nil, fmt.Errorf("feedback_id is required")
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		row, err := svc.ResolveFeedback(ctx, calendarActor(ctx, dbc, args.AgentID), strings.TrimSpace(args.FeedbackID), strings.TrimSpace(args.Note))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"feedback": row})
	}
}

func setItemLock(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setItemLockArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setItemLockArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.CalendarItemID) == "" {
			return nil, nil, fmt.Errorf("calendar_item_id is required")
		}
		if args.Locked == nil {
			return nil, nil, fmt.Errorf("locked is required")
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		if !*args.Locked {
			if err := forbidAgents(actor, "agents cannot unlock items"); err != nil {
				return codedErrorResult(err)
			}
		}
		if err := requireExpectedVersion(args.AgentID, args.ExpectedVersion, false); err != nil {
			return codedErrorResult(err)
		}
		svc, err := newCalendar(dbc)
		if err != nil {
			return nil, nil, err
		}
		item, err := svc.SetItemLock(ctx, actor, strings.TrimSpace(args.CalendarItemID), *args.Locked, strings.TrimSpace(args.Reason), args.ExpectedVersion)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"calendar_item": item})
	}
}

func setSlotLock(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setSlotLockArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setSlotLockArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("start and end are required")
		}
		if args.Locked == nil {
			return nil, nil, fmt.Errorf("locked is required")
		}
		start, err := parseToolTime(args.Start, "start", true)
		if err != nil {
			return nil, nil, err
		}
		end, err := parseToolTime(args.End, "end", true)
		if err != nil {
			return nil, nil, err
		}
		actor := calendarActor(ctx, dbc, args.AgentID)
		if err = forbidAgents(actor, "agents cannot lock slots"); err != nil {
			return codedErrorResult(err)
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		lock, err := svc.SetSlotLock(ctx, actor, channelID, start, end, strings.TrimSpace(args.Kind), *args.Locked, strings.TrimSpace(args.Reason))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"slot_lock": lock})
	}
}

func getActivity(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *activityArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *activityArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &activityArgs{}
		}
		from, err := parseToolTime(args.From, "from", false)
		if err != nil {
			return nil, nil, err
		}
		to, err := parseToolTime(args.To, "to", false)
		if err != nil {
			return nil, nil, err
		}
		svc, channelID, err := calendarWithChannel(ctx, dbc, args.ChannelID)
		if err != nil {
			return codedErrorResult(err)
		}
		entries, err := svc.Activity(ctx, channelID, strings.TrimSpace(args.Actor), strings.TrimSpace(args.TargetRef), from, to, positiveOr(args.Limit, 100))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("entries", entries))
	}
}
