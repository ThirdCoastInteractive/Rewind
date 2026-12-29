-- +goose Up
-- Face indexing is available again; preserve historical jobs and observations.
DROP TRIGGER IF EXISTS reject_retired_face_jobs ON ml_jobs;
DROP FUNCTION IF EXISTS reject_retired_face_jobs();

-- +goose Down
-- Reinstall the retired-job gate without changing any stored rows.
-- +goose StatementBegin
CREATE FUNCTION reject_retired_face_jobs() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.kind='face_index' AND NEW.status NOT IN ('succeeded','failed','superseded') THEN
  RAISE EXCEPTION 'Face identification has been removed';
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER reject_retired_face_jobs BEFORE INSERT OR UPDATE OF status ON ml_jobs
 FOR EACH ROW EXECUTE FUNCTION reject_retired_face_jobs();
