package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/calendar"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/toolerr"
)

func TestCalendarToolsRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	RegisterCalendarTools(srv, nil)
	got := listedToolDescriptions(t, srv)
	want := []string{
		"get_calendar",
		"find_open_slots",
		"assign_project_to_slot",
		"reschedule_item",
		"unassign_item",
		"get_upload_quota",
		"list_unscheduled_approved",
		"get_cadence_rules",
		"set_cadence_rules",
		"get_collab_feed",
		"get_calendar_flags",
		"claim_flag",
		"resolve_flag",
		"dismiss_flag",
		"create_flag",
		"list_feedback",
		"reply_feedback",
		"ack_feedback",
		"create_feedback",
		"resolve_feedback",
		"set_item_lock",
		"set_slot_lock",
		"get_activity",
		"list_series",
		"get_series",
		"get_series_needs",
		"list_series_candidates",
		"create_series",
		"update_series",
		"confirm_series",
		"set_series_state",
		"set_series_lock",
		"skip_occurrence",
		"edit_occurrence",
		"fill_occurrence",
		"unfill_occurrence",
	}
	if len(got) != len(want) {
		names := make([]string, 0, len(got))
		for name := range got {
			names = append(names, name)
		}
		t.Fatalf("tool count %d, want %d: %v", len(got), len(want), names)
	}
	for _, name := range want {
		if _, ok := got[name]; !ok {
			t.Errorf("missing tool %s", name)
		}
	}
}

func TestCodedErrorResult(t *testing.T) {
	res, out, err := codedErrorResult(nil)
	if res != nil || out != nil || err != nil {
		t.Fatalf("nil error: result=%v out=%v err=%v", res, out, err)
	}

	plain := fmt.Errorf("database is required")
	res, out, err = codedErrorResult(plain)
	if res != nil || out != nil || !errors.Is(err, plain) {
		t.Fatalf("plain error: result=%v out=%v err=%v", res, out, err)
	}

	locked := toolResultBody(t, toolerr.New("LOCKED", "published or scheduled"))
	if locked["resets_at"] != nil || locked["current"] != nil {
		t.Fatalf("locked payload %#v", locked)
	}
	errObj := locked["error"].(map[string]any)
	if errObj["code"] != "LOCKED" || errObj["message"] != "published or scheduled" {
		t.Fatalf("locked error %#v", errObj)
	}

	quota := toolerr.New("QUOTA_EXCEEDED", "daily upload limit")
	quota.Current = map[string]any{"resets_at": "2026-11-04T07:00:00Z"}
	body := toolResultBody(t, quota)
	if body["resets_at"] != "2026-11-04T07:00:00Z" {
		t.Fatalf("resets_at %#v", body["resets_at"])
	}
	current, _ := body["current"].(map[string]any)
	if current["resets_at"] != "2026-11-04T07:00:00Z" {
		t.Fatalf("current %#v", body["current"])
	}

	asText := toolerr.New("QUOTA_EXCEEDED", "daily upload limit")
	asText.Current = "2026-11-04T08:00:00Z"
	body = toolResultBody(t, asText)
	if body["resets_at"] != "2026-11-04T08:00:00Z" || body["current"] != "2026-11-04T08:00:00Z" {
		t.Fatalf("string current %#v", body)
	}

	conflict := toolerr.New("CONFLICT", "version mismatch")
	conflict.Current = map[string]any{"id": "item-1", "version": float64(4)}
	body = toolResultBody(t, fmt.Errorf("read again: %w", conflict))
	errObj = body["error"].(map[string]any)
	if errObj["code"] != "CONFLICT" {
		t.Fatalf("wrapped code %#v", errObj)
	}
	current, _ = body["current"].(map[string]any)
	if current["id"] != "item-1" || current["version"] != float64(4) {
		t.Fatalf("wrapped current %#v", body["current"])
	}
}

func TestDuplicateStopResult(t *testing.T) {
	dup := toolerr.WithCurrent(toolerr.New("DUPLICATE", "overlaps a posted upload"), map[string]any{
		"duplicate_of": "proj-1",
	})
	agentCtx := withToken(context.Background(), &db.APIToken{Name: "grok"})
	res, out, callErr, ok := calendarDuplicateResult(agentCtx, calendar.Human("henry"), dup)
	if !ok || callErr != nil || out != nil {
		t.Fatalf("agent duplicate: ok=%v err=%v out=%v", ok, callErr, out)
	}
	if res == nil || res.IsError {
		t.Fatalf("agent duplicate result %#v", res)
	}
	body := textResultBody(t, res)
	if body["state"] != "duplicate" || body["allowed_action"] != "stop" || body["retryable"] != false {
		t.Fatalf("body %#v", body)
	}
	if body["message"] != "overlaps a posted upload" {
		t.Fatalf("message %#v", body["message"])
	}
	current, _ := body["current"].(map[string]any)
	if current["duplicate_of"] != "proj-1" {
		t.Fatalf("current %#v", body["current"])
	}

	plain := toolerr.New("DUPLICATE", "overlaps a posted upload")
	res, _, callErr, ok = calendarDuplicateResult(agentCtx, calendar.Agent("clipper"), plain)
	if !ok || callErr != nil || res == nil || res.IsError {
		t.Fatalf("agent without current: ok=%v err=%v res=%v", ok, callErr, res)
	}
	body = textResultBody(t, res)
	if _, present := body["current"]; present {
		t.Fatalf("current should be omitted: %#v", body)
	}

	if _, _, _, ok = calendarDuplicateResult(context.Background(), calendar.Human("henry"), dup); ok {
		t.Fatal("a human who is not an agent token should keep the coded DUPLICATE error")
	}
	coded, _, err := codedErrorResult(dup)
	if err != nil || coded == nil || !coded.IsError {
		t.Fatalf("coded duplicate: res=%v err=%v", coded, err)
	}
	if _, _, _, ok = calendarDuplicateResult(agentCtx, calendar.Human("henry"), toolerr.New("LOCKED", "published")); ok {
		t.Fatal("non-duplicate should stay a coded error")
	}
}

func TestAssignForceIgnoredForAgent(t *testing.T) {
	human := calendar.Human("henry")
	agentCtx := withToken(context.Background(), &db.APIToken{Name: "grok"})
	if assignForce(agentCtx, human, true) {
		t.Fatal("an agent token must not keep force")
	}
	if !assignForce(context.Background(), human, true) {
		t.Fatal("a human without an agent token keeps force")
	}
	if assignForce(context.Background(), calendar.Agent("clipper"), true) {
		t.Fatal("an agent actor must not keep force")
	}
	if assignForce(context.Background(), human, false) {
		t.Fatal("force false stays false")
	}
}

func textResultBody(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || len(res.Content) != 1 {
		t.Fatalf("content %#v", res)
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("content type %T", res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func toolResultBody(t *testing.T, err error) map[string]any {
	t.Helper()
	res, out, callErr := codedErrorResult(err)
	if callErr != nil {
		t.Fatalf("coded error returned %v", callErr)
	}
	if out != nil {
		t.Fatalf("structured out %#v", out)
	}
	if res == nil || !res.IsError {
		t.Fatal("expected IsError result")
	}
	if len(res.Content) != 1 {
		t.Fatalf("content %#v", res.Content)
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("content type %T", res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatal(err)
	}
	return body
}
