package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestDeleteStitchRenderJobCancel(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	const id = "11111111-1111-1111-1111-111111111111"
	if strings.Contains(deleteStitchRenderJobDescription, "no cancel status") || strings.Contains(deleteStitchRenderJobDescription, "job_cancel_unavailable") {
		t.Fatal(deleteStitchRenderJobDescription)
	}
	cancelStitchRenderJobSQL := movedQuery(t, "cancelStitchRenderJobSQL")
	if strings.Contains(strings.ToLower(cancelStitchRenderJobSQL), "delete") || strings.Contains(cancelStitchRenderJobSQL, "videos") {
		t.Fatal(cancelStitchRenderJobSQL)
	}
	if !strings.Contains(cancelStitchRenderJobSQL, "status = 'cancelled'") || !strings.Contains(cancelStitchRenderJobSQL, "'queued'") || !strings.Contains(cancelStitchRenderJobSQL, "'processing'") {
		t.Fatal(cancelStitchRenderJobSQL)
	}

	loaded := false
	if _, _, err := runDeleteStitchRenderJob(ctx, &deleteJobArgs{JobID: "bogus", ConfirmToken: "delete"}, func(context.Context, pgtype.UUID) (string, error) {
		loaded = true
		return "", nil
	}, nil); err == nil || !strings.Contains(err.Error(), "invalid uuid") || loaded {
		t.Fatal(err)
	}

	writes := 0
	if _, _, err := runDeleteStitchRenderJob(ctx, &deleteJobArgs{JobID: id, ConfirmToken: "delete"}, func(context.Context, pgtype.UUID) (string, error) {
		return "", pgx.ErrNoRows
	}, func(context.Context, pgtype.UUID) error {
		writes++
		return nil
	}); err == nil || err.Error() != "not found" || writes != 0 {
		t.Fatalf("bogus id: err=%v writes=%d", err, writes)
	}

	view, write, err := stitchRenderCancelView(id, "queued", true)
	if err != nil || write || view["status"] != "would_cancel" || view["dry_run"] != true || view["state"] != "queued" || view["job_id"] != id {
		t.Fatalf("decision write=%v err=%v view=%v", write, err, view)
	}
	res, _, err := runDeleteStitchRenderJob(ctx, &deleteJobArgs{JobID: id, DryRun: true}, func(context.Context, pgtype.UUID) (string, error) {
		return "queued", nil
	}, func(context.Context, pgtype.UUID) error {
		writes++
		return nil
	})
	if err != nil || writes != 0 {
		t.Fatalf("dry_run write err=%v writes=%d", err, writes)
	}
	got := toolObject(t, res)
	if got["status"] != "would_cancel" || got["dry_run"] != true || got["state"] != "queued" || got["job_id"] != id {
		t.Fatalf("%v", got)
	}

	res, _, err = runDeleteStitchRenderJob(ctx, &deleteJobArgs{JobID: id, ConfirmToken: "delete"}, func(context.Context, pgtype.UUID) (string, error) {
		return "processing", nil
	}, func(context.Context, pgtype.UUID) error {
		writes++
		return nil
	})
	if err != nil || writes != 1 {
		t.Fatalf("cancel err=%v writes=%d", err, writes)
	}
	got = toolObject(t, res)
	if got["status"] != "cancelled" || got["job_id"] != id || got["previous_state"] != "processing" {
		t.Fatalf("%v", got)
	}
	if _, _, err = runDeleteStitchRenderJob(ctx, &deleteJobArgs{JobID: id, ConfirmToken: "delete"}, func(context.Context, pgtype.UUID) (string, error) {
		return "ready", nil
	}, func(context.Context, pgtype.UUID) error {
		t.Fatal("ready job was written")
		return nil
	}); err == nil || !strings.Contains(err.Error(), "not cancellable") {
		t.Fatal(err)
	}
	if _, _, err = runDeleteStitchRenderJob(ctx, &deleteJobArgs{JobID: id, DryRun: true}, func(context.Context, pgtype.UUID) (string, error) {
		return "error", nil
	}, nil); err == nil || !strings.Contains(err.Error(), "not cancellable") {
		t.Fatal(err)
	}
}

func toolObject(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("%T", res.Content[0])
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(text.Text), &got); err != nil {
		t.Fatal(err)
	}
	return got
}
