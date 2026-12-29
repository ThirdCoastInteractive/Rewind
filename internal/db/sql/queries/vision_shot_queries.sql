-- name: CopyVisualEmbedding :exec
INSERT INTO visual_frame_embeddings(set_id, sample_index, sample_ts, frame_ref, embedding)
SELECT sqlc.arg(set_id), sqlc.arg(sample_index), sqlc.arg(sample_ts), src.frame_ref, src.embedding
FROM visual_frame_embeddings src
WHERE src.set_id = sqlc.arg(set_id) AND src.sample_index = sqlc.arg(source_index)
ON CONFLICT (set_id, sample_index) DO NOTHING;
