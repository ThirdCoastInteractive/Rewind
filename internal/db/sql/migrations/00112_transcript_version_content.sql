-- +goose Up
-- UPDATE OF text, cues fires even when the assigned values are unchanged.
-- A no-op rewrite must not bump videos.transcript_version.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION bump_video_transcript_version() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' AND NEW.text IS NOT DISTINCT FROM OLD.text AND NEW.cues IS NOT DISTINCT FROM OLD.cues THEN RETURN NEW; END IF;
    UPDATE videos SET transcript_version = transcript_version + 1, updated_at = NOW()
    WHERE id = NEW.video_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION bump_video_transcript_version() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    UPDATE videos SET transcript_version = transcript_version + 1, updated_at = NOW()
    WHERE id = NEW.video_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
