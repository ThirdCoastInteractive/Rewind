package templates

import (
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoid"
)

// Keep the full command in the expandable log, with the actual cause up front.
func downloadErrorSummary(raw string) string {
	message := collapseSpace(raw)
	if i := strings.LastIndex(message, "ERROR:"); i >= 0 && i+len("ERROR:") < len(message) {
		message = strings.TrimSpace(message[i+len("ERROR:"):])
	}
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "unable to download video subtitles") && strings.Contains(lower, "http error 429"):
		return "The source rate-limited the subtitle request (HTTP 429)."
	case strings.Contains(lower, "unable to download webpage") && strings.Contains(lower, "timed out"):
		return "The connection timed out while loading the video page."
	}
	return firstSentence(message, 160)
}

// collapseJobRows groups the jobs page by normalized source URL and job type.
// The newest row in input order is kept. DuplicateCount is the ×N size.
// Rows that already carry DuplicateCount from SQL contribute that weight,
// so collapsing a pre-grouped query does not double-count.
func collapseJobRows(rows []*db.ListRecentDownloadJobsRow) []*db.ListRecentDownloadJobsRow {
	if len(rows) == 0 {
		return rows
	}
	order := make([]string, 0, len(rows))
	grouped := make(map[string]*db.ListRecentDownloadJobsRow, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		key := normalizedJobSource(row.URL, row.Kind)
		weight := row.DuplicateCount
		if weight < 1 {
			weight = 1
		}
		if existing, ok := grouped[key]; ok {
			existing.DuplicateCount += weight
			continue
		}
		cp := *row
		cp.DuplicateCount = weight
		grouped[key] = &cp
		order = append(order, key)
	}
	out := make([]*db.ListRecentDownloadJobsRow, 0, len(order))
	for _, key := range order {
		out = append(out, grouped[key])
	}
	return out
}

func normalizedJobSource(rawURL, kind string) string {
	rawURL = strings.TrimSpace(rawURL)
	kind = strings.TrimSpace(kind)
	if norm, _, err := videoid.NormalizeSourceURL(rawURL); err == nil && strings.TrimSpace(norm) != "" {
		rawURL = norm
	}
	return rawURL + "\n" + kind
}

// DownloadJobFromListRow copies the download_jobs columns off a list row.
// The list query also returns duplicate_count, so sqlc does not embed DownloadJob.
func DownloadJobFromListRow(row *db.ListRecentDownloadJobsRow) *db.DownloadJob {
	return downloadJobPtr(row)
}

func downloadJobPtr(row *db.ListRecentDownloadJobsRow) *db.DownloadJob {
	if row == nil {
		return nil
	}
	job := db.DownloadJob{
		ID:            row.ID,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
		URL:           row.URL,
		ArchivedBy:    row.ArchivedBy,
		Status:        row.Status,
		Attempts:      row.Attempts,
		LastError:     row.LastError,
		StartedAt:     row.StartedAt,
		FinishedAt:    row.FinishedAt,
		SpoolDir:      row.SpoolDir,
		InfoJsonPath:  row.InfoJsonPath,
		VideoID:       row.VideoID,
		Refresh:       row.Refresh,
		ProcessPid:    row.ProcessPid,
		Archived:      row.Archived,
		ExtraArgs:     row.ExtraArgs,
		Kind:          row.Kind,
		ParentJobID:   row.ParentJobID,
		BatchLabel:    row.BatchLabel,
		BatchTotal:    row.BatchTotal,
		WatchID:       row.WatchID,
		DedupeKey:     row.DedupeKey,
		FinishPartial: row.FinishPartial,
	}
	return &job
}

// showsKickRecovery offers the action for Kick recording pages. The handler
// resolves the actual broadcast from the authorized video on submission.
func showsKickRecovery(raw string) bool {
	normalized, host, err := videoid.NormalizeSourceURL(raw)
	return err == nil && host == "kick.com" && (strings.Contains(normalized, "/videos/") ||
		strings.Contains(normalized, "/livestreams/"))
}

// Original media jobs can retain the live channel URL. Recovery is tied to
// the authorized video, never to whatever the channel is broadcasting now.
func kickMediaRecovery(job *db.DownloadJob) bool {
	if job.Kind != "video" || job.Refresh || !job.VideoID.Valid || (job.Status != db.JobStatusSucceeded && job.Status != db.JobStatusFailed) {
		return false
	}
	normalized, host, err := videoid.NormalizeSourceURL(job.URL)
	return err == nil && host == "kick.com" && (showsKickRecovery(job.URL) || videoid.IsLiveChannelURL(normalized))
}
