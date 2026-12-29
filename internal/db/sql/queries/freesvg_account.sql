-- UpsertFreeSVGAccount stores the encrypted FreeSVG token for the single admin sign-in.
-- name: UpsertFreeSVGAccount :exec
INSERT INTO freesvg_account (id, email, token, token_expires_at)
VALUES (1, sqlc.arg(email), sqlc.arg(token), sqlc.narg(token_expires_at))
ON CONFLICT (id) DO UPDATE SET
    email = EXCLUDED.email,
    token = EXCLUDED.token,
    token_expires_at = EXCLUDED.token_expires_at;

-- GetFreeSVGAccount reads the saved FreeSVG sign-in.
-- name: GetFreeSVGAccount :one
SELECT email, token, token_expires_at
FROM freesvg_account
WHERE id = 1;

-- DeleteFreeSVGAccount removes the saved FreeSVG sign-in.
-- name: DeleteFreeSVGAccount :exec
DELETE FROM freesvg_account
WHERE id = 1;
