-- +goose Up
DROP INDEX caption_presets_owner_scope_name_uidx;
CREATE UNIQUE INDEX caption_presets_owner_scope_name_uidx
    ON caption_presets (created_by, COALESCE(show_creator_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(btrim(regexp_replace(name, '[-[:space:]]+', ' ', 'g'))));

-- +goose Down
DROP INDEX IF EXISTS caption_presets_owner_scope_name_uidx;
CREATE UNIQUE INDEX caption_presets_owner_scope_name_uidx
    ON caption_presets (created_by, COALESCE(show_creator_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(name));
