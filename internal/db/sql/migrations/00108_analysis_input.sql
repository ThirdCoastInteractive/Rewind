-- +goose Up
ALTER TABLE ml_jobs ADD COLUMN input_hash TEXT NOT NULL DEFAULT '';
-- +goose StatementBegin
DO $$ DECLARE c record; BEGIN
    FOR c IN SELECT conname FROM pg_constraint
        WHERE conrelid = 'ml_jobs'::regclass AND contype = 'u'
          AND (SELECT array_agg(a.attname ORDER BY k.ord) FROM unnest(conkey) WITH ORDINALITY k(attnum,ord)
               JOIN pg_attribute a ON a.attrelid=conrelid AND a.attnum=k.attnum)
              = ARRAY['video_id','kind','transcript_hash','model_digest','prompt_version']::name[]
    LOOP EXECUTE format('ALTER TABLE ml_jobs DROP CONSTRAINT %I', c.conname); END LOOP;
END $$;
-- +goose StatementEnd
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_input_identity_key UNIQUE
    (video_id, kind, transcript_hash, model_digest, prompt_version, input_hash);

ALTER TABLE context_window_sets ADD COLUMN input_hash TEXT NOT NULL DEFAULT '';
-- +goose StatementBegin
DO $$ DECLARE c record; BEGIN
    FOR c IN SELECT conname FROM pg_constraint
        WHERE conrelid = 'context_window_sets'::regclass AND contype = 'u'
          AND (SELECT array_agg(a.attname ORDER BY k.ord) FROM unnest(conkey) WITH ORDINALITY k(attnum,ord)
               JOIN pg_attribute a ON a.attrelid=conrelid AND a.attnum=k.attnum)
              = ARRAY['video_id','transcript_hash','model_digest','prompt_version']::name[]
    LOOP EXECUTE format('ALTER TABLE context_window_sets DROP CONSTRAINT %I', c.conname); END LOOP;
END $$;
-- +goose StatementEnd
ALTER TABLE context_window_sets ADD CONSTRAINT context_window_sets_input_identity_key UNIQUE
    (video_id, transcript_hash, model_digest, prompt_version, input_hash);

ALTER TABLE speaker_turns ADD COLUMN source TEXT NOT NULL DEFAULT 'legacy';
ALTER TABLE speaker_turns ADD COLUMN source_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE speaker_turns ADD COLUMN turn_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE context_windows ADD COLUMN boundary_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
-- Preserve the expanded cache identities and speaker provenance if rolling
-- application code back. Narrowing these keys would fail or swallow data.
ALTER TABLE context_windows DROP COLUMN IF EXISTS boundary_reason;
SELECT 1;
