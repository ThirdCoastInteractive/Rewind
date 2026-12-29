-- name: CopyClipForUser :one
INSERT INTO clips(video_id,start_ts,end_ts,duration,title,description,color,tags,created_by,crops,filter_stack,shot_list,source,source_ref)
SELECT c.video_id,c.start_ts,c.end_ts,c.duration,c.title,c.description,c.color,c.tags,sqlc.arg(created_by),c.crops,c.filter_stack,c.shot_list,'user',c.id::text
FROM clips c WHERE c.id=sqlc.arg(id) RETURNING *;
