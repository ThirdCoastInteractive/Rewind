-- +goose Up
CREATE TABLE transcript_mirror_clusters (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE transcript_mirrors (
    video_id uuid PRIMARY KEY REFERENCES videos(id) ON DELETE CASCADE,
    cluster_id uuid NOT NULL REFERENCES transcript_mirror_clusters(id) ON DELETE CASCADE,
    channel_id uuid REFERENCES channels(id) ON DELETE SET NULL,
    canonical boolean NOT NULL DEFAULT false,
    simhash bigint NOT NULL,
    text_hash text NOT NULL DEFAULT '',
    offset_seconds double precision,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX transcript_mirrors_cluster_idx ON transcript_mirrors (cluster_id);
CREATE INDEX transcript_mirrors_channel_idx ON transcript_mirrors (channel_id);
-- +goose Down
DROP TABLE IF EXISTS transcript_mirrors;
DROP TABLE IF EXISTS transcript_mirror_clusters;
