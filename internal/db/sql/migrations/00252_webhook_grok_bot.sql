-- +goose Up
-- grok_bot posts the event to a Grok Bot routine webhook. The bearer key
-- stays in headers_ciphertext. Rewind still signs the body.
ALTER TABLE webhooks
    ADD COLUMN delivery TEXT NOT NULL DEFAULT 'rewind';

ALTER TABLE webhooks
    ADD CONSTRAINT webhooks_delivery_check CHECK (delivery IN ('rewind', 'grok_bot'));

-- +goose Down
ALTER TABLE webhooks DROP CONSTRAINT IF EXISTS webhooks_delivery_check;
ALTER TABLE webhooks DROP COLUMN IF EXISTS delivery;
