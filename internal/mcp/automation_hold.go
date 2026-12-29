package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
)

// RegisterAutomationHoldTools registers set_video_automation_hold.
// The orchestrator calls this from server setup; this file does not edit server.go.
func RegisterAutomationHoldTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	var kinds []string
	for _, k := range ingest.HoldKinds {
		kinds = append(kinds, k.Name)
	}
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_video_automation_hold",
		Description: "Pause or resume automatic work on one archived video. Supported kinds: " + strings.Join(kinds, ", ") + ". clear removes the listed kinds, or every kind when kinds is empty or contains all. dry_run previews the next document and does not write. Requires mcp:write.",
	}, setVideoAutomationHold(dbc))
}

type setVideoAutomationHoldArgs struct {
	VideoID string   `json:"video_id" jsonschema:"Archived video UUID"`
	Kinds   []string `json:"kinds,omitempty" jsonschema:"Kinds to pause or resume, as listed in the tool description"`
	Reason  string   `json:"reason,omitempty" jsonschema:"Why automation is paused"`
	Clear   bool     `json:"clear,omitempty" jsonschema:"Remove the listed kinds. Empty kinds or all clears every kind."`
	DryRun  bool     `json:"dry_run,omitempty" jsonschema:"Preview the next hold document and do not write"`
}

type automationHoldStore interface {
	loadHold(ctx context.Context, id pgtype.UUID) ([]byte, error)
	saveHold(ctx context.Context, id pgtype.UUID, raw []byte) error
}

type poolHoldStore struct {
	dbc *db.DatabaseConnection
}

func (s poolHoldStore) loadHold(ctx context.Context, id pgtype.UUID) ([]byte, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	var raw []byte
	err := func() error {
		v, err := sqlcQueries(s.dbc).AutomationHoldLoadHoldArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, fmt.Errorf("video not found")
		}
		return nil, err
	}
	return raw, nil
}

func (s poolHoldStore) saveHold(ctx context.Context, id pgtype.UUID, raw []byte) error {
	if err := s.ready(); err != nil {
		return err
	}
	tag, err := sqlcQueries(s.dbc).AutomationHoldSaveHoldArgs(ctx, id, string(raw))
	if err != nil {
		return err
	}
	if tag == 0 {
		return fmt.Errorf("video not found")
	}
	return nil
}

func (s poolHoldStore) ready() error {
	if s.dbc == nil || s.dbc.Pool == nil {
		return fmt.Errorf("database unavailable")
	}
	return nil
}

// loadHoldRaw reads videos.automation_hold. A missing column is an empty hold.
func loadHoldRaw(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) ([]byte, error) {
	raw, err := (poolHoldStore{dbc: dbc}).loadHold(ctx, id)
	if undefinedColumn(err) {
		return nil, nil
	}
	return raw, err
}

func undefinedColumn(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42703"
}

func setVideoAutomationHold(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setVideoAutomationHoldArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *setVideoAutomationHoldArgs) (*mcpsdk.CallToolResult, any, error) {
		body, err := applyAutomationHold(ctx, poolHoldStore{dbc: dbc}, in)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func applyAutomationHold(ctx context.Context, store automationHoldStore, in *setVideoAutomationHoldArgs) (map[string]any, error) {
	if err := requireWrite(ctx); err != nil {
		return nil, err
	}
	if in == nil {
		return nil, fmt.Errorf("arguments are required")
	}
	if strings.TrimSpace(in.VideoID) == "" {
		return nil, fmt.Errorf("video_id is required")
	}
	id, err := parseUUID(in.VideoID)
	if err != nil {
		return nil, err
	}
	// Reject unknown kinds before any read or write.
	if _, err := ingest.BuildHold([]byte("{}"), in.Kinds, in.Reason, "check", in.Clear); err != nil {
		return nil, err
	}
	if store == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	prev, err := store.loadHold(ctx, id)
	if err != nil {
		return nil, err
	}
	next, err := ingest.BuildHold(prev, in.Kinds, in.Reason, automationHoldActor(ctx), in.Clear)
	if err != nil {
		return nil, err
	}
	view := AutomationHoldView(next)
	if in.DryRun {
		return dryRunBody("would_update", map[string]any{
			"video_id":        uuidString(id),
			"clear":           in.Clear,
			"automation_hold": view,
		}), nil
	}
	if err := store.saveHold(ctx, id, next); err != nil {
		return nil, err
	}
	return map[string]any{
		"video_id":        uuidString(id),
		"clear":           in.Clear,
		"status":          "updated",
		"automation_hold": view,
	}, nil
}

func automationHoldActor(ctx context.Context) string {
	if id := strings.TrimSpace(ActorFrom(ctx).ID); id != "" {
		return id
	}
	return "mcp"
}

// AutomationHoldView is the hold document for get_video and get_video_readiness.
func AutomationHoldView(raw []byte) map[string]any {
	doc, err := decodeAutomationHold(raw)
	kinds := []string{}
	reason, setBy, setAt := "", "", ""
	if err == nil {
		for _, kind := range doc.Kinds {
			kind = strings.ToLower(strings.TrimSpace(kind))
			if ingest.KnownHoldKind(kind) {
				kinds = append(kinds, kind)
			}
		}
		reason = doc.Reason
		setBy = doc.SetBy
		setAt = doc.SetAt
	}
	view := map[string]any{"kinds": kinds, "reason": reason, "set_by": setBy, "set_at": setAt}
	all := slices.Contains(kinds, ingest.HoldAll)
	for _, k := range ingest.HoldKinds {
		view[k.Name] = all || slices.Contains(kinds, k.Name)
	}
	return view
}

type automationHoldDoc struct {
	Kinds  []string `json:"kinds"`
	Reason string   `json:"reason"`
	SetBy  string   `json:"set_by"`
	SetAt  string   `json:"set_at"`
}

func decodeAutomationHold(raw []byte) (automationHoldDoc, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return automationHoldDoc{}, nil
	}
	var doc automationHoldDoc
	err := json.Unmarshal(raw, &doc)
	return doc, err
}

// AssetAttemptView surfaces per-kind _asset_attempts and _asset_last_error
// from assets_status. Other asset flags are left out.
func AssetAttemptView(assets map[string]any) map[string]any {
	out := map[string]any{}
	if len(assets) == 0 {
		return out
	}
	attempts, _ := asStringMap(assets["_asset_attempts"])
	last := map[string]any{}
	if raw, ok := asStringMap(assets["_asset_last_error"]); ok {
		last = raw
	}
	keys := map[string]struct{}{}
	for key := range attempts {
		keys[key] = struct{}{}
	}
	for key := range last {
		keys[key] = struct{}{}
	}
	for key := range keys {
		key = strings.TrimSpace(key)
		if key == "" || strings.HasPrefix(key, "_") {
			continue
		}
		entry := map[string]any{}
		if n, ok := attemptCount(attempts[key]); ok {
			entry["attempts"] = n
		}
		if text, ok := attemptError(last[key]); ok {
			entry["last_error"] = text
		}
		if len(entry) == 0 {
			continue
		}
		out[key] = entry
	}
	return out
}

// AttachAutomationHold is ready for the orchestrator. get_video and
// get_video_readiness should call it; this file does not edit those handlers.
func AttachAutomationHold(payload map[string]any, holdRaw []byte, assets map[string]any) {
	if payload == nil {
		return
	}
	payload["automation_hold"] = AutomationHoldView(holdRaw)
	payload["asset_attempts"] = AssetAttemptView(assets)
}

func asStringMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[string]string:
		out := make(map[string]any, len(m))
		for key, value := range m {
			out[key] = value
		}
		return out, true
	case map[string]int:
		out := make(map[string]any, len(m))
		for key, value := range m {
			out[key] = value
		}
		return out, true
	default:
		return nil, false
	}
}

func attemptCount(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			f, ferr := n.Float64()
			if ferr != nil {
				return 0, false
			}
			return int(f), true
		}
		return int(i), true
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0, false
		}
		return i, true
	default:
		return 0, false
	}
}

func attemptError(v any) (string, bool) {
	switch text := v.(type) {
	case string:
		return text, true
	case nil:
		return "", false
	default:
		return fmt.Sprint(text), true
	}
}
