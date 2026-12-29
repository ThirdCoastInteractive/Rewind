-- Queries moved out of cmd/web/handlers/content/video_show.go.
-- The SQL text matches the previous Go statement.

-- source: showCandidateColumns
-- name: ShowCandidateColumns :many
SELECT c.id::text,
	       c.name,
	       (SELECT COUNT(*)::int FROM channels ch WHERE ch.creator_id = c.id),
	       EXISTS (SELECT 1 FROM person_shows h WHERE h.show_creator_id = c.id),
	       EXISTS (
	           SELECT 1
	           FROM people p
	           WHERE p.creator_id = c.id
	              OR (
	                  p.merged_into IS NULL
	                  AND NOT p.hidden
	                  AND btrim(c.name) <> ''
	                  AND (
	                      lower(btrim(p.name)) = lower(btrim(c.name))
	                      OR EXISTS (
	                          SELECT 1
	                          FROM unnest(p.aliases) AS alias
	                          WHERE btrim(alias) <> ''
	                            AND lower(btrim(alias)) = lower(btrim(c.name))
	                      )
	                  )
	              )
	       ),
	       c.archived_at IS NOT NULL
	FROM creators c;

-- source: inline:loadVideoShow
-- name: VideoShowLoadVideoShow :one
SELECT COALESCE(ch.creator_id::text,''), COALESCE(ch.uploader,'') FROM videos v LEFT JOIN channels ch ON ch.id=v.channel_row_id WHERE v.id=$1;

-- source: inline:loadVideoShowIDs
-- name: VideoShowLoadVideoShowIDs :one
SELECT COALESCE(v.show_creator_id::text, ''),
		       COALESCE(ch.creator_id::text, '')
		FROM videos v
		LEFT JOIN channels ch ON ch.id = v.channel_row_id
		WHERE v.id = $1;

-- source: inline:loadShowHostCreatorIDs
-- name: VideoShowLoadShowHostCreatorIDs :many
SELECT h.show_creator_id::text, p.creator_id::text
		FROM person_shows h
		JOIN people p ON p.id = h.person_id
		WHERE p.creator_id IS NOT NULL AND h.role = 'host';

-- source: inline:loadShowMates
-- name: VideoShowLoadShowMates :many
SELECT COALESCE(ch.creator_id::text, '')
		FROM transcript_mirrors mine
		JOIN transcript_mirror_clusters clusters ON clusters.id = mine.cluster_id
		JOIN transcript_mirrors mate ON mate.cluster_id = clusters.id AND mate.video_id <> mine.video_id
		JOIN videos mate_video ON mate_video.id = mate.video_id
		LEFT JOIN channels ch ON ch.id = mate_video.channel_row_id
		WHERE mine.video_id = $1;
