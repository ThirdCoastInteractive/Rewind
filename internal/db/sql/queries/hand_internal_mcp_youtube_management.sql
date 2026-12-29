-- Queries moved out of internal/mcp/youtube_management.go.
-- The SQL text matches the previous Go statement.

-- source: inline:authorizeYouTubeVideoVisibility
-- name: YoutubeManagementAuthorizeYouTubeVideoVisibility :one
SELECT EXISTS (
    SELECT 1 FROM youtube_uploads yu
    WHERE yu.youtube_video_id = $1 AND yu.status = 'uploaded'
      AND ((yu.export_kind = 'clip' AND EXISTS (
            SELECT 1 FROM clip_exports ce WHERE ce.id = yu.export_id AND ce.created_by = $2
          )) OR (yu.export_kind = 'stitch' AND EXISTS (
            SELECT 1 FROM stitch_jobs sj
            WHERE sj.id = yu.export_id AND (
              sj.created_by = $2 OR EXISTS (
                SELECT 1 FROM stitch_project_grants grant_row
                WHERE grant_row.project_id = sj.project_id AND grant_row.user_id = $2
              )
            )
          )))
);
