-- Queries moved out of cmd/web/handlers/content/analyzer_channel.go.
-- The SQL text matches the previous Go statement.

-- source: analyzerChannelMembershipSQL
-- name: AnalyzerChannelMembership :one
SELECT count(*)::int, (array_agg(channel_row_id))[1]
FROM (SELECT DISTINCT channel_row_id FROM videos
      WHERE uploader=$1 AND media <> 'metadata' AND channel_row_id IS NOT NULL
      LIMIT 2) memberships;
