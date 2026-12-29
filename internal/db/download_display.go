package db

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// IsAssetJobParent identifies the synthetic download row used by asset jobs.
func IsAssetJobParent(job *DownloadJob) bool {
	return job != nil && job.Refresh && job.Attempts == 0 && !job.StartedAt.Valid && !job.FinishedAt.Valid &&
		(job.SpoolDir == nil || strings.TrimSpace(*job.SpoolDir) == "") &&
		(job.InfoJsonPath == nil || strings.TrimSpace(*job.InfoJsonPath) == "") && job.VideoID.Valid
}

// GetDownloadJobDisplay projects asset work onto its legacy parent for display.
// It never changes the download row or makes it eligible for download workers.
func (q *Queries) GetDownloadJobDisplay(ctx context.Context, id pgtype.UUID) (*DownloadJob, error) {
	job, err := q.GetDownloadJobByID(ctx, id)
	if err != nil || !IsAssetJobParent(job) {
		return job, err
	}
	job.Kind = "assets"
	overlay, err := q.DownloadDisplayGetDownloadJobDisplay(ctx, id)
	if err == nil && overlay != nil {
		job.Status = overlay.Status
		job.Attempts = overlay.Attempts
		job.StartedAt = overlay.StartedAt
		job.FinishedAt = overlay.FinishedAt
		job.UpdatedAt = overlay.UpdatedAt
		job.LastError = overlay.LastError
	}
	if errors.Is(err, pgx.ErrNoRows) {
		job.Status = JobStatusFailed
		message := "Asset job record is missing; download completion is unknown."
		job.LastError = &message
		return job, nil
	}
	return job, err
}

// GetDownloadJobDetail loads the download and the ingest attempts started by it.
func (q *Queries) GetDownloadJobDetail(ctx context.Context, id pgtype.UUID) (*DownloadJob, []*ListDownloadJobStagesRow, bool, error) {
	job, err := q.GetDownloadJobDisplay(ctx, id)
	if err != nil {
		return nil, nil, false, err
	}
	var stages []*ListDownloadJobStagesRow
	if job.Kind == "video" {
		stages, err = q.ListDownloadJobStages(ctx, id)
		if err != nil {
			return nil, nil, false, err
		}
	}
	var videoAvailable bool
	if job.VideoID.Valid {
		_, err = q.GetVideoPreviewMetadata(ctx, job.VideoID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, false, err
		}
		videoAvailable = err == nil
	}
	return job, stages, videoAvailable, nil
}
