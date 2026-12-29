package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
)

func TestWebhookToolsRegisteredAndHiddenOnLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{"create_webhook", "create_grok_bot_webhook", "update_webhook", "delete_webhook", "test_webhook", "redeliver_webhook", "set_youtube_credentials", "deactivate_youtube_account", "publish_export_to_youtube", "batch_export"} {
		desc, ok := names[name]
		if !ok || !strings.Contains(desc, "mcp:write") {
			t.Fatalf("%s description %q", name, desc)
		}
	}
	for _, name := range []string{"create_webhook", "create_grok_bot_webhook", "update_webhook", "delete_webhook", "test_webhook", "redeliver_webhook"} {
		if !strings.Contains(names[name], "dry_run") {
			t.Fatalf("%s description %q", name, names[name])
		}
	}
	for _, name := range []string{"list_webhooks", "list_webhook_deliveries", "youtube_credential_status", "youtube_connect_url", "get_audio_events"} {
		desc, ok := names[name]
		if !ok || !strings.Contains(desc, "Read-only") {
			t.Fatalf("%s description %q", name, desc)
		}
	}
	if !strings.Contains(names["publish_export_to_youtube"], "private") || !strings.Contains(names["publish_export_to_youtube"], "marked uncensored") {
		t.Fatal(names["publish_export_to_youtube"])
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	for _, name := range []string{"create_webhook", "create_grok_bot_webhook", "list_webhooks", "publish_export_to_youtube", "get_audio_events", "batch_export"} {
		if _, ok := live[name]; ok {
			t.Fatalf("Live catalog exposed %s", name)
		}
	}
	if !strings.Contains(names["create_grok_bot_webhook"], "Bearer") || !strings.Contains(names["create_grok_bot_webhook"], "200") {
		t.Fatal(names["create_grok_bot_webhook"])
	}
}

func TestPublishExportYouTubeNotifySubscribersSchemaIsOptionalAndOffByDefault(t *testing.T) {
	for _, toolName := range []string{"publish_export_to_youtube", "publish_stitch_youtube"} {
		schema := toolSchema(t, toolName)
		props := schemaProps(t, schema)
		field, ok := props["notify_subscribers"].(map[string]any)
		if !ok || field["type"] != "boolean" {
			t.Fatalf("%s notify_subscribers schema = %#v", toolName, props["notify_subscribers"])
		}
		if _, required := requiredSet(schema)["notify_subscribers"]; required {
			t.Fatalf("%s notify_subscribers must be optional", toolName)
		}
		if _, ok := props["allow_uncensored"]; ok {
			t.Fatalf("%s exposes a per-upload censor bypass", toolName)
		}
	}
	for _, raw := range []string{`{}`, `{"notify_subscribers":false}`, `{"notify_subscribers":true}`} {
		var args publishExportArgs
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatal(err)
		}
		want := strings.Contains(raw, `true`)
		if args.NotifySubscribers != want {
			t.Errorf("%s decoded notify_subscribers=%v, want %v", raw, args.NotifySubscribers, want)
		}
	}

}

func TestCreateWebhookRequiresAdminWrite(t *testing.T) {
	fn := createWebhook(nil, nil)
	_, _, err := fn(context.Background(), nil, &createWebhookArgs{URL: "https://example.com/hook", EventTypes: []string{"*"}})
	if err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("anon: %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	_, _, err = fn(ctx, nil, &createWebhookArgs{URL: "https://example.com/hook", EventTypes: []string{"*"}})
	if err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read token: %v", err)
	}
	_, _, err = fn(ctx, nil, &createWebhookArgs{URL: "https://example.com/hook", EventTypes: []string{"*"}, DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("dry_run read token: %v", err)
	}
}

func TestYouTubeAccountActionsRequireAdministratorWriteForDeactivation(t *testing.T) {
	fn := deactivateYouTubeAccountMCP(nil)
	_, _, err := fn(context.Background(), nil, &youtubeAccountIDArgs{ID: "11111111-1111-1111-1111-111111111111"})
	if err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("anonymous deactivate: %v", err)
	}
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	_, _, err = fn(read, nil, &youtubeAccountIDArgs{ID: "11111111-1111-1111-1111-111111111111"})
	if err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read-only deactivate: %v", err)
	}
}

func TestListWebhookDeliveriesMissing(t *testing.T) {
	fn := listWebhookDeliveries(nil)
	_, _, err := fn(context.Background(), nil, &webhookDeliveryArgs{WebhookID: "11111111-1111-1111-1111-111111111111"})
	if err == nil || err.Error() != "webhook not found" {
		t.Fatalf("missing: %v", err)
	}
	_, _, err = fn(context.Background(), nil, &webhookDeliveryArgs{WebhookID: "not-a-uuid"})
	if err == nil || !strings.Contains(err.Error(), "invalid webhook_id") {
		t.Fatalf("malformed: %v", err)
	}
}

func TestWebhookLookupAndDryRun(t *testing.T) {
	_, err := webhooks.Resolve("not-a-uuid", true, nil)
	if err == nil || !strings.Contains(err.Error(), "invalid") || !strings.Contains(err.Error(), "invalid webhook_id") {
		t.Fatalf("malformed: %v", err)
	}
	_, err = webhookArgID(&webhookIDArgs{ID: "not-a-uuid"})
	if err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("handler id: %v", err)
	}
	missing := "11111111-1111-1111-1111-111111111111"
	_, err = webhooks.Resolve(missing, false, nil)
	if err == nil || !strings.Contains(err.Error(), "not found") || err.Error() != "webhook not found" {
		t.Fatalf("missing: %v", err)
	}
	_, err = webhooks.Resolve(missing, false, pgx.ErrNoRows)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("no rows: %v", err)
	}
	if _, err = webhooks.Resolve(missing, true, nil); err != nil {
		t.Fatalf("found: %v", err)
	}

	called := false
	out, err := webhooks.Apply(true, webhooks.WouldDelete, map[string]any{"id": missing}, func() (any, error) {
		called = true
		return map[string]any{"deleted": true}, nil
	})
	if err != nil || called {
		t.Fatalf("dry_run called write: err=%v called=%v", err, called)
	}
	body, ok := out.(map[string]any)
	if !ok || body["dry_run"] != true || body["status"] != webhooks.WouldDelete || body["id"] != missing {
		t.Fatalf("%v", out)
	}
	for _, status := range []string{webhooks.WouldCreate, webhooks.WouldUpdate, webhooks.WouldDelete, webhooks.WouldTest, webhooks.WouldRedeliver} {
		wrote := false
		preview, err := webhooks.Apply(true, status, map[string]any{"id": missing}, func() (any, error) {
			wrote = true
			return nil, nil
		})
		if err != nil || wrote {
			t.Fatalf("%s called write: %v", status, err)
		}
		got, _ := preview.(map[string]any)
		if got["dry_run"] != true || got["status"] != status {
			t.Fatalf("%s preview %v", status, preview)
		}
	}
	if _, err = webhooks.Apply(false, webhooks.WouldDelete, nil, func() (any, error) {
		called = true
		return map[string]any{"deleted": true}, nil
	}); err != nil || !called {
		t.Fatalf("write path: err=%v called=%v", err, called)
	}

	ctx := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err = deleteWebhook(nil)(ctx, nil, &webhookIDArgs{ID: missing, DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("delete dry_run: %v", err)
	}
	if _, _, err = testWebhook(nil, nil)(context.Background(), nil, &webhookIDArgs{ID: missing, DryRun: true}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("test dry_run: %v", err)
	}
	if _, _, err = redeliverWebhook(nil)(ctx, nil, &redeliverWebhookArgs{WebhookID: missing, DeliveryID: missing, DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("redeliver dry_run: %v", err)
	}
}
