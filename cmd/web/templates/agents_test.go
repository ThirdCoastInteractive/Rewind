package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAgentsSelectionAndActiveCall(t *testing.T) {
	var out bytes.Buffer
	v := ActivityView{Session: "session-b", Status: "failed", Sessions: []ActivitySession{{ID: "session-a", Client: "first"}, {ID: "session-b", Client: "second", State: "running", CurrentTool: "stitch_export", ElapsedMS: 12500}}}
	if err := AgentsPage("tester", v).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if strings.Contains(html, `value="session-a" selected`) || !strings.Contains(html, `value="session-b" selected`) {
		t.Fatal("wrong session selected")
	}
	if !strings.Contains(html, "12.5s elapsed") || !strings.Contains(html, "stitch_export") {
		t.Fatal("active call missing")
	}
	if strings.Contains(html, `value="completed" selected`) || !strings.Contains(html, `value="failed" selected`) {
		t.Fatal("wrong outcome selected")
	}
}

func TestAgentNamesTasksAndEscaping(t *testing.T) {
	var out bytes.Buffer
	v := ActivityView{Sessions: []ActivitySession{{ID: "one", Client: "codex", State: "idle", Profile: ActivityProfile{Name: "KC editor", Description: "Clip selection", CurrentTask: "Reviewing reactions", State: "working"}}}, Events: []ActivityEvent{{Session: "one", Tool: "get_video", Profile: ActivityProfile{Name: "Earlier name", CurrentTask: "<script>alert(1)</script>"}}}}
	if err := AgentsActivity(v).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, text := range []string{"KC editor", "Clip selection", "Reviewing reactions", "Agent-reported: working", "Observed: idle", "Earlier name", "&lt;script&gt;"} {
		if !strings.Contains(html, text) {
			t.Fatalf("missing %s", text)
		}
	}
	if strings.Contains(html, "<script>alert") {
		t.Fatal("profile text injected HTML")
	}
}
