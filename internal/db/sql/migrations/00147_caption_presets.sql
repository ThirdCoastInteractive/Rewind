-- +goose Up
CREATE TABLE caption_presets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    show_creator_id UUID REFERENCES creators(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (length(trim(name)) BETWEEN 1 AND 80),
    style JSONB NOT NULL,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX caption_presets_owner_scope_name_uidx
    ON caption_presets (created_by, COALESCE(show_creator_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(name));
CREATE INDEX caption_presets_scope_updated_idx
    ON caption_presets (show_creator_id, updated_at DESC);

-- +goose Down
DROP TABLE IF EXISTS caption_presets;
