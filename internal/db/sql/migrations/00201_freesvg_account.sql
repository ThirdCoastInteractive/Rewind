-- +goose Up
-- One FreeSVG sign-in for thumbnail stickers. The password is not stored.
CREATE TABLE freesvg_account (
    id smallint PRIMARY KEY CHECK (id = 1),
    email text NOT NULL,
    token encrypted_string NOT NULL,
    token_expires_at timestamptz
);

-- +goose Down
DROP TABLE IF EXISTS freesvg_account;
