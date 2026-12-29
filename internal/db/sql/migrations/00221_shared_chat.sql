-- +goose Up
-- One shared thread. Grants decide who may read and write.
-- seq is the cursor, so rows that share a timestamp still have a stable order.
CREATE TABLE shared_chat_grants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind text NOT NULL CHECK (kind IN ('human', 'manager', 'agent')),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    api_token_id uuid REFERENCES api_tokens(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    CHECK (
        (kind = 'human' AND api_token_id IS NULL)
        OR (kind IN ('manager', 'agent') AND api_token_id IS NOT NULL)
    )
);

CREATE UNIQUE INDEX shared_chat_grants_one_human
    ON shared_chat_grants (user_id)
    WHERE kind = 'human' AND revoked_at IS NULL;

CREATE UNIQUE INDEX shared_chat_grants_one_token
    ON shared_chat_grants (api_token_id)
    WHERE api_token_id IS NOT NULL AND revoked_at IS NULL;

CREATE TABLE shared_chat_messages (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    seq bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    sender_kind text NOT NULL CHECK (sender_kind IN ('human', 'manager', 'agent')),
    sender_user_id uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    sender_token_id uuid REFERENCES api_tokens(id) ON DELETE RESTRICT,
    sender_label text NOT NULL CHECK (char_length(sender_label) BETWEEN 1 AND 120),
    body text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 4000),
    refs jsonb NOT NULL DEFAULT '[]'::jsonb,
    operation_key text NOT NULL CHECK (operation_key ~ '^[A-Za-z0-9_-]{8,80}$'),
    request_hash text NOT NULL CHECK (char_length(request_hash) = 64),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (sender_kind = 'human' AND sender_token_id IS NULL)
        OR (sender_kind IN ('manager', 'agent') AND sender_token_id IS NOT NULL)
    )
);

CREATE UNIQUE INDEX shared_chat_messages_token_operation
    ON shared_chat_messages (sender_kind, sender_user_id, sender_token_id, operation_key)
    WHERE sender_token_id IS NOT NULL;

CREATE UNIQUE INDEX shared_chat_messages_human_operation
    ON shared_chat_messages (sender_kind, sender_user_id, operation_key)
    WHERE sender_token_id IS NULL;

CREATE INDEX shared_chat_messages_seq_idx ON shared_chat_messages (seq);

CREATE TABLE shared_chat_reads (
    principal_kind text NOT NULL CHECK (principal_kind IN ('human', 'manager', 'agent')),
    principal_id uuid NOT NULL,
    last_read_seq bigint NOT NULL DEFAULT 0 CHECK (last_read_seq >= 0),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (principal_kind, principal_id)
);

-- +goose Down
DROP TABLE IF EXISTS shared_chat_reads;
DROP TABLE IF EXISTS shared_chat_messages;
DROP TABLE IF EXISTS shared_chat_grants;
