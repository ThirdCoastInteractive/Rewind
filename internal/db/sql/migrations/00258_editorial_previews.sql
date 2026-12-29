-- +goose Up
CREATE TABLE editorial_previews (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 actor text NOT NULL,
 project_id uuid NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
 job_id uuid REFERENCES editorial_jobs(id) ON DELETE CASCADE,
 revision bigint NOT NULL CHECK(revision>=0),
 kind text NOT NULL CHECK(kind IN ('frames','audio')),
 status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','complete','failed','cancelled')),
 ranges jsonb NOT NULL CHECK(jsonb_typeof(ranges)='array' AND jsonb_array_length(ranges) BETWEEN 1 AND 12),
 results jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(results)='array' AND jsonb_array_length(results)<=jsonb_array_length(ranges)),
 lease_id uuid,
 lease_until timestamptz,
 attempts integer NOT NULL DEFAULT 0,
 available_at timestamptz NOT NULL DEFAULT now(),
 error text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK ((status='running')=(lease_id IS NOT NULL AND lease_until IS NOT NULL))
);
CREATE INDEX editorial_preview_pending ON editorial_previews(available_at,created_at) WHERE status IN ('queued','running');
CREATE INDEX editorial_preview_latest ON editorial_previews(owner_id,project_id,created_at DESC);

-- +goose StatementBegin
CREATE FUNCTION editorial_preview_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' OR OLD.status IS DISTINCT FROM NEW.status OR OLD.results IS DISTINCT FROM NEW.results THEN
  PERFORM pg_notify('editorial_changed', NEW.owner_id::text);
 END IF;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER editorial_preview_progress AFTER INSERT OR UPDATE OF status,results ON editorial_previews
 FOR EACH ROW EXECUTE FUNCTION editorial_preview_changed();

-- +goose Down
DROP TABLE editorial_previews;
DROP FUNCTION editorial_preview_changed();
