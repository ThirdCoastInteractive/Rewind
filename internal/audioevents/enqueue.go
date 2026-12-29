package audioevents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// EnqueueOutcome is the result of one missing-work enqueue.
// Status is queued, already_queued, already_present, or skipped.
// A queued status has a job id. Priority is not rewritten on an existing row.
type EnqueueOutcome struct {
	JobID    string           `json:"job_id,omitempty"`
	Kind     string           `json:"kind"`
	Priority int              `json:"priority"`
	Status   string           `json:"status"`
	Reason   string           `json:"reason,omitempty"`
	Prereq   []EnqueueOutcome `json:"prereq_jobs,omitempty"`
}

// Enabled reports whether YAMNet event extraction is turned on.
func Enabled(ctx context.Context) bool {
	return runtimecfg.String(ctx, "audio_events.model") == ModelYAMNet
}

// Digest is the sidecar fingerprint, or the model name when this process cannot see one.
func Digest(ctx context.Context) string {
	c := FromEnv()
	if c != nil && c.URL != "" {
		models, err := c.Models(ctx)
		if err == nil {
			if digest, ok := Ready(models.Models, ModelYAMNet); ok {
				return digest
			}
		}
	}
	return ModelYAMNet
}

// ConfigHash is the queue identity for the current event configuration.
func ConfigHash() string {
	sum := sha256.Sum256([]byte(ConfigVersion))
	return hex.EncodeToString(sum[:])
}

// SetCurrent reports whether a succeeded event set already covers this file and config.
// The model fingerprint is ignored: a weight change is a backfill, not a missing result.
func SetCurrent(status, sourceFingerprint, configHash, mediaFingerprint, wantConfig string) bool {
	return status == "succeeded" &&
		sourceFingerprint != "" &&
		sourceFingerprint == mediaFingerprint &&
		configHash == wantConfig
}

// EnqueueIfMissing queues sound events when this file has no succeeded set for the
// current detector config. Opening a video uses this so a digest the web process
// cannot see does not schedule a second run.
func EnqueueIfMissing(ctx context.Context, q *db.Queries, videoID pgtype.UUID, path string) error {
	_, err := EnqueueIfMissingOutcome(ctx, q, videoID, path)
	return err
}

// EnqueueIfMissingOutcome is EnqueueIfMissing plus the job identity.
// A caller that does not pass a priority gets RunnablePriority.
// EnqueueForFile still passes Priority, so archive backfill stays parked.
func EnqueueIfMissingOutcome(ctx context.Context, q *db.Queries, videoID pgtype.UUID, path string) (EnqueueOutcome, error) {
	out := EnqueueOutcome{Kind: plugin.KindAudioEvents, Priority: int(RunnablePriority)}
	if q == nil || !videoID.Valid {
		out.Status = "skipped"
		out.Reason = "missing video"
		return out, nil
	}
	if !Enabled(ctx) {
		out.Status = "skipped"
		out.Reason = "sound event detection is turned off"
		return out, nil
	}
	path = strings.TrimSpace(path)
	if path == "" {
		out.Status = "skipped"
		out.Reason = "no video file for sound events"
		return out, nil
	}
	fingerprint, err := FingerprintFile(path)
	if err != nil {
		return EnqueueOutcome{}, fmt.Errorf("media source fingerprint: %w", err)
	}
	set, err := q.GetLatestAudioEventSet(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return EnqueueOutcome{}, err
	}
	if err == nil && set != nil && SetCurrent(set.Status, set.SourceFingerprint, set.ConfigHash, fingerprint, ConfigHash()) {
		out.Status = "already_present"
		out.Reason = "sound events already cover this file"
		return out, nil
	}
	return enqueueForFile(ctx, q, videoID, path, Digest(ctx), 0)
}

// EnqueueForFile queues one audio_events job. The kind, priority, and hashes match
// the ml worker so ON CONFLICT keeps a single row. An empty digest is not queued.
// Priority is the parked backfill value. A missing-work caller uses RunnablePriority.
func EnqueueForFile(ctx context.Context, q *db.Queries, videoID pgtype.UUID, path, digest string) error {
	_, err := enqueueForFile(ctx, q, videoID, path, digest, Priority)
	return err
}

// enqueueForFile inserts one audio_events job at priority.
// Zero means RunnablePriority. An existing row is not updated.
func enqueueForFile(ctx context.Context, q *db.Queries, videoID pgtype.UUID, path, digest string, priority int32) (EnqueueOutcome, error) {
	if priority <= 0 {
		priority = RunnablePriority
	}
	out := EnqueueOutcome{Kind: plugin.KindAudioEvents, Priority: int(priority)}
	if q == nil || !videoID.Valid {
		out.Status = "skipped"
		out.Reason = "missing video"
		return out, nil
	}
	if !Enabled(ctx) {
		out.Status = "skipped"
		out.Reason = "sound event detection is turned off"
		return out, nil
	}
	digest = strings.TrimSpace(digest)
	if digest == "" {
		out.Status = "skipped"
		out.Reason = "sound event model is not available"
		return out, nil
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return EnqueueOutcome{}, fmt.Errorf("waiting_assets: no video file")
	}
	fingerprint, err := FingerprintFile(path)
	if err != nil {
		return EnqueueOutcome{}, fmt.Errorf("media source fingerprint: %w", err)
	}
	succeeded, err := q.AudioEventSetSucceeded(ctx, &db.AudioEventSetSucceededParams{
		VideoID: videoID, SourceFingerprint: fingerprint, ModelDigest: digest,
		ConfigHash: ConfigHash(),
	})
	if err != nil {
		return EnqueueOutcome{}, err
	}
	if succeeded {
		out.Status = "already_present"
		out.Reason = "sound events already cover this file"
		return out, nil
	}
	job := plugin.Job{
		VideoID:       uuid.UUID(videoID.Bytes).String(),
		Kind:          plugin.KindAudioEvents,
		Priority:      priority,
		InputHash:     fingerprint,
		ModelDigest:   digest,
		PromptVersion: ConfigVersion,
	}
	return finishEnqueue(ctx, q, job, "audio events job was not inserted")
}

// EnqueueAgain queues sound events at runnable priority even when a succeeded set already covers this file.
func EnqueueAgain(ctx context.Context, q *db.Queries, videoID pgtype.UUID, path string) error {
	if q == nil {
		return fmt.Errorf("missing video")
	}
	if !Enabled(ctx) {
		return fmt.Errorf("sound event detection is turned off")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("no video file for sound events")
	}
	fingerprint, err := FingerprintFile(path)
	if err != nil {
		return fmt.Errorf("media source fingerprint: %w", err)
	}
	digest := strings.TrimSpace(Digest(ctx))
	if digest == "" {
		return fmt.Errorf("sound event model is not available")
	}
	job := plugin.Job{
		VideoID:       uuid.UUID(videoID.Bytes).String(),
		Kind:          plugin.KindAudioEvents,
		Priority:      RunnablePriority,
		InputHash:     fingerprint,
		ModelDigest:   digest,
		PromptVersion: ConfigVersion,
	}
	if err := plugin.Requeue(ctx, job); err != nil {
		return err
	}
	if found := findJob(ctx, q, job); found != nil && found.ID.Valid && found.Priority > RunnablePriority {
		_, _ = q.SetMLJobPriority(ctx, &db.SetMLJobPriorityParams{Priority: RunnablePriority, ID: found.ID})
	}
	return nil
}

// finishEnqueue reports queued only when the plugin or the job row has an id.
// An empty plugin id with no matching row is skipped. Existing rows are not updated.
func finishEnqueue(ctx context.Context, q *db.Queries, job plugin.Job, missingReason string) (EnqueueOutcome, error) {
	before := findJob(ctx, q, job)
	id, err := plugin.EnqueueID(ctx, job)
	if err != nil {
		return EnqueueOutcome{}, err
	}
	out := EnqueueOutcome{Kind: job.Kind, Priority: int(job.Priority), JobID: strings.TrimSpace(id)}
	if out.JobID != "" {
		out.Status = "queued"
		return out, nil
	}
	found := findJob(ctx, q, job)
	if found == nil || !found.ID.Valid {
		out.Status = "skipped"
		out.Reason = missingReason
		return out, nil
	}
	out.JobID = uuid.UUID(found.ID.Bytes).String()
	out.Priority = int(found.Priority)
	if before != nil && before.ID == found.ID {
		out.Status = "already_queued"
		return out, nil
	}
	out.Status = "queued"
	return out, nil
}

func findJob(ctx context.Context, q *db.Queries, job plugin.Job) *db.MlJob {
	var id pgtype.UUID
	if err := id.Scan(job.VideoID); err != nil || !id.Valid {
		return nil
	}
	jobs, err := listJobs(ctx, q, id)
	if err != nil {
		return nil
	}
	for _, row := range jobs {
		if row == nil || !row.ID.Valid || row.Kind != job.Kind || row.InputHash != job.InputHash || row.ModelDigest != job.ModelDigest || row.PromptVersion != job.PromptVersion || row.TranscriptHash != job.TranscriptHash {
			continue
		}
		return row
	}
	return nil
}

// listJobs reads ml_jobs. A nil driver, used by enqueue tests, is no rows.
func listJobs(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (jobs []*db.MlJob, err error) {
	if q == nil || !videoID.Valid {
		return nil, nil
	}
	defer func() {
		if recover() != nil {
			jobs, err = nil, nil
		}
	}()
	return q.ListMLJobsForVideo(ctx, videoID)
}
