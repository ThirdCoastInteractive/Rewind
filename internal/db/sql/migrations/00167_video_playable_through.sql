-- +goose Up
-- playable_through is seconds of the faststart MP4 safe to seek, transcribe,
-- and clip. Null until the first publish. ingest_open is true from the video
-- row's creation during a download until the file is final. A partial probe
-- must not be copied into duration_seconds while the download is open:
-- transcript readiness latches on that value and does not run again when the
-- file grows. Updates that only set ingest_open do not need the trigger to
-- fire; OpenVideoIngest also assigns duration_seconds, and probe writes
-- already do.
ALTER TABLE videos ADD COLUMN playable_through double precision;
ALTER TABLE videos ADD COLUMN ingest_open boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION repair_duration_from_probe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE d text; seconds numeric;
BEGIN
 IF NEW.ingest_open THEN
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
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION repair_duration_from_probe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE d text; seconds numeric;
BEGIN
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
ALTER TABLE videos DROP COLUMN playable_through, DROP COLUMN ingest_open;
