-- +goose Up
-- Playback subscribers reread the committed row after this notification.
-- PostgreSQL delivers NOTIFY only after the surrounding statement commits.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notify_video_playable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.video_path IS DISTINCT FROM OLD.video_path
     OR NEW.playable_through IS DISTINCT FROM OLD.playable_through
     OR NEW.duration_seconds IS DISTINCT FROM OLD.duration_seconds
     OR NEW.ingest_open IS DISTINCT FROM OLD.ingest_open THEN
    PERFORM pg_notify('video_playable', NEW.id::text);
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER videos_playable_notify_trigger
AFTER UPDATE OF video_path, playable_through, duration_seconds, ingest_open ON videos
FOR EACH ROW EXECUTE FUNCTION notify_video_playable();

-- A close transition with unknown duration must not recover a guessed partial
-- probe duration. Ordinary later probe writes still use the existing repair.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION repair_duration_from_probe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE d text; seconds numeric;
BEGIN
 IF NEW.ingest_open OR (TG_OP = 'UPDATE' AND OLD.ingest_open) THEN
  RETURN NEW;
 END IF;
 IF NEW.duration_seconds IS NULL OR NEW.duration_seconds<=0 THEN
  d:=NEW.probe_data->'format'->>'duration';
  IF length(d)<32 AND d ~ '^[0-9]+([.][0-9]+)?$' THEN
   seconds:=ceil(d::numeric);
   IF seconds>0 AND seconds<2147483647 THEN NEW.duration_seconds:=seconds::integer; END IF;
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
-- Restore the original duration repair behavior from 00167.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION repair_duration_from_probe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE d text; seconds numeric;
BEGIN
 IF NEW.ingest_open THEN RETURN NEW; END IF;
 IF NEW.duration_seconds IS NULL OR NEW.duration_seconds<=0 THEN
  d:=NEW.probe_data->'format'->>'duration';
  IF length(d)<32 AND d ~ '^[0-9]+([.][0-9]+)?$' THEN
   seconds:=ceil(d::numeric);
   IF seconds>0 AND seconds<2147483647 THEN NEW.duration_seconds:=seconds::integer; END IF;
  END IF;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS videos_playable_notify_trigger ON videos;
DROP FUNCTION IF EXISTS notify_video_playable();
