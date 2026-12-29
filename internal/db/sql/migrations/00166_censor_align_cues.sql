-- +goose Up
-- Cue lists belong in their own rows. ml_jobs.input_hash is a btree key and
-- cannot hold the payload (SQLSTATE 54000 above 8191 bytes).
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS censor_align_cues (
    job_id uuid NOT NULL REFERENCES ml_jobs(id) ON DELETE CASCADE,
    ordinal integer NOT NULL,
    cue_start double precision NOT NULL,
    cue_end double precision NOT NULL,
    text text NOT NULL DEFAULT '',
    PRIMARY KEY (job_id, ordinal)
);

-- +goose StatementBegin
DO $$
DECLARE r record; payload jsonb; h text;
BEGIN
    FOR r IN
        SELECT id, input_hash FROM ml_jobs
        WHERE kind = 'censor_align' AND left(input_hash, 1) = '{'
    LOOP
        BEGIN
            payload := r.input_hash::jsonb;
        EXCEPTION WHEN others THEN
            CONTINUE;
        END;
        IF jsonb_typeof(payload->'cues') = 'array' THEN
            INSERT INTO censor_align_cues (job_id, ordinal, cue_start, cue_end, text)
            SELECT r.id,
                   COALESCE(NULLIF(elem->>'index', '')::int, (ord::int - 1)),
                   COALESCE(NULLIF(elem->>'start', '')::float8, 0),
                   COALESCE(NULLIF(elem->>'end', '')::float8, 0),
                   COALESCE(elem->>'text', '')
            FROM jsonb_array_elements(payload->'cues') WITH ORDINALITY AS t(elem, ord)
            ON CONFLICT (job_id, ordinal) DO UPDATE
                SET cue_start = EXCLUDED.cue_start,
                    cue_end = EXCLUDED.cue_end,
                    text = EXCLUDED.text;
        END IF;
        h := encode(digest(convert_to(r.input_hash, 'UTF8'), 'sha256'), 'hex');
        UPDATE ml_jobs SET input_hash = h, transcript_hash = h WHERE id = r.id;
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS censor_align_cues;
