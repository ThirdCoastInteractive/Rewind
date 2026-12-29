-- +goose Up
CREATE TABLE voice_campaigns (
 id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
 user_id UUID NOT NULL REFERENCES users(id),
 tenant_id UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
 tenant_scoped BOOLEAN NOT NULL DEFAULT false,
 show_id UUID NOT NULL REFERENCES creators(id),
 person_id UUID NULL REFERENCES people(id),
 state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','completed','cancelled')),
 auto_new BOOLEAN NOT NULL DEFAULT false,
 enabled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 max_videos INTEGER NOT NULL DEFAULT 20 CHECK(max_videos BETWEEN 1 AND 100),
 last_error TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX voice_campaigns_owner_idx ON voice_campaigns(user_id,created_at DESC);
CREATE UNIQUE INDEX voice_campaigns_active_scope_idx ON voice_campaigns(user_id,show_id,COALESCE(person_id,'00000000-0000-0000-0000-000000000000')) WHERE state IN ('active','paused');
CREATE TABLE voice_campaign_targets (
 id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
 campaign_id UUID NOT NULL REFERENCES voice_campaigns(id),
 video_id UUID NOT NULL REFERENCES videos(id),
 state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','running','completed','failed','cancelled')),
 origin TEXT NOT NULL CHECK(origin IN ('existing','new')),
 stage_job_id UUID NULL REFERENCES ml_jobs(id),
 stage_created BOOLEAN NOT NULL DEFAULT false,
 lease_token UUID NOT NULL DEFAULT gen_random_uuid(),
 attempts INTEGER NOT NULL DEFAULT 0,
 retry_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 last_error TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 UNIQUE(campaign_id,video_id)
);
CREATE INDEX voice_campaign_targets_pending_idx ON voice_campaign_targets(state,retry_at,created_at);
CREATE INDEX voice_campaign_targets_campaign_idx ON voice_campaign_targets(campaign_id,state);
ALTER TABLE ml_jobs ADD COLUMN voice_campaign_target_id UUID NULL REFERENCES voice_campaign_targets(id);
CREATE INDEX ml_jobs_voice_campaign_idx ON ml_jobs(voice_campaign_target_id) WHERE voice_campaign_target_id IS NOT NULL;
-- Record gallery changes, including a usable reference which produced zero matches.
ALTER TABLE voice_reference_embeddings ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
UPDATE voice_reference_embeddings e SET updated_at=r.created_at FROM voice_profile_references r WHERE r.id=e.reference_id;
-- +goose StatementBegin
CREATE FUNCTION rewind_voice_embedding_updated() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.updated_at=now(); RETURN NEW; END $$;
-- +goose StatementEnd
CREATE TRIGGER voice_embedding_updated BEFORE INSERT OR UPDATE ON voice_reference_embeddings FOR EACH ROW EXECUTE FUNCTION rewind_voice_embedding_updated();

-- +goose Down
DROP TRIGGER voice_embedding_updated ON voice_reference_embeddings;
DROP FUNCTION rewind_voice_embedding_updated();
ALTER TABLE voice_reference_embeddings DROP COLUMN updated_at;
ALTER TABLE ml_jobs DROP COLUMN voice_campaign_target_id;
DROP TABLE voice_campaign_targets;
DROP TABLE voice_campaigns;