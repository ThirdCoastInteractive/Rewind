package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
)

func TestAutomationHoldToolRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	RegisterAutomationHoldTools(srv, nil)
	desc, ok := listedToolDescriptions(t, srv)["set_video_automation_hold"]
	if !ok {
		t.Fatal("set_video_automation_hold is not registered")
	}
	for _, kind := range ingest.HoldKinds {
		if !strings.Contains(desc, kind.Name) {
			t.Errorf("tool omits hold kind %s", kind.Name)
		}
	}

	lower := strings.ToLower(desc)
	for _, want := range []string{"mcp:write", "dry_run", "assets", "transcribe", "diarize", "all"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("description %q missing %s", desc, want)
		}
	}
}

func TestAutomationHoldDryRunWritesNothing(t *testing.T) {
	ctx := automationHoldWriteCtx()
	store := &memHoldStore{raw: []byte(`{"kinds":["assets"],"reason":"busy","set_by":"ada","set_at":"2020-01-02T03:04:05Z"}`)}
	body, err := applyAutomationHold(ctx, store, &setVideoAutomationHoldArgs{
		VideoID: "11111111-1111-1111-1111-111111111111",
		Kinds:   []string{"transcribe"},
		Reason:  "later",
		DryRun:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if store.saves != 0 || store.loads != 1 {
		t.Fatalf("dry_run loads=%d saves=%d", store.loads, store.saves)
	}
	if body["dry_run"] != true || body["status"] != "would_update" {
		t.Fatalf("body = %#v", body)
	}
	kinds := holdKindsOf(t, body)
	if strings.Join(kinds, ",") != "assets,transcribe" {
		t.Fatalf("preview kinds = %#v", kinds)
	}
	if !ingest.Held(store.raw, "assets") || ingest.Held(store.raw, "transcribe") {
		t.Fatal("dry_run changed the stored document")
	}
}

func TestAutomationHoldClearAndReject(t *testing.T) {
	ctx := automationHoldWriteCtx()
	store := &memHoldStore{raw: []byte(`{"kinds":["assets","diarize"],"reason":"busy","set_by":"ada"}`)}
	body, err := applyAutomationHold(ctx, store, &setVideoAutomationHoldArgs{
		VideoID: "11111111-1111-1111-1111-111111111111",
		Kinds:   []string{"assets"},
		Clear:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if store.saves != 1 {
		t.Fatalf("saves = %d", store.saves)
	}
	if body["status"] != "updated" {
		t.Fatalf("body = %#v", body)
	}
	if ingest.Held(store.saved, "assets") || !ingest.Held(store.saved, "diarize") {
		t.Fatalf("saved = %s", store.saved)
	}

	before := store.saves
	cleared, err := applyAutomationHold(ctx, store, &setVideoAutomationHoldArgs{
		VideoID: "11111111-1111-1111-1111-111111111111",
		Clear:   true,
		DryRun:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if store.saves != before {
		t.Fatal("dry_run clear wrote")
	}
	if len(holdKindsOf(t, cleared)) != 0 {
		t.Fatalf("clear preview = %#v", cleared["automation_hold"])
	}

	loads := store.loads
	_, err = applyAutomationHold(ctx, store, &setVideoAutomationHoldArgs{
		VideoID: "11111111-1111-1111-1111-111111111111",
		Kinds:   []string{"nope"},
	})
	if err == nil || !strings.Contains(err.Error(), `unknown kind "nope"`) {
		t.Fatalf("unknown kind: %v", err)
	}
	if store.loads != loads || store.saves != before {
		t.Fatal("unknown kind touched the store")
	}

	_, err = applyAutomationHold(context.Background(), store, &setVideoAutomationHoldArgs{
		VideoID: "11111111-1111-1111-1111-111111111111",
		Kinds:   []string{"assets"},
	})
	if err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("auth: %v", err)
	}
	if store.loads != loads {
		t.Fatal("unauthenticated call loaded the hold")
	}

	_, err = applyAutomationHold(ctx, poolHoldStore{}, &setVideoAutomationHoldArgs{
		VideoID: "11111111-1111-1111-1111-111111111111",
		Kinds:   []string{"assets"},
		DryRun:  true,
	})
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("nil db dry_run: %v", err)
	}
}

func TestAutomationHoldViewAndAttempts(t *testing.T) {
	raw := []byte(`{"kinds":["assets","all"],"reason":"busy","set_by":"ada","set_at":"2026-10-17T00:00:00Z"}`)
	view := AutomationHoldView(raw)
	if view["assets"] != true || view["transcribe"] != true || view["diarize"] != true || view["all"] != true {
		t.Fatalf("view = %#v", view)
	}
	if strings.Join(view["kinds"].([]string), ",") != "assets,all" {
		t.Fatalf("kinds = %#v", view["kinds"])
	}
	empty := AutomationHoldView(nil)
	if empty["assets"] != false || len(empty["kinds"].([]string)) != 0 {
		t.Fatalf("empty view = %#v", empty)
	}

	attempts := AssetAttemptView(map[string]any{
		"thumbnail":         true,
		"_error_count":      float64(4),
		"_asset_attempts":   map[string]any{"thumbnail": float64(2), "waveform": "1", "_hidden": 9},
		"_asset_last_error": map[string]string{"thumbnail": "ffmpeg failed", "seek": "missing"},
	})
	thumb := attempts["thumbnail"].(map[string]any)
	if thumb["attempts"] != 2 || thumb["last_error"] != "ffmpeg failed" {
		t.Fatalf("thumbnail = %#v", thumb)
	}
	if attempts["waveform"].(map[string]any)["attempts"] != 1 {
		t.Fatalf("waveform = %#v", attempts["waveform"])
	}
	if attempts["seek"].(map[string]any)["last_error"] != "missing" {
		t.Fatalf("seek = %#v", attempts["seek"])
	}
	if _, ok := attempts["_hidden"]; ok {
		t.Fatal("meta key was surfaced")
	}
	if _, ok := attempts["_error_count"]; ok || len(AssetAttemptView(nil)) != 0 {
		t.Fatal("unrelated asset fields leaked")
	}

	payload := map[string]any{"id": "x"}
	AttachAutomationHold(payload, []byte(`{"kinds":["transcribe"]}`), map[string]any{
		"_asset_attempts": map[string]any{"seek": 3},
	})
	hold := payload["automation_hold"].(map[string]any)
	if hold["transcribe"] != true || hold["assets"] != false {
		t.Fatalf("attached hold = %#v", hold)
	}
	got := payload["asset_attempts"].(map[string]any)["seek"].(map[string]any)
	if got["attempts"] != 3 {
		t.Fatalf("attached attempts = %#v", payload["asset_attempts"])
	}
	AttachAutomationHold(nil, raw, nil)
}

func TestPauseAutomationInVideoDetail(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	path := filepath.Join(filepath.Dir(file), "..", "..", "cmd", "web", "templates", "video_detail.templ")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "Pause automation") {
		t.Fatal(`video_detail.templ missing "Pause automation"`)
	}
	for _, want := range []string{`name="kinds"`, `name="clear"`, "/automation-hold"} {
		if !strings.Contains(text, want) {
			t.Fatalf("video_detail.templ missing %s", want)
		}
	}
}

type memHoldStore struct {
	raw     []byte
	saved   []byte
	loads   int
	saves   int
	missing bool
}

func (m *memHoldStore) loadHold(context.Context, pgtype.UUID) ([]byte, error) {
	m.loads++
	if m.missing {
		return nil, fmtError("video not found")
	}
	return append([]byte(nil), m.raw...), nil
}

func (m *memHoldStore) saveHold(_ context.Context, _ pgtype.UUID, raw []byte) error {
	m.saves++
	m.saved = append([]byte(nil), raw...)
	m.raw = append([]byte(nil), raw...)
	return nil
}

func automationHoldWriteCtx() context.Context {
	user := pgtype.UUID{Bytes: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Valid: true}
	return withToken(context.Background(), &db.APIToken{UserID: user, Scopes: []string{"mcp:write"}})
}

func holdKindsOf(t *testing.T, body map[string]any) []string {
	t.Helper()
	hold, _ := body["automation_hold"].(map[string]any)
	kinds, _ := hold["kinds"].([]string)
	if kinds != nil {
		return kinds
	}
	raw, err := json.Marshal(hold["kinds"])
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

type fmtError string

func (e fmtError) Error() string { return string(e) }
