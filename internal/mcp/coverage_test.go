package mcp

import (
	"context"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCoverageTools(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerCoverageTools(srv, nil)
	names := listedToolDescriptions(t, srv)
	for _, name := range []string{"get_video_coverage", "list_unclipped_backlog", "find_unclipped_moments", "search_unclipped_topics"} {
		if names[name] == "" {
			t.Errorf("tool missing %s", name)
		}
	}
	ctx := withToken(context.Background(), &db.APIToken{})
	for _, a := range []momentArgs{{}, {VideoID: "x", Channel: "y"}, {Channel: "z", Format: "other"}, {Channel: "a", Offset: -1}, {Channel: "b", PageSize: 55}} {
		if _, _, err := coveragePage(ctx, nil, a, "", 0); err == nil {
			t.Errorf("accepted %+v", a)
		}
	}
}
