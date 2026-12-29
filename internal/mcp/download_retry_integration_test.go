//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRetryDownloadMCP(t *testing.T) {
	ctx := context.Background()
	dbc := exportQueueIntegrationDB(t, ctx)
	newSession := func() (*mcpsdk.ClientSession, pgtype.UUID) {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$2,'fixture',true)", id, id.String()); err != nil {
			t.Fatal(err)
		}
		session, err := LocalSession(ctx, dbc, id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { session.Close() })
		return session, id
	}
	owner, ownerID := newSession()
	other, _ := newSession()
	jobID := uuid.NewString()
	if _, err := dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,status,attempts,last_error)
		VALUES($1,'https://example.invalid/video',$2,'failed',2,'old error')`, jobID, ownerID); err != nil {
		t.Fatal(err)
	}
	params := &mcpsdk.CallToolParams{Name: "retry_download", Arguments: map[string]any{"job_id": jobID}}
	result, err := other.CallTool(ctx, params)
	if err != nil || !result.IsError {
		t.Fatalf("foreign retry: %+v, %v", result, err)
	}
	type response struct {
		result *mcpsdk.CallToolResult
		err    error
	}
	responses := make(chan response, 2)
	for range 2 {
		go func() {
			res, err := owner.CallTool(ctx, params)
			responses <- response{res, err}
		}()
	}
	retries := 0
	for range 2 {
		r := <-responses
		if r.err != nil || r.result.IsError {
			t.Fatalf("owner retry: %+v, %v", r.result, r.err)
		}
		var out struct {
			JobID   string `json:"job_id"`
			Status  string
			Retried bool
		}
		if err := json.Unmarshal([]byte(r.result.Content[0].(*mcpsdk.TextContent).Text), &out); err != nil {
			t.Fatal(err)
		}
		if out.Status != "queued" || out.JobID != jobID {
			t.Fatalf("unexpected result: %+v", out)
		}
		if out.Retried {
			retries++
		}
	}
	if retries != 1 {
		t.Fatalf("concurrent calls requeued the job %d times", retries)
	}
	for _, state := range []struct{ kind, status string }{{"video", "succeeded"}, {"video", "cancelled"}, {"assets", "failed"}, {"comments", "failed"}} {
		if _, err := dbc.Exec(ctx, "UPDATE download_jobs SET kind=$2,status=$3 WHERE id=$1", jobID, state.kind, state.status); err != nil {
			t.Fatal(err)
		}
		result, err := owner.CallTool(ctx, params)
		if err != nil || !result.IsError {
			t.Fatalf("retry for %+v: %+v, %v", state, result, err)
		}
	}
}
