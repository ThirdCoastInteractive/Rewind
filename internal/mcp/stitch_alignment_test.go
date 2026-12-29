package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchAlignmentStatusReportsClocksWithoutProgress(t *testing.T) {
	selectList := stitch.AlignmentJobSelect
	for _, col := range []string{"j.status", "j.created_at", "j.updated_at"} {
		if !strings.Contains(selectList, col) {
			t.Fatalf("select missing %s: %s", col, selectList)
		}
	}
	if strings.Contains(selectList, "progress") {
		t.Fatalf("progress is not a column: %s", selectList)
	}
	created := time.Date(2026, 10, 12, 15, 4, 5, 0, time.FixedZone("EDT", -4*60*60))
	updated := created.Add(90 * time.Second)
	id := pgtype.UUID{Bytes: uuid.MustParse("77777777-7777-7777-7777-777777777777"), Valid: true}
	payload := stitchAlignmentStatusPayload(stitch.AlignmentJob{
		ID:           id,
		CaptionID:    "cap-1",
		Status:       "processing",
		Language:     "en",
		ModelVersion: "whisperx",
		AlignmentKey: "align-key",
		CreatedAt:    created,
		UpdatedAt:    updated,
		Result:       json.RawMessage(`{"state":"pending"}`),
		Error:        "",
	})
	if _, ok := payload["progress"]; ok {
		t.Fatalf("invented progress: %#v", payload)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		`"status":"processing"`,
		`"created_at":"2026-10-12T19:04:05Z"`,
		`"updated_at":"2026-10-12T19:05:35Z"`,
		`"caption_id":"cap-1"`,
		`"state":"pending"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "progress") {
		t.Fatal(text)
	}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchAlignmentTools(srv, nil)
	desc := listedToolDescriptions(t, srv)["get_stitch_alignment_status"]
	if !strings.Contains(desc, "status") || !strings.Contains(desc, "created_at") || !strings.Contains(desc, "updated_at") || !strings.Contains(desc, "no progress column") {
		t.Fatalf("description=%q", desc)
	}
	fn := getStitchAlignmentStatus(nil)
	if _, _, err := fn(context.Background(), nil, &stitchAlignmentStatusArgs{ProjectID: id.String(), JobID: id.String()}); err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("anon: %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err := fn(ctx, nil, &stitchAlignmentStatusArgs{ProjectID: "nope", JobID: id.String()}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatalf("project: %v", err)
	}
}
