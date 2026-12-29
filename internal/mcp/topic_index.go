package mcp

import (
	"context"
	"fmt"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/topics"
)

func registerTopicIndexTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_topic_tags",
		Description: "List context-window topic tags. Each tag has moment_count, channel_count, and last_moment_at. Tags are not wiki pages. Archived slugs stay in the index and are not reopened.",
	}, listTopicTagsMCP(dbc))
}

type topicTagListArgs struct {
	Limit int `json:"limit,omitempty" jsonschema:"Page size, max 500, default 200"`
}

func listTopicTagsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *topicTagListArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *topicTagListArgs) (*mcpsdk.CallToolResult, any, error) {
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		limit := 200
		if a != nil && a.Limit > 0 {
			limit = a.Limit
		}
		store := topics.New(dbc)
		rows, err := store.ListTags(ctx, limit)
		if err != nil {
			return nil, nil, err
		}
		tags := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			item := map[string]any{
				"slug":          row.Slug,
				"title":         row.Title,
				"moment_count":  row.MomentCount,
				"channel_count": row.ChannelCount,
				"tombstoned":    row.Tombstoned,
				"page_status":   row.PageStatus,
			}
			if !row.LastMomentAt.IsZero() {
				item["last_moment_at"] = row.LastMomentAt.UTC().Format(time.RFC3339)
			}
			tags = append(tags, item)
		}
		th := store.Threshold()
		return jsonResult(map[string]any{
			"tags": tags,
			"threshold": map[string]int{
				"moments":  th.Moments,
				"channels": th.Channels,
			},
		})
	}
}
