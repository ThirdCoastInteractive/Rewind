-- Queries moved out of internal/mcp/webhooks.go.
-- The SQL text matches the previous Go statement.

-- source: inline:requireWebhookDelivery
-- name: WebhooksRequireWebhookDelivery :one
SELECT 1 FROM webhook_deliveries WHERE id = $1 AND webhook_id = $2;
