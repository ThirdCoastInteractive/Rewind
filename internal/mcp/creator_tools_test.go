package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/creatorlink"
	"thirdcoast.systems/rewind/internal/creators"
)

func TestCreatorSnapshotDTORequiresUniqueIDsAndVersions(t *testing.T) {
	valid := creatorSnapshotArgs{ID: "00000000-0000-4000-8000-000000000001", UpdatedAt: "2026-01-02T03:04:05Z"}
	got, err := validateExpectedChannels([]creatorSnapshotArgs{valid})
	if err != nil || len(got) != 1 || got[0].ID != valid.ID || got[0].UpdatedAt != valid.UpdatedAt {
		t.Fatalf("validated snapshots = %#v, %v", got, err)
	}
	if _, err := validateExpectedChannels([]creatorSnapshotArgs{valid, valid}); err == nil {
		t.Fatal("duplicate channel snapshot accepted")
	}
	missingVersion := valid
	missingVersion.UpdatedAt = ""
	if _, err := validateExpectedChannels([]creatorSnapshotArgs{missingVersion}); err == nil {
		t.Fatal("snapshot without updated_at accepted")
	}
}

func TestCreatorMutationToolsRegisteredWithReadThenWriteGuidance(t *testing.T) {
	ctx := context.Background()
	srv := newServer(nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	descriptions := map[string]string{}
	toolSchemas := map[string]map[string]any{}
	for _, tool := range listed.Tools {
		descriptions[tool.Name] = tool.Description
		if tool.Name == "create_creator" {
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var schema map[string]any
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			toolSchemas[tool.Name] = schema
		}
	}
	for _, name := range []string{"add_creator_channels", "remove_creator_channels"} {
		if !strings.Contains(descriptions[name], "dry_run") || !strings.Contains(descriptions[name], "get_creator") || !strings.Contains(descriptions[name], "mcp:write") {
			t.Fatalf("%s description=%q", name, descriptions[name])
		}
	}
	for _, name := range []string{"create_creator", "link_channel_to_creator", "rename_creator"} {
		if !strings.Contains(descriptions[name], "updated_at") {
			t.Fatalf("%s description=%q", name, descriptions[name])
		}
	}
	createSchema := toolSchemas["create_creator"]
	properties := createSchema["properties"].(map[string]any)
	for _, field := range []string{"channel_ids", "expected_channels"} {
		if _, ok := properties[field]; !ok {
			t.Fatalf("create_creator schema omits %s property", field)
		}
	}
	for _, required := range createSchema["required"].([]any) {
		if required == "channel_ids" || required == "expected_channels" {
			t.Fatalf("create_creator schema incorrectly requires %s", required)
		}
	}
}

func TestCreatorExpectedChannelIDsMustMatchSetExactly(t *testing.T) {
	one := creators.Selection{ID: "one", CreatorID: "group", UpdatedAt: "v1"}
	two := creators.Selection{ID: "two", UpdatedAt: "v2"}
	current := []creators.Channel{{ID: "one", CreatorID: "group", UpdatedAt: "v1"}, {ID: "two", UpdatedAt: "v2"}}
	if !expectedMatchesChannels([]creators.Selection{one, two}, current) {
		t.Fatal("same complete snapshots did not match")
	}
	if expectedMatchesChannels([]creators.Selection{one}, current) {
		t.Fatal("partial snapshots matched the complete candidate")
	}
	changed := append([]creators.Channel(nil), current...)
	changed[1].CreatorID = "other-group"
	if expectedMatchesChannels([]creators.Selection{one, two}, changed) {
		t.Fatal("changed membership snapshot matched")
	}
}

func TestExactCreatorSuggestionJSONContainsReviewSnapshots(t *testing.T) {
	candidate := creatorlink.Candidate{
		Key: "exact:one,two", Name: "Example", Reason: "matching exact handle", CreatorID: "group",
		Channels: []creators.Channel{{ID: "one", CreatorID: "group", Name: "Example", Platform: "youtube", Handle: "@example", UpdatedAt: "v1"}},
	}
	got := exactCandidateJSON(candidate)
	if got["key"] != candidate.Key || got["name"] != candidate.Name || got["creator_id"] != candidate.CreatorID {
		t.Fatalf("candidate review fields = %#v", got)
	}
	channels, ok := got["channels"].([]map[string]any)
	if !ok || len(channels) != 1 || channels[0]["id"] != "one" || channels[0]["updated_at"] != "v1" {
		t.Fatalf("candidate snapshots = %#v", got["channels"])
	}
}
