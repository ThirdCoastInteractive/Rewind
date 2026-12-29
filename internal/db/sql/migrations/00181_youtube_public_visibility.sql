-- +goose Up
ALTER TABLE youtube_uploads
    DROP CONSTRAINT youtube_uploads_privacy_check;
ALTER TABLE youtube_uploads
    ADD CONSTRAINT youtube_uploads_privacy_check CHECK (privacy IN ('private', 'unlisted', 'public'));

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM youtube_uploads WHERE privacy = 'public') THEN
        RAISE EXCEPTION 'cannot remove public YouTube visibility while public upload records exist';
    END IF;
    ALTER TABLE youtube_uploads DROP CONSTRAINT youtube_uploads_privacy_check;
    ALTER TABLE youtube_uploads ADD CONSTRAINT youtube_uploads_privacy_check CHECK (privacy IN ('private', 'unlisted'));
END;
$$;
-- +goose StatementEnd
