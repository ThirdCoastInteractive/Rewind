package mcp

import (
	"context"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/timeline"
)

// RegisterTimelineTools registers topic, people, moment, stitch, and wiki distill tools.
func RegisterTimelineTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "upsert_person",
		Description: "Create a person or match an existing one by name or alias. Add aliases instead of creating a near-duplicate. Requires mcp:write.",
	}, upsertPerson(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "search_people",
		Description: "Resolve a name to a person id before tagging. limit defaults to 10. Read-only.",
	}, searchPeople(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "upsert_topic",
		Description: "Create or update a storyline. person_ids attach people already on the timeline. Requires mcp:write.",
	}, upsertTopic(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "search_topics",
		Description: "Find an existing arc before creating a new one. limit defaults to 10. Read-only.",
	}, searchTopics(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_moment",
		Description: "Tag an episode range with people and topics. An overlap above half on the same episode merges into the existing moment and returns merged_into. Requires mcp:write.",
	}, createMoment(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "link_moment",
		Description: "Add or remove people and topics on an existing moment. Requires mcp:write.",
	}, linkMoment(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "search_moments",
		Description: "Full-text moment search with person, topic, show, and date filters. limit defaults to 50. Read-only.",
	}, searchMoments(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_timeline",
		Description: "Moments for one topic or one person, oldest first, plus related topics. from and to are optional RFC3339 bounds. Read-only.",
	}, getTimeline(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "stitch_from_timeline",
		Description: "Build a review stitch from moments, in occurred_at order, with context cards between them. Pass moment_ids or topic_id plus auto_pick. Never exports. Requires mcp:write.",
	}, stitchFromTimeline(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "distill_topic_to_wiki",
		Description: "Write a draft wiki page for a topic. Chronology bullets link to rewind://moment/{id}. Nothing is published. mode is draft. Requires mcp:write.",
	}, distillTopicToWiki(dbc))
}

type upsertPersonArgs struct {
	Name        string   `json:"name" jsonschema:"Person name. An existing alias matches instead of creating a duplicate."`
	Aliases     []string `json:"aliases,omitempty" jsonschema:"Other names for this person."`
	Description string   `json:"description,omitempty" jsonschema:"Short description."`
}

type searchPeopleArgs struct {
	Query string `json:"query" jsonschema:"Name or alias to resolve."`
	Limit int    `json:"limit,omitempty" jsonschema:"Page size. Default 10."`
}

type upsertTopicArgs struct {
	Title     string   `json:"title" jsonschema:"Storyline title."`
	Summary   string   `json:"summary,omitempty" jsonschema:"What the arc is about."`
	PersonIDs []string `json:"person_ids,omitempty" jsonschema:"People already involved."`
	Status    string   `json:"status,omitempty" jsonschema:"active, dormant, or resolved."`
}

type searchTopicsArgs struct {
	Query    string `json:"query,omitempty" jsonschema:"Title text. Empty lists topics that match the other filters."`
	PersonID string `json:"person_id,omitempty" jsonschema:"Only topics linked to this person."`
	Status   string `json:"status,omitempty" jsonschema:"active, dormant, or resolved."`
	Limit    int    `json:"limit,omitempty" jsonschema:"Page size. Default 10."`
}

type createMomentArgs struct {
	EpisodeID       string   `json:"episode_id" jsonschema:"Archived episode video id."`
	StartS          float64  `json:"start_s" jsonschema:"Start on the episode, in seconds."`
	EndS            float64  `json:"end_s" jsonschema:"End on the episode, in seconds."`
	Title           string   `json:"title" jsonschema:"One-line moment title."`
	Notes           string   `json:"notes,omitempty" jsonschema:"Context, such as who contradicted whom."`
	PersonIDs       []string `json:"person_ids,omitempty" jsonschema:"Speakers and subjects."`
	TopicIDs        []string `json:"topic_ids,omitempty" jsonschema:"Storylines this moment belongs to."`
	SourceProjectID string   `json:"source_project_id,omitempty" jsonschema:"Stitch project this moment was clipped from."`
}

type linkMomentArgs struct {
	MomentID        string   `json:"moment_id" jsonschema:"Moment id."`
	AddPersonIDs    []string `json:"add_person_ids,omitempty" jsonschema:"People to add."`
	AddTopicIDs     []string `json:"add_topic_ids,omitempty" jsonschema:"Topics to add."`
	RemovePersonIDs []string `json:"remove_person_ids,omitempty" jsonschema:"People to remove."`
	RemoveTopicIDs  []string `json:"remove_topic_ids,omitempty" jsonschema:"Topics to remove."`
}

type searchMomentsArgs struct {
	Query     string   `json:"query,omitempty" jsonschema:"Full-text query."`
	PersonIDs []string `json:"person_ids,omitempty" jsonschema:"Moments that include every listed person."`
	TopicIDs  []string `json:"topic_ids,omitempty" jsonschema:"Moments on every listed topic."`
	Show      string   `json:"show,omitempty" jsonschema:"Show name or id."`
	From      string   `json:"from,omitempty" jsonschema:"occurred_at on or after this RFC3339 time."`
	To        string   `json:"to,omitempty" jsonschema:"occurred_at before this RFC3339 time."`
	Limit     int      `json:"limit,omitempty" jsonschema:"Page size. Default 50."`
}

type getTimelineArgs struct {
	TopicID  string `json:"topic_id,omitempty" jsonschema:"Topic id. Set this or person_id."`
	PersonID string `json:"person_id,omitempty" jsonschema:"Person id. Set this or topic_id."`
	From     string `json:"from,omitempty" jsonschema:"Optional RFC3339 start."`
	To       string `json:"to,omitempty" jsonschema:"Optional RFC3339 end."`
	Show     string `json:"show,omitempty" jsonschema:"Optional show name or id."`
}

type stitchFromTimelineArgs struct {
	MomentIDs     []string `json:"moment_ids,omitempty" jsonschema:"Moments to include, in the order they should be considered. Date order is applied."`
	TopicID       string   `json:"topic_id,omitempty" jsonschema:"Topic to auto-pick from when moment_ids is empty."`
	AutoPick      int      `json:"auto_pick,omitempty" jsonschema:"How many top moments to take from topic_id."`
	Title         string   `json:"title" jsonschema:"Stitch project title."`
	TargetMinutes float64  `json:"target_minutes,omitempty" jsonschema:"Runtime target in minutes. 8 or more is stored on the project."`
	ContextCards  *bool    `json:"context_cards,omitempty" jsonschema:"Insert a date and show card between moments. Default true."`
	Kind          string   `json:"kind,omitempty" jsonschema:"long. Default long."`
}

type distillTopicArgs struct {
	TopicID string `json:"topic_id" jsonschema:"Topic id."`
	Mode    string `json:"mode,omitempty" jsonschema:"draft. Draft is the only mode."`
}

func upsertPerson(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *upsertPersonArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *upsertPersonArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.Name) == "" {
			return nil, nil, fmt.Errorf("name is required")
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.UpsertPerson(ctx, strings.TrimSpace(args.Name), args.Aliases, strings.TrimSpace(args.Description))
		return finishTool(err, out)
	}
}

func searchPeople(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *searchPeopleArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *searchPeopleArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.Query) == "" {
			return nil, nil, fmt.Errorf("query is required")
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		people, err := svc.SearchPeople(ctx, strings.TrimSpace(args.Query), positiveOr(args.Limit, 10))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("people", people))
	}
}

func upsertTopic(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *upsertTopicArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *upsertTopicArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.Title) == "" {
			return nil, nil, fmt.Errorf("title is required")
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.UpsertTopic(ctx, strings.TrimSpace(args.Title), strings.TrimSpace(args.Summary), args.PersonIDs, strings.TrimSpace(args.Status))
		return finishTool(err, out)
	}
}

func searchTopics(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *searchTopicsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *searchTopicsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &searchTopicsArgs{}
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		topics, err := svc.SearchTopics(ctx, strings.TrimSpace(args.Query), strings.TrimSpace(args.PersonID), strings.TrimSpace(args.Status), positiveOr(args.Limit, 10))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("topics", topics))
	}
}

func createMoment(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createMomentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createMomentArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.EpisodeID) == "" || strings.TrimSpace(args.Title) == "" {
			return nil, nil, fmt.Errorf("episode_id and title are required")
		}
		if args.EndS <= args.StartS {
			return nil, nil, fmt.Errorf("end_s must be after start_s")
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.CreateMoment(ctx, strings.TrimSpace(args.EpisodeID), args.StartS, args.EndS, strings.TrimSpace(args.Title), strings.TrimSpace(args.Notes), args.PersonIDs, args.TopicIDs, strings.TrimSpace(args.SourceProjectID))
		return finishTool(err, out)
	}
}

func linkMoment(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *linkMomentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *linkMomentArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.MomentID) == "" {
			return nil, nil, fmt.Errorf("moment_id is required")
		}
		if len(args.AddPersonIDs) == 0 && len(args.AddTopicIDs) == 0 && len(args.RemovePersonIDs) == 0 && len(args.RemoveTopicIDs) == 0 {
			return nil, nil, fmt.Errorf("add_person_ids, add_topic_ids, remove_person_ids, or remove_topic_ids is required")
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		moment, err := svc.LinkMoment(ctx, strings.TrimSpace(args.MomentID), args.AddPersonIDs, args.AddTopicIDs, args.RemovePersonIDs, args.RemoveTopicIDs)
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"moment": moment})
	}
}

func searchMoments(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *searchMomentsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *searchMomentsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &searchMomentsArgs{}
		}
		from, err := parseToolTime(args.From, "from", false)
		if err != nil {
			return nil, nil, err
		}
		to, err := parseToolTime(args.To, "to", false)
		if err != nil {
			return nil, nil, err
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		moments, err := svc.SearchMoments(ctx, strings.TrimSpace(args.Query), args.PersonIDs, args.TopicIDs, strings.TrimSpace(args.Show), from, to, positiveOr(args.Limit, 50))
		if err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(jsonList("moments", moments))
	}
}

func getTimeline(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *getTimelineArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *getTimelineArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || (strings.TrimSpace(args.TopicID) == "" && strings.TrimSpace(args.PersonID) == "") {
			return nil, nil, fmt.Errorf("topic_id or person_id is required")
		}
		from, err := parseToolTime(args.From, "from", false)
		if err != nil {
			return nil, nil, err
		}
		to, err := parseToolTime(args.To, "to", false)
		if err != nil {
			return nil, nil, err
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.GetTimeline(ctx, strings.TrimSpace(args.TopicID), strings.TrimSpace(args.PersonID), from, to, strings.TrimSpace(args.Show))
		return finishTool(err, out)
	}
}

func stitchFromTimeline(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchFromTimelineArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *stitchFromTimelineArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.Title) == "" {
			return nil, nil, fmt.Errorf("title is required")
		}
		if len(args.MomentIDs) == 0 && (strings.TrimSpace(args.TopicID) == "" || args.AutoPick <= 0) {
			return nil, nil, fmt.Errorf("moment_ids or topic_id and auto_pick is required")
		}
		cards := true
		if args.ContextCards != nil {
			cards = *args.ContextCards
		}
		kind := strings.TrimSpace(args.Kind)
		if kind == "" {
			kind = "long"
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.StitchFromTimeline(ctx, args.MomentIDs, strings.TrimSpace(args.TopicID), args.AutoPick, strings.TrimSpace(args.Title), args.TargetMinutes, cards, kind)
		return finishTool(err, out)
	}
}

func distillTopicToWiki(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *distillTopicArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *distillTopicArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.TopicID) == "" {
			return nil, nil, fmt.Errorf("topic_id is required")
		}
		mode := strings.TrimSpace(args.Mode)
		if mode == "" {
			mode = "draft"
		}
		if mode != "draft" {
			return nil, nil, fmt.Errorf("mode must be draft")
		}
		svc, err := newTimeline(dbc)
		if err != nil {
			return nil, nil, err
		}
		out, err := svc.DistillTopic(ctx, strings.TrimSpace(args.TopicID), mode)
		return finishTool(err, out)
	}
}

func newTimeline(dbc *db.DatabaseConnection) (*timeline.Service, error) {
	if dbc == nil {
		return nil, fmt.Errorf("database is required")
	}
	svc := timeline.New(dbc)
	if svc == nil {
		return nil, fmt.Errorf("database is required")
	}
	return svc, nil
}
