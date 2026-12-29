package mcp

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestSearchChannelToolName(t *testing.T) {
	if searchChannelTool == nil {
		t.Fatal("searchChannelTool is nil")
	}
	if searchChannelTool.Name != "search_channel" {
		t.Fatalf("tool name %q", searchChannelTool.Name)
	}
}

func TestSearchChannelUnlinked(t *testing.T) {
	prev := searchChannelFn
	t.Cleanup(func() { searchChannelFn = prev })
	searchChannelFn = nil
	_, _, err := searchChannel(nil)(context.Background(), nil, &channelSearchRequest{Name: "TheQuartering"})
	if err == nil || err.Error() != "analyzer search is not linked" {
		t.Fatalf("err %v", err)
	}
}

func TestSearchChannelPassesFilters(t *testing.T) {
	prev := searchChannelFn
	t.Cleanup(func() { searchChannelFn = prev })
	var got channelSearchRequest
	var gotDB *db.DatabaseConnection
	searchChannelFn = func(ctx context.Context, dbc *db.DatabaseConnection, req channelSearchRequest) (any, error) {
		got = req
		gotDB = dbc
		return map[string]any{"ok": true}, nil
	}
	dbc := &db.DatabaseConnection{}
	_, _, err := searchChannel(dbc)(context.Background(), nil, &channelSearchRequest{
		Name:      "TheQuartering",
		ChannelID: "abc",
		Layers: []channelSearchLayer{{
			Scope: "transcript", Query: "flock", Exclude: "ad", Group: "1",
		}},
		DateFrom:     "2020-01-01",
		DateTo:       "2024-01-01",
		Formats:      []string{"video", "short"},
		Availability: []string{"public"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotDB != dbc {
		t.Fatal("database connection was not passed through")
	}
	if got.Name != "TheQuartering" || got.ChannelID != "abc" || got.DateFrom != "2020-01-01" || got.DateTo != "2024-01-01" {
		t.Fatalf("request %#v", got)
	}
	if len(got.Layers) != 1 || got.Layers[0].Scope != "transcript" || got.Layers[0].Query != "flock" || got.Layers[0].Exclude != "ad" || got.Layers[0].Group != "1" {
		t.Fatalf("layers %#v", got.Layers)
	}
	if strings.Join(got.Formats, ",") != "video,short" || strings.Join(got.Availability, ",") != "public" {
		t.Fatalf("formats %#v availability %#v", got.Formats, got.Availability)
	}

	called := false
	searchChannelFn = func(context.Context, *db.DatabaseConnection, channelSearchRequest) (any, error) {
		called = true
		return nil, nil
	}
	_, _, err = searchChannel(dbc)(context.Background(), nil, &channelSearchRequest{})
	if err == nil || called {
		t.Fatalf("err %v called %v", err, called)
	}
}
