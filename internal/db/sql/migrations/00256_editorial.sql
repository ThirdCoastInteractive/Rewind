-- +goose Up
CREATE TABLE editorial_profiles (
 scope text NOT NULL CHECK(scope IN ('installation','creator','show','channel','preset')),
 target text NOT NULL, revision bigint NOT NULL CHECK(revision>0),
 values_json jsonb NOT NULL, changed_by uuid REFERENCES users(id) ON DELETE SET NULL,
 actor text NOT NULL, reason text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(scope,target,revision)
);
CREATE TABLE editorial_jobs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner_id uuid NOT NULL REFERENCES users(id),
 title text NOT NULL, instructions text NOT NULL DEFAULT '', formats text[] NOT NULL,
 status text NOT NULL DEFAULT 'active', reason text NOT NULL DEFAULT '',
 profile jsonb NOT NULL, overrides jsonb NOT NULL DEFAULT '{}', revision bigint NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX editorial_jobs_owner ON editorial_jobs(owner_id,updated_at DESC);
CREATE TABLE editorial_sources (
 job_id uuid REFERENCES editorial_jobs(id) ON DELETE CASCADE, video_id uuid REFERENCES videos(id),
 ordinal integer NOT NULL, PRIMARY KEY(job_id,video_id), UNIQUE(job_id,ordinal)
);
CREATE INDEX editorial_sources_video ON editorial_sources(video_id);
CREATE TABLE editorial_tasks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), job_id uuid NOT NULL REFERENCES editorial_jobs(id) ON DELETE CASCADE,
 stage text NOT NULL, ordinal int NOT NULL, status text NOT NULL DEFAULT 'pending', holder text, lease_until timestamptz,
 checkpoint jsonb NOT NULL DEFAULT '{}', revision bigint NOT NULL DEFAULT 1,
 UNIQUE(job_id,stage)
);
CREATE TABLE editorial_candidates (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), job_id uuid NOT NULL REFERENCES editorial_jobs(id) ON DELETE CASCADE,
 title text NOT NULL, format text NOT NULL, state text NOT NULL, evidence jsonb NOT NULL, ranges jsonb NOT NULL,
 project_id uuid REFERENCES stitch_projects(id) ON DELETE SET NULL, project_revision bigint, revision bigint NOT NULL DEFAULT 1,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX editorial_candidate_job ON editorial_candidates(job_id,updated_at);
CREATE TABLE editorial_deliverables (
 job_id uuid REFERENCES editorial_jobs(id) ON DELETE CASCADE, project_id uuid REFERENCES stitch_projects(id) ON DELETE CASCADE,
 attached_revision bigint NOT NULL, PRIMARY KEY(job_id,project_id)
);
CREATE TABLE editorial_feedback (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), project_id uuid REFERENCES stitch_projects(id) ON DELETE CASCADE,
 job_id uuid REFERENCES editorial_jobs(id) ON DELETE CASCADE, author_id uuid REFERENCES users(id) ON DELETE SET NULL,
 project_revision bigint, note_version bigint, categories text[] NOT NULL DEFAULT '{}', scope text NOT NULL,
 note text NOT NULL, marks jsonb, proposal jsonb, state text NOT NULL, response text, response_revision bigint,
 created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(project_id,note_version)
);
INSERT INTO editorial_feedback(project_id,project_revision,note_version,scope,note,marks,state,response,response_revision,created_at)
 SELECT id,revision,review_note_version,'project',review_note,review_marks,
 CASE WHEN review_status='dropped' THEN 'dropped' WHEN review_response_revision IS NOT NULL THEN 'responded' ELSE 'historical' END,
 review_response,review_response_revision,updated_at
 FROM stitch_projects WHERE review_note <> '';
CREATE TABLE editorial_checks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), project_id uuid NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
 revision bigint NOT NULL, job_id uuid REFERENCES editorial_jobs(id) ON DELETE CASCADE,
 profile jsonb NOT NULL, evidence jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX editorial_checks_project ON editorial_checks(project_id,revision,created_at DESC);
CREATE TABLE editorial_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, user_id uuid NOT NULL REFERENCES users(id),
 actor text NOT NULL, job_id uuid REFERENCES editorial_jobs(id) ON DELETE CASCADE, operation text NOT NULL,
 request_key text NOT NULL, digest text NOT NULL, result jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(user_id,actor,request_key)
);
CREATE INDEX editorial_events_job ON editorial_events(job_id,id);
-- +goose Down
DROP TABLE editorial_events, editorial_checks, editorial_feedback, editorial_deliverables, editorial_candidates,
 editorial_tasks, editorial_sources, editorial_jobs, editorial_profiles;
