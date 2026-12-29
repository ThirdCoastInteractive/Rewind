-- +goose Up
-- Upload eligibility is determined by the source shows.
DELETE FROM runtime_settings WHERE key = 'publishing.require_censor';

-- +goose Down
-- Earlier versions use their catalog default when the setting is absent.
SELECT 1;
