-- Queries moved out of cmd/web/handlers/api/vision_api/face_routes.go.

-- source: inline:registerFaceRoutes
-- name: FaceRoutesRegisterFaceRoutes :one
SELECT status,error,next_sample,interval_seconds,start_ts,end_ts,model_id,asset_fingerprint
FROM face_index_sets WHERE video_id=$1 ORDER BY updated_at DESC LIMIT 1;

-- source: inline:registerFaceRoutes
-- name: FaceRoutesRegisterFaceRoutes2 :one
SELECT status,last_error,model_digest,transcript_hash
FROM ml_jobs WHERE video_id=$1 AND kind='face_index' ORDER BY updated_at DESC LIMIT 1;

-- source: inline:registerFaceRoutes
-- name: FaceRoutesRegisterFaceRoutes3 :many
SELECT id, name, face_id FROM (
						SELECT DISTINCT ON (p.id) p.id, p.name, f.id AS face_id
						FROM face_observations f
						JOIN face_index_sets s ON s.id=f.set_id
						JOIN people p ON p.id=f.person_id
						WHERE s.video_id=$1 AND s.asset_fingerprint=$2 AND s.active AND s.status='succeeded'
						AND f.eligible AND NOT f.dismissed AND p.merged_into IS NULL
						ORDER BY p.id, f.score DESC NULLS LAST, f.sample_ts, f.id
					) found
					ORDER BY name, id;

-- source: inline:registerFaceRoutes
-- name: FaceRoutesRegisterFaceRoutes4 :one
SELECT s.video_id,s.id,f.frame_ref,f.box,f.width,f.height,f.sample_ts,s.asset_fingerprint,f.sample_index,f.face_index FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id WHERE f.id=$1;

-- source: inline:registerFaceRoutes
-- name: FaceRoutesRegisterFaceRoutes5 :one
SELECT p.name FROM people p WHERE p.id=$1 AND NOT p.hidden AND p.merged_into IS NULL AND btrim(p.name)<>'' AND (
				NOT EXISTS(SELECT 1 FROM face_observations any_face WHERE any_face.person_id=p.id)
				OR EXISTS(SELECT 1 FROM face_observations same_face JOIN face_index_sets same_set ON same_set.id=same_face.set_id JOIN videos same_video ON same_video.id=same_set.video_id WHERE same_face.person_id=p.id AND COALESCE(same_video.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=COALESCE($2::uuid,'00000000-0000-0000-0000-000000000000'::uuid))
			);
