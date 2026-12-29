package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// Only known resource identifiers enter the journal. Prompts, transcripts,
// credentials, arbitrary results and raw error messages never enter it.
func activityResources(value any) map[string]string {
	raw, _ := json.Marshal(value)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	out := map[string]string{}
	for _, key := range []string{"video_id", "project_id", "export_id", "job_id", "person_id", "clip_id", "parent_project_id"} {
		var id string
		if json.Unmarshal(fields[key], &id) == nil {
			if _, err := uuid.Parse(id); err == nil {
				out[key] = id
			}
		}
	}
	var policies []struct {
		ID       string `json:"page_id"`
		Revision int32  `json:"revision"`
	}
	if json.Unmarshal(fields["policy_pages"], &policies) == nil {
		for i, p := range policies {
			if i >= 40 {
				break
			}
			if activityPolicyID.MatchString(p.ID) && p.Revision > 0 {
				out["policy:"+p.ID] = strconv.Itoa(int(p.Revision))
			}
		}
	}
	return out
}

var activityPolicyID = regexp.MustCompile(`^(clipping|creator|channel|docs)/[a-z0-9/_-]{1,160}$`)

// activityResultStatus records resource ids from a tool result.
// A protocol error arrives as a typed nil *CallToolResult inside the Result
// interface. The type assert succeeds, and reading IsError would panic the process.
func activityResultStatus(status string, result mcpsdk.Result, resources map[string]string) string {
	r, ok := result.(*mcpsdk.CallToolResult)
	if !ok || r == nil {
		return status
	}
	if r.IsError {
		status = "failed"
	}
	for k, v := range activityResources(r.StructuredContent) {
		resources[k] = v
	}
	if activityFailed(r.StructuredContent) {
		status = "failed"
	}
	for _, c := range r.Content {
		t, ok := c.(*mcpsdk.TextContent)
		if !ok || t == nil {
			continue
		}
		var v any
		if len(t.Text) < 65536 && json.Unmarshal([]byte(t.Text), &v) == nil {
			if activityFailed(v) {
				status = "failed"
			}
			for k, id := range activityResources(v) {
				resources[k] = id
			}
		}
	}
	return status
}

func activityFailed(value any) bool {
	raw, _ := json.Marshal(value)
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(raw, &obj)
	var message string
	if json.Unmarshal(obj["error"], &message) == nil && message != "" {
		return true
	}
	var status string
	_ = json.Unmarshal(obj["status"], &status)
	return status == "failed" || status == "error"
}

func activityMiddleware(dbc *db.DatabaseConnection) mcpsdk.Middleware {
	return func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, request mcpsdk.Request) (result mcpsdk.Result, err error) {
			defer func() {
				if rec := recover(); rec != nil {
					slog.Error("MCP tool call panicked", "method", method, "panic", rec, "stack", string(debug.Stack()))
					result = nil
					err = fmt.Errorf("internal error")
				}
			}()
			call, ok := request.(*mcpsdk.CallToolRequest)
			if !ok || method != "tools/call" || dbc == nil {
				return next(ctx, method, request)
			}
			actor := ActorFrom(ctx)
			if !actor.UserID.Valid || actor.SessionID == "" {
				return next(ctx, method, request)
			}
			tenant, _, err := workspaceTenant(ctx)
			if err != nil {
				return nil, err
			}
			client := []rune(strings.TrimSpace(actor.ClientName))
			if len(client) > 120 {
				client = client[:120]
			}
			tag, err := sqlcQueries(dbc).ActivityActivityMiddlewareArgs(ctx, actor.SessionID, actor.UserID, tenant, string(client))
			if err != nil {
				slog.Warn("MCP activity session unavailable", "error", err)
				return next(ctx, method, request)
			}
			if tag == 0 {
				return nil, fmt.Errorf("MCP session belongs to a different identity or workspace; reconnect")
			}
			id := uuid.NewString()
			started := time.Now()
			defer func() {
				finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				_, _ = dbc.Exec(finalCtx, "UPDATE agent_activity_sessions SET last_seen_at=now(),active_calls=greatest(0,active_calls-1) WHERE id=$1", actor.SessionID)
			}()
			resources := activityResources(call.Params.Arguments)
			emit := func(status string, elapsed int64) {
				journalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				raw, _ := json.Marshal(resources)
				if _, err := dbc.Exec(journalCtx, `INSERT INTO agent_activity_events(session_id,call_id,tool,status,duration_ms,resources,profile) SELECT id,$2,$3,$4,$5,$6,profile FROM agent_activity_sessions WHERE id=$1 AND user_id=$7 AND tenant_id IS NOT DISTINCT FROM $8::uuid`, actor.SessionID, id, call.Params.Name, status, elapsed, raw, actor.UserID, tenant); err != nil {
					slog.Warn("MCP activity event unavailable", "tool", call.Params.Name, "error", err)
				}
			}
			emit("started", 0)
			done := make(chan struct{})
			defer close(done)
			go func() {
				ticker := time.NewTicker(15 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-done:
						return
					case <-ctx.Done():
						return
					case <-ticker.C:
						_, _ = dbc.Exec(ctx, "UPDATE agent_activity_sessions SET last_seen_at=now() WHERE id=$1", actor.SessionID)
					}
				}
			}()
			result, err = next(ctx, method, request)
			status := "completed"
			if err != nil {
				status = "failed"
			}
			status = activityResultStatus(status, result, resources)
			if ctx.Err() != nil {
				status = "interrupted"
			}
			emit(status, time.Since(started).Milliseconds())
			return result, err
		}
	}
}
