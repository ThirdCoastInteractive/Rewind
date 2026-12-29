-- +goose Up
-- Webhooks belong to the account that created them. Header values are
-- ciphertext and are not selected by list queries. header_names is the
-- public mask (Authorization, and so on) with no values.
ALTER TABLE webhooks
    ADD COLUMN user_id UUID REFERENCES users(id) ON DELETE CASCADE,
    ADD COLUMN headers_ciphertext TEXT NOT NULL DEFAULT '',
    ADD COLUMN header_names TEXT[] NOT NULL DEFAULT '{}';

UPDATE webhooks AS hook
SET user_id = owner.id
FROM (
    SELECT id
    FROM users
    WHERE deleted_at IS NULL AND role = 'admin'
    ORDER BY created_at, id
    LIMIT 1
) AS owner
WHERE hook.user_id IS NULL;

UPDATE webhooks AS hook
SET user_id = owner.id
FROM (
    SELECT id
    FROM users
    WHERE deleted_at IS NULL
    ORDER BY created_at, id
    LIMIT 1
) AS owner
WHERE hook.user_id IS NULL;

ALTER TABLE webhooks
    ALTER COLUMN user_id SET NOT NULL;

CREATE INDEX webhooks_user_id_idx ON webhooks (user_id, created_at, id);

-- +goose Down
DROP INDEX IF EXISTS webhooks_user_id_idx;
ALTER TABLE webhooks
    DROP COLUMN IF EXISTS header_names,
    DROP COLUMN IF EXISTS headers_ciphertext,
    DROP COLUMN IF EXISTS user_id;
