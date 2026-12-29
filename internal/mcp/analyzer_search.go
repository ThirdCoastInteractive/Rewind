package mcp

import (
	"context"
	"errors"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

// searchChannelTool is the MCP definition for channel-analyzer search.
var searchChannelTool = &mcpsdk.Tool{
	Name:        "search_channel",
	Description: "Search a creator's archive. A channel name or id selects every channel linked to that creator. Filters match the creator page: layers (scope, query, exclude, group), date from/to, formats, and availability.",
}

// join: map to analyzer.Request
type channelSearchRequest struct {
	Name         string               `json:"name,omitempty" jsonschema:"Channel uploader name. Use this or channel_id."`
	ChannelID    string               `json:"channel_id,omitempty" jsonschema:"Channel UUID. Use this or name."`
	Layers       []channelSearchLayer `json:"layers,omitempty" jsonschema:"Search layers. Each has scope, query, exclude, and group."`
	DateFrom     string               `json:"date_from,omitempty" jsonschema:"Inclusive start date, YYYY-MM-DD."`
	DateTo       string               `json:"date_to,omitempty" jsonschema:"Inclusive end date, YYYY-MM-DD."`
	Formats      []string             `json:"formats,omitempty" jsonschema:"Formats to keep, such as video, livestream, or short."`
	Availability []string             `json:"availability,omitempty" jsonschema:"Availability values to keep, such as public or unlisted."`
}

// channelSearchLayer is one analyzer search layer.
type channelSearchLayer struct {
	Scope   string `json:"scope,omitempty" jsonschema:"Where the layer matches, such as transcript or title."`
	Query   string `json:"query,omitempty" jsonschema:"Terms that must match."`
	Exclude string `json:"exclude,omitempty" jsonschema:"Terms that must not match."`
	Group   string `json:"group,omitempty" jsonschema:"Group label for this layer."`
}

// searchChannelFn is the archive search for search_channel.
// Nil until the search leaf is linked; the tool then returns "analyzer search is not linked"
// instead of scanning videos.
// join: assign analyzer.Search(ctx, dbc.Pool, analyzer.Request).
var searchChannelFn func(ctx context.Context, dbc *db.DatabaseConnection, req channelSearchRequest) (any, error)

func searchChannel(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *channelSearchRequest) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *channelSearchRequest) (*mcpsdk.CallToolResult, any, error) {
		if searchChannelFn == nil {
			return nil, nil, errors.New("analyzer search is not linked")
		}
		if args == nil {
			args = &channelSearchRequest{}
		}
		req := *args
		req.Name = strings.TrimSpace(req.Name)
		req.ChannelID = strings.TrimSpace(req.ChannelID)
		req.DateFrom = strings.TrimSpace(req.DateFrom)
		req.DateTo = strings.TrimSpace(req.DateTo)
		req.Layers = append([]channelSearchLayer(nil), args.Layers...)
		req.Formats = append([]string(nil), args.Formats...)
		req.Availability = append([]string(nil), args.Availability...)
		if req.Name == "" && req.ChannelID == "" {
			return nil, nil, errors.New("channel name or channel id is required")
		}
		result, err := searchChannelFn(ctx, dbc, req)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(result)
	}
}
