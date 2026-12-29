-- +goose Up
CREATE TABLE live_speaker_state (
    video_id uuid PRIMARY KEY REFERENCES videos(id) ON DELETE CASCADE,
    state jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Only bounded, self-validating live context jobs can skip archive-wide
-- prerequisites. They must be claimable after close to retire stale work.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE sql STABLE COST 1000 AS $$
    SELECT CASE WHEN p_kind = 'context_windows' AND p_input LIKE 'live-context:%' THEN true
                ELSE rewind_ml_blocking_kind(p_video, p_kind) IS NULL END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_reason(p_video uuid,p_kind text,p_input text)
RETURNS text LANGUAGE sql STABLE COST 1000 AS $$
    SELECT CASE WHEN p_kind = 'context_windows' AND p_input LIKE 'live-context:%' THEN ''
                ELSE COALESCE((SELECT rewind_ml_dependency_detail(p_video, blocker)
                     FROM rewind_ml_blocking_kind(p_video, p_kind) blocker
                     WHERE blocker IS NOT NULL), '') END;
$$;
-- +goose StatementEnd

UPDATE ml_jobs j SET status='superseded', updated_at=now(), last_error='replaced by ranged live context'
FROM videos v
WHERE v.id=j.video_id AND v.ingest_open AND j.kind='context_windows'
  AND j.prompt_version='context-open-prefix-v1' AND j.input_hash NOT LIKE 'live-context:%'
  AND j.status IN ('queued','retry_wait','waiting_model','waiting_assets');

-- +goose Down
DROP TABLE live_speaker_state;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE sql STABLE COST 1000 AS $$
    SELECT rewind_ml_blocking_kind(p_video, p_kind) IS NULL;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_reason(p_video uuid,p_kind text,p_input text)
RETURNS text LANGUAGE sql STABLE COST 1000 AS $$
    SELECT COALESCE((SELECT rewind_ml_dependency_detail(p_video, blocker)
                     FROM rewind_ml_blocking_kind(p_video, p_kind) blocker
                     WHERE blocker IS NOT NULL), '');
$$;
-- +goose StatementEnd
