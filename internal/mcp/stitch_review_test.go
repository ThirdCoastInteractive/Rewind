package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestReviewFeedbackDropped(t *testing.T) {
	feedback := reviewFeedbackJSON("dropped", true, 3, "", nil, 9)
	if feedback["status"] != "dropped" {
		t.Fatalf("dropped feedback: %#v", feedback)
	}
	waiting := reviewFeedbackJSON("review", true, 3, "", nil, 9)
	if waiting["status"] != "awaiting_response" {
		t.Fatalf("review feedback: %#v", waiting)
	}
}

func TestStitchReviewTools(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchReviewTools(srv, nil)
	registerEditorial(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "fixture", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"submit_review_batch", "respond_to_revision"} {
		if !strings.Contains(findTool(t, listed.Tools, name).Description, "mcp:write") {
			t.Fatal(name)
		}
	}
	list := findTool(t, listed.Tools, "list_stitch_review")
	if !strings.Contains(list.Description, "mcp:read") || !strings.Contains(list.Description, "YouTube") || !strings.Contains(list.Description, "review_note") || !strings.Contains(list.Description, "review marks") {
		t.Fatalf("list description: %s", list.Description)
	}
	for _, tool := range listed.Tools {
		if tool.Name == "mark_stitch_ready_for_review" || tool.Name == "mark_stitch_ready_for_upload" {
			t.Fatal("only a person may approve a project")
		}
	}
	back := findTool(t, listed.Tools, "return_stitch_from_review")
	if !strings.Contains(back.Description, "mcp:write") || !strings.Contains(back.Description, "your own pending") || !strings.Contains(back.Description, "working") || !strings.Contains(back.Description, "feedback stays") {
		t.Fatalf("return description: %s", back.Description)
	}
	unlock := findTool(t, listed.Tools, "unlock_uploaded_stitch")
	for _, part := range []string{"mcp:write", "YouTube id", "calendar slot", "publish_stitch_youtube", "already working", "not uploaded"} {
		if !strings.Contains(unlock.Description, part) {
			t.Fatalf("unlock description missing %q: %s", part, unlock.Description)
		}
	}
	if _, listed := liveMCPToolAllowlist()["unlock_uploaded_stitch"]; !listed {
		t.Fatal("unlock is missing from the live allowlist")
	}
	project := &stitchProjectIDArgs{ProjectID: "00000000-0000-0000-0000-000000000001"}
	if _, _, err = returnStitchFromReview(nil)(context.Background(), nil, project); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("return without a token: %v", err)
	}
	read := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err = returnStitchFromReview(nil)(read, nil, project); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("return with read scope: %v", err)
	}
	write := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Scopes: []string{"mcp:write"}})
	if _, _, err = returnStitchFromReview(nil)(write, nil, project); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("withdrawal without a database: %v", err)
	}
	if _, _, err = unlockUploadedStitch(nil)(context.Background(), nil, project); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("unlock without a token: %v", err)
	}
	if _, _, err = unlockUploadedStitch(nil)(read, nil, project); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("unlock with read scope: %v", err)
	}
	if _, _, err = unlockUploadedStitch(nil)(write, nil, &stitchProjectIDArgs{ProjectID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatalf("unlock project id: %v", err)
	}
	if _, _, err = unlockUploadedStitch(nil)(write, nil, project); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unlock without a database: %v", err)
	}
	if _, _, err = listStitchReview(nil)(context.Background(), nil, &struct{}{}); err == nil || !strings.Contains(err.Error(), "mcp:read") {
		t.Fatalf("list without a token: %v", err)
	}
}
