-- +goose Up
-- censor.fallback is no longer a catalog key. Only that stored row is removed.
DELETE FROM runtime_settings WHERE key = 'censor.fallback';

-- +goose Down
-- The catalog no longer owns censor.fallback, so rollback does not restore it
-- and does not change any other runtime_settings row.
SELECT 1;
