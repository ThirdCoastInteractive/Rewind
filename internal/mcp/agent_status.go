package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

// AgentStatusInstructions tells native and built-in clients how to label their work.
const AgentStatusInstructions = " At the start of a task, call set_agent_status with your name, role description, and current task. Update current_task and state when the task changes, waits, or finishes. Report observable work only; never include credentials or private reasoning."

type agentStatusArgs struct {
	Name        *string `json:"name,omitempty" jsonschema:"Human-readable agent name, 1 to 80 characters. Choose a useful name such as KC clip editor."`
	Description *string `json:"description,omitempty" jsonschema:"Your role in this session, at most 240 characters. Empty clears it."`
	CurrentTask *string `json:"current_task,omitempty" jsonschema:"Short public summary of what you are doing, at most 500 characters. Empty clears it. Never include credentials or private reasoning."`
	State       *string `json:"state,omitempty" jsonschema:"Self-reported state: working, waiting, or finished. This does not control jobs or prove completion."`
}

var profileCredentials = regexp.MustCompile(`(?i)(bearer\s+\S+|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|secret)\s*[:=]\s*\S+|(?:sk-|ghp_|github_pat_)[a-z0-9_-]{12,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|[a-z]+://[^\s/]+:[^\s/]+@)`)

func agentStatusPatch(in *agentStatusArgs) (map[string]string, error) {
	patch := map[string]string{}
	for _, field := range []struct {
		name  string
		value *string
		limit int
	}{
		{"name", in.Name, 80}, {"description", in.Description, 240}, {"current_task", in.CurrentTask, 500}, {"state", in.State, 16},
	} {
		if field.value == nil {
			continue
		}
		v := strings.TrimSpace(*field.value)
		if !utf8.ValidString(v) || utf8.RuneCountInString(v) > field.limit {
			return nil, fmt.Errorf("%s must be valid text of at most %d characters", field.name, field.limit)
		}
		if strings.ContainsFunc(v, unicode.IsControl) {
			return nil, fmt.Errorf("%s must be a single line without control characters", field.name)
		}
		if profileCredentials.MatchString(v) {
			return nil, fmt.Errorf("%s appears to contain credentials; provide a public summary without secrets", field.name)
		}
		if field.name == "name" && v == "" {
			return nil, fmt.Errorf("name must not be empty")
		}
		if field.name == "state" && v != "working" && v != "waiting" && v != "finished" {
			return nil, fmt.Errorf("state must be working, waiting, or finished")
		}
		patch[field.name] = v
	}
	if len(patch) == 0 {
		return nil, fmt.Errorf("provide name, description, current_task, or state")
	}
	return patch, nil
}

func setAgentStatus(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *agentStatusArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *agentStatusArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		a := ActorFrom(ctx)
		if !a.UserID.Valid || a.SessionID == "" {
			return nil, nil, fmt.Errorf("authenticated MCP session required")
		}
		patch, err := agentStatusPatch(in)
		if err != nil {
			return nil, nil, err
		}
		tenant, _, err := workspaceTenant(ctx)
		if err != nil {
			return nil, nil, err
		}
		raw, _ := json.Marshal(patch)
		var profile json.RawMessage
		err = func() error {
			v, err := sqlcQueries(dbc).AgentStatusSetAgentStatusArgs(ctx, raw, a.SessionID, a.UserID, tenant)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&profile, v); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			return nil, nil, fmt.Errorf("could not update this authenticated session's status: %w", err)
		}
		return jsonResult(map[string]any{"session_id": a.SessionID, "profile": profile, "status": "saved", "self_reported": true})
	}
}
