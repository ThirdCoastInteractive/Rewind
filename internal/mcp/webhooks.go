package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/publicurl"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/webhooks"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/encryption"
)

func registerWebhookTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection, enc *encryption.Manager) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_webhook",
		Description: "Create an https webhook for your account. event_types is a list or *. filter may set creator_id, channel_id, show, or folder_id. Review queue events are stitch.review_submitted, stitch.review_sent_back, stitch.review_approved, stitch.review_dropped, stitch.review_returned, stitch.review_withdrawn, stitch.review_reopened, stitch.review_revised, and stitch.review_unlocked. Optional headers is a name to value map sent on every delivery; values are stored encrypted and returned only from this call. The webhook receives events from your projects. auto_clip also delivers video.ready_for_clipping. The signing secret is returned once. Use create_grok_bot_webhook for a Grok Bot routine. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, createWebhook(dbc, enc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_grok_bot_webhook",
		Description: "POST your account's events to a Grok Bot routine. url is the routine Webhook POST URL. key is the routine key, stored encrypted as Authorization: Bearer and not returned. event_types is a list or *. filter may set creator_id, channel_id, show, or folder_id. Review queue events are stitch.review_submitted, stitch.review_sent_back, stitch.review_approved, stitch.review_dropped, stitch.review_returned, stitch.review_withdrawn, stitch.review_reopened, stitch.review_revised, and stitch.review_unlocked. data.summary is the sentence. data.review_note is the feedback when a person sent it back, dropped it, or the cover or a newer revision moved it. The JSON body has context plus id, type, created_at, and data. HTTP 200 means the routine accepted the request: a run started, unless the routine's webhook filter skipped it. It does not mean the run finished. 400, 401, 403, 404, 409, 422, and 429 are not retried. Rewind also sends its signature headers. The signing secret is returned once. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, createGrokBotWebhook(dbc, enc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_webhooks",
		Description: "List your account's webhooks without secrets or header values. Includes delivery (rewind or grok_bot), header_names, active, auto_clip, failure_streak, and disabled_reason. Read-only.",
	}, listWebhooks(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "update_webhook",
		Description: "Replace url, event_types, filter, active, description, and auto_clip on one of your webhooks. Optional headers replaces the stored header map; omit headers to keep the current values. grok_bot_key stores a new Grok Bot bearer key and sets delivery to grok_bot. Header values and the key are not returned. rotate_secret returns a new signing secret once. Turning active on clears an auto-disable. Omit delivery fields to keep the current receiver. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, updateWebhook(dbc, enc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "delete_webhook",
		Description: "Delete one of your webhooks and its delivery log. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, deleteWebhook(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "test_webhook",
		Description: "POST a webhook.test event to one of your webhooks and record the result. Stored headers are sent with the signature. A test failure does not auto-disable it. Requires mcp:write. dry_run checks the same preconditions and does not write or send HTTP.",
	}, testWebhook(dbc, enc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_webhook_deliveries",
		Description: "Delivery log for one of your webhooks. status, response_code, latency_ms, and last_error. At most 100. Read-only.",
	}, listWebhookDeliveries(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "redeliver_webhook",
		Description: "Queue one logged delivery again for one of your webhooks. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, redeliverWebhook(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_youtube_credentials",
		Description: "Administrator only: store a YouTube OAuth client id, client secret, and refresh token for publish_export_to_youtube. Optional channel_id binds the account to one Rewind channel. Secrets are not returned. Requires mcp:write.",
	}, setYouTubeCredentials(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "youtube_credential_status",
		Description: "Administrator only: check live YouTube token and channel status for each account. Returns channel name/id and whether reconnect is required; never returns client secrets or refresh tokens. Read-only.",
	}, youtubeCredentialStatus(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "youtube_connect_url",
		Description: "Administrator only: return the signed-in admin browser URL to connect or reconnect a YouTube account. Open it in an authenticated admin browser to complete Google's OAuth flow; this tool never handles the callback or returns credentials. Read-only.",
	}, youtubeConnectURL(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "deactivate_youtube_account",
		Description: "Administrator only: deactivate one YouTube account and clear its stored tokens. Requires mcp:write.",
	}, deactivateYouTubeAccountMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "publish_export_to_youtube",
		Description: "Upload a ready stitch export or clip export that you own or can edit. A first stitch upload uses the calendar time and stays private until that time. No calendar time on a first upload returns needs_slot and allowed_action assign_project_to_slot and does not upload. A reupload ignores the calendar and uses privacy, publish_at, and notify_subscribers from this call. A clip export without a project still uses publish_at. notify_subscribers defaults to false; choose it according to current workspace policy. A nonblank description and at least one nonblank tag are required for every upload, including reuploads; description is at most 5000 characters. Missing metadata blocks the upload before it starts. Optional thumbnail_id or thumbnail_path is applied after a new upload. thumbnail_id selects a rendered cover on the export's stitch project. A confirmed upload with a thumbnail and without confirm updates only the cover. Repeated calls return the existing YouTube video without another upload, regardless of visibility or availability. Set confirm=true only when the user explicitly requests another copy; never use it to retry an interrupted call or change visibility or scheduling. Nothing is uploaded when YouTube is not configured. Emits youtube.published once, and youtube.failed only when a new attempt reached YouTube and failed with a new error. The response state is needs_slot, confirmed_on_youtube, already_in_progress, needs_reconciliation, or external_drift, with allowed_action and retryable. allowed_action publish_export_to_youtube means project recovery is already authorized: use authorized_export_id (the newest ready export) with that tool to consume it once. If latest_export_id is returned, use it instead of the older requested export. For needs_reconciliation without a known YouTube id, use authorize_youtube_upload_recovery with project_id and a reason after checking the prior outcome; then publish authorized_export_id. Other retryable false results are final: assign a slot, repair the cover, wait, or stop. End screens are not available in the YouTube Data API. Uncensored uploads require all source shows to be marked uncensored. Other exports need verified censor timing. Requires mcp:write.",
	}, publishExportToYouTube(dbc))
}

type webhookFilterArgs struct {
	CreatorID string `json:"creator_id,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	Show      string `json:"show,omitempty"`
	FolderID  string `json:"folder_id,omitempty"`
}

type createWebhookArgs struct {
	URL         string             `json:"url"`
	EventTypes  []string           `json:"event_types"`
	Filter      *webhookFilterArgs `json:"filter,omitempty"`
	Active      *bool              `json:"active,omitempty"`
	Description string             `json:"description,omitempty"`
	AutoClip    bool               `json:"auto_clip,omitempty"`
	Headers     map[string]string  `json:"headers,omitempty" jsonschema:"Optional HTTP headers. Values are stored encrypted and returned only from create."`
	DryRun      bool               `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type createGrokBotWebhookArgs struct {
	URL         string             `json:"url" jsonschema:"Grok Bot routine POST URL"`
	Key         string             `json:"key" jsonschema:"Routine key. Stored as Authorization: Bearer and not returned."`
	EventTypes  []string           `json:"event_types"`
	Filter      *webhookFilterArgs `json:"filter,omitempty"`
	Active      *bool              `json:"active,omitempty"`
	Description string             `json:"description,omitempty"`
	AutoClip    bool               `json:"auto_clip,omitempty"`
	DryRun      bool               `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type updateWebhookArgs struct {
	ID           string             `json:"id"`
	URL          string             `json:"url"`
	EventTypes   []string           `json:"event_types"`
	Filter       *webhookFilterArgs `json:"filter,omitempty"`
	Active       *bool              `json:"active,omitempty"`
	Description  string             `json:"description,omitempty"`
	AutoClip     bool               `json:"auto_clip,omitempty"`
	Headers      map[string]string  `json:"headers,omitempty" jsonschema:"Replaces stored headers when set. Omit to keep the current headers. Values are not returned."`
	GrokBotKey   string             `json:"grok_bot_key,omitempty" jsonschema:"New Grok Bot routine key. Sets delivery to grok_bot. Not returned."`
	RotateSecret bool               `json:"rotate_secret,omitempty"`
	DryRun       bool               `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type webhookIDArgs struct {
	ID     string `json:"id"`
	DryRun bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write or send HTTP"`
}

type webhookDeliveryArgs struct {
	WebhookID  string `json:"webhook_id"`
	DeliveryID string `json:"delivery_id,omitempty"`
	Limit      int32  `json:"limit,omitempty"`
}

type redeliverWebhookArgs struct {
	WebhookID  string `json:"webhook_id"`
	DeliveryID string `json:"delivery_id,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty" jsonschema:"Check the webhook and delivery and do not queue another POST"`
}

type setYouTubeArgs struct {
	Label        string `json:"label,omitempty"`
	ChannelID    string `json:"channel_id,omitempty"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

type youtubeAccountIDArgs struct {
	ID string `json:"id" jsonschema:"YouTube account UUID"`
}

type publishExportArgs struct {
	ExportID          string   `json:"export_id"`
	Title             string   `json:"title,omitempty"`
	Description       string   `json:"description,omitempty"`
	Tags              []string `json:"tags,omitempty"`
	Privacy           string   `json:"privacy,omitempty"`
	PublishAt         string   `json:"publish_at,omitempty"`
	ChannelID         string   `json:"channel_id,omitempty"`
	ThumbnailID       string   `json:"thumbnail_id,omitempty" jsonschema:"Rendered thumbnail on the export's stitch project"`
	ThumbnailPath     string   `json:"thumbnail_path,omitempty" jsonschema:"JPEG or PNG cover, at most 2 MiB"`
	NotifySubscribers bool     `json:"notify_subscribers,omitempty" jsonschema:"Notify subscribers after upload; defaults to false"`
	Confirm           bool     `json:"confirm,omitempty" jsonschema:"Explicitly create another YouTube video from the existing file, regardless of current visibility. Only when the user requests another copy; never for retries, scheduling, or visibility changes."`
}

func webhookUser(ctx context.Context, dbc *db.DatabaseConnection, write bool) (pgtype.UUID, error) {
	token := tokenFrom(ctx)
	if token == nil {
		return pgtype.UUID{}, fmt.Errorf("authentication required")
	}
	if write {
		if err := requireWrite(ctx); err != nil {
			return pgtype.UUID{}, err
		}
	}
	if dbc == nil {
		return pgtype.UUID{}, fmt.Errorf("database is required")
	}
	if !token.UserID.Valid {
		return pgtype.UUID{}, fmt.Errorf("account is required")
	}
	return token.UserID, nil
}

func webhookAdmin(ctx context.Context, dbc *db.DatabaseConnection, write bool) error {
	token := tokenFrom(ctx)
	if token == nil {
		return fmt.Errorf("authentication required")
	}
	if write {
		if err := requireWrite(ctx); err != nil {
			return err
		}
	}
	if dbc == nil {
		return fmt.Errorf("database is required")
	}
	return runtimecfg.RequireAdmin(ctx, dbc, token.UserID)
}

func createWebhook(dbc *db.DatabaseConnection, enc *encryption.Manager) func(context.Context, *mcpsdk.CallToolRequest, *createWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := webhookUser(ctx, dbc, true)
		if err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("url and event_types are required")
		}
		active := true
		if args.Active != nil {
			active = *args.Active
		}
		in := webhooks.Input{
			URL:         args.URL,
			EventTypes:  args.EventTypes,
			Filter:      filterFromArgs(args.Filter),
			Active:      active,
			Description: args.Description,
			AutoClip:    args.AutoClip,
			UserID:      user,
			Headers:     args.Headers,
			SetHeaders:  args.Headers != nil,
		}
		if err = webhooks.Validate(in); err != nil {
			return nil, nil, err
		}
		if in.SetHeaders {
			if _, _, err = webhooks.NormalizeHeaders(args.Headers); err != nil {
				return nil, nil, err
			}
		}
		body, err := webhooks.Apply(args.DryRun, webhooks.WouldCreate, nil, func() (any, error) {
			return webhooks.Create(ctx, dbc.Queries(ctx), in, enc)
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func createGrokBotWebhook(dbc *db.DatabaseConnection, enc *encryption.Manager) func(context.Context, *mcpsdk.CallToolRequest, *createGrokBotWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *createGrokBotWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := webhookUser(ctx, dbc, true)
		if err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("url, key, and event_types are required")
		}
		auth, err := webhooks.GrokAuthorization(args.Key)
		if err != nil {
			return nil, nil, err
		}
		active := true
		if args.Active != nil {
			active = *args.Active
		}
		in := webhooks.Input{
			URL:         args.URL,
			EventTypes:  args.EventTypes,
			Filter:      filterFromArgs(args.Filter),
			Active:      active,
			Description: args.Description,
			AutoClip:    args.AutoClip,
			UserID:      user,
			Headers:     map[string]string{"Authorization": auth},
			SetHeaders:  true,
			Delivery:    webhooks.DeliveryGrokBot,
		}
		if err = webhooks.Validate(in); err != nil {
			return nil, nil, err
		}
		if err = webhooks.RequireGrokAuth(in.Headers); err != nil {
			return nil, nil, err
		}
		body, err := webhooks.Apply(args.DryRun, webhooks.WouldCreate, map[string]any{"delivery": webhooks.DeliveryGrokBot}, func() (any, error) {
			row, err := webhooks.Create(ctx, dbc.Queries(ctx), in, enc)
			if err != nil {
				return nil, err
			}
			row.Headers = nil
			return row, nil
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func listWebhooks(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		user, err := webhookUser(ctx, dbc, false)
		if err != nil {
			return nil, nil, err
		}
		rows, err := webhooks.ListForUser(ctx, dbc.Queries(ctx), user)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"webhooks": rows})
	}
}

func updateWebhook(dbc *db.DatabaseConnection, enc *encryption.Manager) func(context.Context, *mcpsdk.CallToolRequest, *updateWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *updateWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := webhookUser(ctx, dbc, true)
		if err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.ID) == "" {
			return nil, nil, fmt.Errorf("id is required")
		}
		id, err := webhooks.ParseID(args.ID)
		if err != nil {
			return nil, nil, err
		}
		active := true
		if args.Active != nil {
			active = *args.Active
		}
		in := webhooks.Input{
			URL:         args.URL,
			EventTypes:  args.EventTypes,
			Filter:      filterFromArgs(args.Filter),
			Active:      active,
			Description: args.Description,
			AutoClip:    args.AutoClip,
			Headers:     args.Headers,
			SetHeaders:  args.Headers != nil,
		}
		if strings.TrimSpace(args.GrokBotKey) != "" {
			auth, err := webhooks.GrokAuthorization(args.GrokBotKey)
			if err != nil {
				return nil, nil, err
			}
			in.Delivery = webhooks.DeliveryGrokBot
			in.Headers = map[string]string{"Authorization": auth}
			in.SetHeaders = true
		}
		if err = webhooks.Validate(in); err != nil {
			return nil, nil, err
		}
		if in.SetHeaders {
			if _, _, err = webhooks.NormalizeHeaders(args.Headers); err != nil {
				return nil, nil, err
			}
		}
		row, err := webhooks.Lookup(ctx, dbc.Queries(ctx), id)
		if err != nil {
			return nil, nil, err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return nil, nil, err
		}
		body, err := webhooks.Apply(args.DryRun, webhooks.WouldUpdate, map[string]any{"id": uuidString(id)}, func() (any, error) {
			row, err := webhooks.Update(ctx, dbc.Queries(ctx), id, in, enc)
			if err != nil {
				return nil, err
			}
			if args.RotateSecret {
				secret, err := webhooks.Rotate(ctx, dbc.Queries(ctx), id)
				if err != nil {
					return nil, err
				}
				row.Secret = secret
			}
			return row, nil
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func deleteWebhook(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *webhookIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *webhookIDArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := webhookUser(ctx, dbc, true)
		if err != nil {
			return nil, nil, err
		}
		id, err := webhookArgID(args)
		if err != nil {
			return nil, nil, err
		}
		row, err := webhooks.Lookup(ctx, dbc.Queries(ctx), id)
		if err != nil {
			return nil, nil, err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return nil, nil, err
		}
		body, err := webhooks.Apply(args.DryRun, webhooks.WouldDelete, map[string]any{"id": uuidString(id)}, func() (any, error) {
			if err := webhooks.Delete(ctx, dbc.Queries(ctx), id); err != nil {
				return nil, err
			}
			return map[string]any{"deleted": true, "id": uuidString(id)}, nil
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func testWebhook(dbc *db.DatabaseConnection, enc *encryption.Manager) func(context.Context, *mcpsdk.CallToolRequest, *webhookIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *webhookIDArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := webhookUser(ctx, dbc, true)
		if err != nil {
			return nil, nil, err
		}
		id, err := webhookArgID(args)
		if err != nil {
			return nil, nil, err
		}
		row, err := webhooks.Lookup(ctx, dbc.Queries(ctx), id)
		if err != nil {
			return nil, nil, err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return nil, nil, err
		}
		body, err := webhooks.Apply(args.DryRun, webhooks.WouldTest, map[string]any{"id": uuidString(id)}, func() (any, error) {
			result, err := webhooks.SendTest(ctx, dbc.Queries(ctx), &http.Client{Timeout: 10 * time.Second}, id, enc)
			if err != nil && result.DeliveryID == "" {
				return nil, err
			}
			out := map[string]any{
				"event_id":      result.EventID,
				"delivery_id":   result.DeliveryID,
				"response_code": result.ResponseCode,
				"latency_ms":    result.LatencyMs,
			}
			if result.Error != "" {
				out["error"] = result.Error
			}
			return out, nil
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func listWebhookDeliveries(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *webhookDeliveryArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *webhookDeliveryArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil || strings.TrimSpace(args.WebhookID) == "" {
			return nil, nil, fmt.Errorf("webhook_id is required")
		}
		id, err := webhooks.ParseID(args.WebhookID)
		if err != nil {
			return nil, nil, err
		}
		// A nil database has no row. Lookup still runs before any delivery list.
		if dbc == nil {
			if _, err = webhooks.Lookup(ctx, nil, id); err == nil || !errors.Is(err, webhooks.ErrNotFound) {
				err = webhooks.ErrNotFound
			}
			return nil, nil, err
		}
		user, err := webhookUser(ctx, dbc, false)
		if err != nil {
			return nil, nil, err
		}
		row, err := webhooks.Lookup(ctx, dbc.Queries(ctx), id)
		if err != nil {
			return nil, nil, err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return nil, nil, err
		}
		rows, err := webhooks.Deliveries(ctx, dbc.Queries(ctx), id, args.Limit)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"deliveries": rows})
	}
}

func redeliverWebhook(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *redeliverWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *redeliverWebhookArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := webhookUser(ctx, dbc, true)
		if err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("webhook_id and delivery_id are required")
		}
		webhookID, err := webhooks.ParseID(args.WebhookID)
		if err != nil {
			return nil, nil, err
		}
		deliveryID, err := parseUUID(args.DeliveryID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid delivery_id")
		}
		row, err := webhooks.Lookup(ctx, dbc.Queries(ctx), webhookID)
		if err != nil {
			return nil, nil, err
		}
		if err = webhooks.Owned(row, user); err != nil {
			return nil, nil, err
		}
		if err = requireWebhookDelivery(ctx, dbc, webhookID, deliveryID); err != nil {
			return nil, nil, err
		}
		body, err := webhooks.Apply(args.DryRun, webhooks.WouldRedeliver, map[string]any{
			"webhook_id":  uuidString(webhookID),
			"delivery_id": uuidString(deliveryID),
		}, func() (any, error) {
			if err := webhooks.Redeliver(ctx, dbc.Queries(ctx), webhookID, deliveryID); err != nil {
				return nil, err
			}
			return map[string]any{"queued": true, "delivery_id": uuidString(deliveryID)}, nil
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func setYouTubeCredentials(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setYouTubeArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *setYouTubeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := webhookAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("client_id, client_secret, and refresh_token are required")
		}
		var channel pgtype.UUID
		if strings.TrimSpace(args.ChannelID) != "" {
			var err error
			channel, err = parseUUID(args.ChannelID)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid channel_id")
			}
		}
		saved, err := youtube.SaveAccount(ctx, dbc.Queries(ctx), args.Label, channel, args.ClientID, args.ClientSecret, args.RefreshToken)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(saved)
	}
}

func youtubeCredentialStatus(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if err := webhookAdmin(ctx, dbc, false); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		rows, err := youtube.ListAccounts(ctx, q)
		if err != nil {
			return nil, nil, err
		}
		accounts := make([]map[string]any, 0, len(rows))
		checkAccounts := make([]youtube.Account, 0, len(rows))
		for _, row := range rows {
			item := map[string]any{"id": row.ID, "label": row.Label, "channel_id": row.ChannelID, "active": row.Active, "connected": row.Connected}
			id, parseErr := parseUUID(row.ID)
			if parseErr != nil {
				return nil, nil, fmt.Errorf("invalid YouTube account id")
			}
			secrets, queryErr := q.GetYouTubeAccountSecrets(ctx, id)
			if queryErr != nil {
				return nil, nil, fmt.Errorf("could not load YouTube account for status check: %w", queryErr)
			}
			if secrets == nil {
				return nil, nil, fmt.Errorf("YouTube account was not found")
			}
			accounts = append(accounts, item)
			checkAccounts = append(checkAccounts, youtube.Account{ClientID: secrets.ClientID, ClientSecret: secrets.ClientSecret, RefreshToken: secrets.RefreshToken})
		}
		checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		statuses := (youtube.Client{HTTP: &http.Client{Timeout: 9 * time.Second}}).CheckAccounts(checkCtx, checkAccounts)
		cancel()
		for i, status := range statuses {
			accounts[i]["token_status"] = status
		}
		return jsonResult(map[string]any{"accounts": accounts})
	}
}

func youtubeConnectURL(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *youtubeAccountIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *youtubeAccountIDArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := webhookAdmin(ctx, dbc, false); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("id is required")
		}
		id, err := parseUUID(args.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid YouTube account id")
		}
		accounts, err := youtube.ListAccounts(ctx, dbc.Queries(ctx))
		if err != nil {
			return nil, nil, err
		}
		found := false
		for _, account := range accounts {
			if account.ID == uuidString(id) {
				if !account.Active {
					return nil, nil, fmt.Errorf("YouTube account is inactive")
				}
				found = true
				break
			}
		}
		if !found {
			return nil, nil, fmt.Errorf("YouTube account was not found")
		}
		link, err := publicurl.Absolute("/admin/youtube/" + uuidString(id) + "/connect")
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]string{"account_id": uuidString(id), "connect_url": link})
	}
}

func deactivateYouTubeAccountMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *youtubeAccountIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *youtubeAccountIDArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := webhookAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("id is required")
		}
		id, err := parseUUID(args.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid YouTube account id")
		}
		q := dbc.Queries(ctx)
		if _, err = q.GetYouTubeAccountSecrets(ctx, id); err != nil {
			return nil, nil, fmt.Errorf("YouTube account was not found")
		}
		if err = q.DeactivateYouTubeAccount(ctx, id); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"deactivated": true, "account_id": uuidString(id)})
	}
}

func publishExportToYouTube(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *publishExportArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *publishExportArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if dbc == nil || args == nil {
			return nil, nil, fmt.Errorf("export_id is required")
		}
		id, err := parseUUID(args.ExportID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid export_id")
		}
		q := dbc.Queries(ctx)
		export, err := youtube.ResolveExport(ctx, q, id)
		if err != nil {
			return nil, nil, err
		}
		token := tokenFrom(ctx)
		if token == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		admin := runtimecfg.RequireAdmin(ctx, dbc, token.UserID) == nil
		if export.CreatedBy != token.UserID && !admin {
			if !export.ProjectID.Valid {
				return nil, nil, fmt.Errorf("export access denied")
			}
			if _, err = stitch.NewStore(dbc).ResolveOwner(ctx, token.UserID, export.ProjectID); err != nil {
				return nil, nil, fmt.Errorf("export access denied")
			}
		}
		var channel pgtype.UUID
		if strings.TrimSpace(args.ChannelID) != "" {
			channel, err = parseUUID(args.ChannelID)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid channel_id")
			}
		}
		if len([]rune(args.Description)) > 5000 {
			return nil, nil, fmt.Errorf("description must be at most 5000 characters")
		}
		thumb, err := resolveExportPublishThumbnail(ctx, dbc, token.UserID, export, args.ThumbnailID, args.ThumbnailPath)
		if err != nil {
			return nil, nil, err
		}
		if thumb != "" && !args.Confirm {
			previous, lookupErr := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: export.Kind, ExportID: export.ID})
			if lookupErr == nil && previous.Status == "uploaded" {
				result, repairErr := youtube.RepairThumbnail(ctx, dbc, youtube.Client{}, export, thumb)
				if repairErr != nil {
					return nil, nil, repairErr
				}
				return jsonResult(result)
			}
			if lookupErr != nil && !errors.Is(lookupErr, pgx.ErrNoRows) {
				return nil, nil, lookupErr
			}
		}
		publishCtx := ctx
		if args.Confirm {
			publishCtx = youtube.WithReuploadConfirm(publishCtx)
		}
		result, err := youtube.Publish(publishCtx, dbc, youtube.Client{}, export, args.Title, args.Description, args.Tags, args.Privacy, args.PublishAt, channel, "", thumb, args.NotifySubscribers)
		if result != nil {
			return jsonResult(result)
		}
		return nil, nil, err
	}
}

func filterFromArgs(in *webhookFilterArgs) webhooks.Filter {
	if in == nil {
		return webhooks.Filter{}
	}
	return webhooks.Filter{
		CreatorID: strings.TrimSpace(in.CreatorID),
		ChannelID: strings.TrimSpace(in.ChannelID),
		Show:      strings.TrimSpace(in.Show),
		FolderID:  strings.TrimSpace(in.FolderID),
	}
}

func webhookArgID(args *webhookIDArgs) (pgtype.UUID, error) {
	if args == nil || strings.TrimSpace(args.ID) == "" {
		return pgtype.UUID{}, fmt.Errorf("id is required")
	}
	return webhooks.ParseID(args.ID)
}

func requireWebhookDelivery(ctx context.Context, dbc *db.DatabaseConnection, webhookID, deliveryID pgtype.UUID) error {
	if dbc == nil || dbc.Pool == nil {
		return fmt.Errorf("database is required")
	}
	var one int32
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).WebhooksRequireWebhookDeliveryArgs(ctx, deliveryID, webhookID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&one, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("delivery not found")
	}
	return err
}
