package templates

import (
	"fmt"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
)

// ingestJobLabel is the pool, scope, step, and percent line for one ingest row.
func ingestJobLabel(job *db.IngestJob) string {
	if job == nil {
		return ""
	}
	pool := "ingest"
	scope := ""
	if job.AssetScope != nil {
		scope = strings.TrimSpace(*job.AssetScope)
	}
	if scope != "" {
		pool = "asset"
	}
	label := pool
	if scope != "" {
		label += " · " + scope
	}
	if step, pct, ok := ingest.ParseIngestProgress(job.Progress); ok {
		label += fmt.Sprintf(" · %s %.0f%%", step, pct)
	}
	return label
}

// videoArchiveStatus follows the latest source download and its main ingest.
// Metadata refreshes and derived asset attempts have their own history rows.
func videoArchiveStatus(jobs []*db.DownloadJob, ingests map[string][]*db.IngestJob) (*db.DownloadJob, *db.IngestJob, string, string) {
	for _, job := range jobs {
		if job == nil || job.Refresh {
			continue
		}
		switch job.Kind {
		case "", "video", "upload":
		default:
			continue
		}
		// An explicit retry keeps the job ID. Until it succeeds, the old
		// ingest result belongs to a previous download attempt.
		if job.Status != db.JobStatusSucceeded {
			detail := ""
			if job.LastError != nil {
				detail = firstSentence(collapseSpace(*job.LastError), 240)
			}
			return job, nil, "Media download · " + string(job.Status), detail
		}
		for _, ingest := range ingests[job.ID.String()] {
			if ingest == nil || (ingest.AssetScope != nil && strings.TrimSpace(*ingest.AssetScope) != "") {
				continue
			}
			switch ingest.Status {
			case "succeeded":
				return job, ingest, "Source archived", ""
			case "processing":
				return job, ingest, "Archiving the source", ingestJobLabel(ingest)
			case "failed", "error":
				if ingest.LastError != nil {
					if strings.Contains(*ingest.LastError, "input/output error") {
						return job, ingest, "Media ingest failed", "The archive disk returned an I/O error."
					}
					return job, ingest, "Media ingest failed", firstSentence(collapseSpace(*ingest.LastError), 240)
				}
				return job, ingest, "Media ingest failed", ""
			default:
				return job, ingest, "Media ingest · " + string(ingest.Status), ""
			}
		}
		return job, nil, "Download complete", "Waiting for media ingest."
	}
	return nil, nil, "", ""
}

func downloadHistoryKind(job *db.DownloadJob) string {
	switch {
	case job.Kind == "assets" || db.IsAssetJobParent(job):
		return "Media assets"
	case job.Kind == "metadata" || job.Refresh:
		return "Metadata only"
	case job.Kind == "video" || job.Kind == "":
		return "Media download"
	default:
		return job.Kind
	}
}
