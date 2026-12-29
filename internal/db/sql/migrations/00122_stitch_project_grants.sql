-- +goose Up
CREATE TABLE stitch_project_grants (
    project_id UUID NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role = 'editor'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, user_id)
);
CREATE INDEX stitch_project_grants_user_idx ON stitch_project_grants (user_id, project_id);

CREATE TABLE stitch_project_placements (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    project_id UUID NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
    folder_id UUID REFERENCES stitch_folders(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, project_id)
);
-- +goose Down
DROP TABLE IF EXISTS stitch_project_placements;
DROP TABLE IF EXISTS stitch_project_grants;
