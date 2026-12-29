-- Queries moved out of internal/setup/token.go.
-- The SQL text matches the previous Go statement.

-- source: inline:Prepare
-- name: TokenPrepare :exec
DELETE FROM setup_tokens WHERE id = 1;

-- source: inline:Prepare
-- name: TokenPrepare2 :one
INSERT INTO setup_tokens (id, token) VALUES (1, $1)
ON CONFLICT (id) DO UPDATE SET token = setup_tokens.token
RETURNING token;

-- source: inline:Redeem
-- name: TokenRedeem :one
SELECT token FROM setup_tokens WHERE id = 1 FOR UPDATE;

-- source: inline:Redeem
-- name: TokenRedeem2 :exec
DELETE FROM setup_tokens WHERE id = 1;
