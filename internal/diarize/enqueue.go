package diarize

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// EnqueueOutcome is the result of one missing-work enqueue.
// Status is queued, already_queued, already_present, or skipped.
// queued is true for a caller only when JobID is set and status is queued or already_queued.
// Priority on an existing row is left alone.
type EnqueueOutcome struct {
	JobID    string           `json:"job_id,omitempty"`
	Kind     string           `json:"kind"`
	Priority int              `json:"priority"`
	Status   string           `json:"status"`
	Reason   string           `json:"reason,omitempty"`
	Prereq   []EnqueueOutcome `json:"prereq_jobs,omitempty"`
}

// Enabled reports whether speaker detection is turned on.
func Enabled(ctx context.Context) bool {
	return runtimecfg.String(ctx, "diarize.model") == ModelNemotron3
}

// Digest is the sidecar fingerprint, or the model name when this process cannot see one.
func Digest(ctx context.Context) string {
	c := FromEnv()
	if c == nil || strings.TrimSpace(c.URL) == "" {
		return ModelNemotron3
	}
	models, err := c.Models(ctx)
	if err != nil {
		return ModelNemotron3
	}
	if fingerprint, ok := Ready(models.Models, ModelNemotron3); ok {
		return fingerprint
	}
	return ModelNemotron3
}

// diarizeAlreadyCovers reports whether stored turns already follow the current
// speaker policy. A blank stored fingerprint is covered and should be stamped
// with current. A different non-empty policy is not covered.
func diarizeAlreadyCovers(stored, current string) (present, stamp bool) {
	if current == "" || stored == current {
		return true, false
	}
	if stored == "" {
		return true, true
	}
	return false, false
}

// stampSpeakerAnalysis writes the current policy onto a blank speaker row.
// Tests replace it. The update itself changes only a blank fingerprint.
var stampSpeakerAnalysis = func(ctx context.Context, q *db.Queries, videoID pgtype.UUID, fingerprint string) error {
	if q == nil {
		return errors.New("speaker analysis fingerprint was not stamped")
	}
	return q.StampSpeakerAnalysisFingerprint(ctx, &db.StampSpeakerAnalysisFingerprintParams{VideoID: videoID, AnalysisFingerprint: fingerprint})
}

// SpeakersCurrent reports whether stored turns already describe this media file.
// A model-fingerprint change alone is not enough to call them missing.
func SpeakersCurrent(modelFP, sourceFP, mediaFP string, turns []byte) bool {
	if strings.TrimSpace(sourceFP) == "" || strings.TrimSpace(mediaFP) == "" || sourceFP != mediaFP {
		return false
	}
	if strings.TrimSpace(modelFP) == "" {
		return false
	}
	var parsed []Turn
	if json.Unmarshal(turns, &parsed) != nil {
		return false
	}
	return ValidateTurns(parsed) == nil
}

// enqueueDB is the read side of diarize enqueue. *db.Queries implements it.
type enqueueDB interface {
	GetVideoByID(ctx context.Context, id pgtype.UUID) (*db.Video, error)
	GetSpeakerTurns(ctx context.Context, videoID pgtype.UUID) (*db.GetSpeakerTurnsRow, error)
}

// enqueueReader is replaced by tests. Production passes *db.Queries through.
var enqueueReader = func(q *db.Queries) enqueueDB { return q }

// EnqueueIfMissing queues speaker detection for one video that has no current turns.
// Repeat calls keep the same job identity. Model digest does not follow the sidecar.
// Archive backfill stays on diarize.backfill.
func EnqueueIfMissing(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) error {
	_, err := EnqueueIfMissingOutcome(ctx, q, videoID, mediaPath)
	return err
}

// EnqueueIfMissingOutcome is EnqueueIfMissing plus the job identity.
// No explicit priority is passed, so the diarize job uses RunnablePriority.
// An existing row is not rewritten.
func EnqueueIfMissingOutcome(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) (EnqueueOutcome, error) {
	out := EnqueueOutcome{Kind: plugin.KindDiarize, Priority: RunnablePriority}
	if q == nil || !videoID.Valid {
		out.Status = "skipped"
		out.Reason = "missing video"
		return out, nil
	}
	if !Enabled(ctx) {
		out.Status = "skipped"
		out.Reason = "speaker detection is turned off"
		return out, nil
	}
	out, err := enqueueDiarize(ctx, enqueueReader(q), q, videoID, mediaPath, PromptVersion, false, 0)
	if err != nil {
		return EnqueueOutcome{}, err
	}
	return out, nil
}

// EnqueueOnDemand queues speaker detection at RunnablePriority.
// A parked row for this file is moved to that priority so the click can run.
// EnqueueAgain stays on the parked Priority for archive backfill.
func EnqueueOnDemand(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) (EnqueueOutcome, error) {
	out := EnqueueOutcome{Kind: plugin.KindDiarize, Priority: int(RunnablePriority)}
	if q == nil || !videoID.Valid {
		out.Status = "skipped"
		out.Reason = "missing video"
		return out, errors.New("missing video")
	}
	if !Enabled(ctx) {
		out.Status = "skipped"
		out.Reason = "speaker detection is turned off"
		return out, errors.New("speaker detection is turned off")
	}
	out, err := enqueueDiarize(ctx, enqueueReader(q), q, videoID, mediaPath, PromptVersion, true, RunnablePriority)
	if err != nil {
		return EnqueueOutcome{}, err
	}
	if err = unparkJob(ctx, q, out.JobID, RunnablePriority); err != nil {
		return EnqueueOutcome{}, err
	}
	out.Priority = int(RunnablePriority)
	return out, nil
}

// unparkJob moves one claimable job under the parked line.
// An empty id, or a row that is not claimable yet, is left alone.
func unparkJob(ctx context.Context, q *db.Queries, jobID string, priority int32) error {
	if q == nil || strings.TrimSpace(jobID) == "" || priority <= 0 || priority >= 200 {
		return nil
	}
	var id pgtype.UUID
	if err := id.Scan(strings.TrimSpace(jobID)); err != nil || !id.Valid {
		return nil
	}
	_, err := q.SetMLJobPriority(ctx, &db.SetMLJobPriorityParams{Priority: priority, ID: id})
	return err
}

// EnqueueAgain queues speaker detection even when turns are already saved.
func EnqueueAgain(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) error {
	if q == nil || !videoID.Valid {
		return errors.New("missing video")
	}
	if !Enabled(ctx) {
		return errors.New("speaker detection is turned off")
	}
	_, err := enqueueDiarize(ctx, enqueueReader(q), q, videoID, mediaPath, PromptVersion, true, Priority)
	return err
}

// EnqueueAgainWithMax queues speaker detection the way EnqueueAgain does.
// Caps 1..19 are stored on the job as PromptVersion plus ";max_speakers=N".
// 0 and 20 keep PromptVersion. The worker treats that plain version as 20.
func EnqueueAgainWithMax(ctx context.Context, q *db.Queries, videoID, mediaPath string, maxSpeakers int) error {
	if q == nil || strings.TrimSpace(videoID) == "" {
		return errors.New("missing video")
	}
	parsed, err := uuid.Parse(strings.TrimSpace(videoID))
	if err != nil {
		return errors.New("missing video")
	}
	id := pgtype.UUID{Bytes: [16]byte(parsed), Valid: true}
	if !Enabled(ctx) {
		return errors.New("speaker detection is turned off")
	}
	_, err = enqueueDiarize(ctx, enqueueReader(q), q, id, mediaPath, promptVersionForSpeakers(maxSpeakers), true, Priority)
	return err
}

// enqueueDiarize inserts or requeues one diarize job. again uses Requeue so a
// failed, cancelled, or succeeded row is queued again. Model digest is never Digest.
// priority 0 is RunnablePriority. An explicit priority, including Priority, is kept.
// The insert does not update an existing row.
func enqueueDiarize(ctx context.Context, q enqueueDB, queries *db.Queries, videoID pgtype.UUID, mediaPath, prompt string, again bool, priority int32) (EnqueueOutcome, error) {
	if priority <= 0 {
		priority = RunnablePriority
	}
	out := EnqueueOutcome{Kind: plugin.KindDiarize, Priority: int(priority)}
	mediaFP, err := mediaFingerprint(ctx, q, videoID, mediaPath)
	if err != nil {
		return EnqueueOutcome{}, err
	}
	if mediaFP == "" {
		if again {
			return EnqueueOutcome{}, errors.New("no video file to scan for speakers")
		}
		out.Status = "skipped"
		out.Reason = "no video file to scan for speakers"
		return out, nil
	}
	analysisFP := ""
	switch reader := q.(type) {
	case *db.Queries:
		analysisFP, err = CurrentAnalysisFingerprint(ctx, reader, videoID, mediaFP)
		if err != nil && !strings.Contains(err.Error(), "waiting_assets") {
			return EnqueueOutcome{}, err
		}
	case interface{ AnalysisFingerprint() string }:
		analysisFP = reader.AnalysisFingerprint()
	}
	if !again {
		row, err := q.GetSpeakerTurns(ctx, videoID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return EnqueueOutcome{}, err
		default:
			if row != nil && SpeakersCurrent(row.Fingerprint, row.SourceFingerprint, mediaFP, row.Turns) {
				present, stamp := diarizeAlreadyCovers(row.AnalysisFingerprint, analysisFP)
				if present {
					if stamp {
						if err = stampSpeakerAnalysis(ctx, queries, videoID, analysisFP); err != nil {
							return EnqueueOutcome{}, err
						}
					}
					out.Status = "already_present"
					out.Reason = "turns already describe this file"
					return out, nil
				}
			}
		}
	}
	inputHash := mediaFP
	if analysisFP != "" {
		inputHash += ":" + analysisFP
	}
	job := plugin.Job{
		VideoID:       uuid.UUID(videoID.Bytes).String(),
		Kind:          plugin.KindDiarize,
		Priority:      priority,
		InputHash:     inputHash,
		ModelDigest:   ModelNemotron3,
		PromptVersion: prompt,
	}
	if again {
		if err = plugin.Requeue(ctx, job); err != nil {
			return EnqueueOutcome{}, err
		}
		out.Status = "queued"
		if id := queuedJobID(ctx, queries, job); id != "" {
			out.JobID = id
		}
		return out, nil
	}
	done, err := finishEnqueue(ctx, queries, job, "diarize job was not inserted")
	if err != nil {
		return EnqueueOutcome{}, err
	}
	return done, nil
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

func queuedJobID(ctx context.Context, q *db.Queries, job plugin.Job) string {
	found := findJob(ctx, q, job)
	if found == nil || !found.ID.Valid {
		return ""
	}
	return uuid.UUID(found.ID.Bytes).String()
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

// promptVersionForSpeakers records a non-default cap. 0 and 20 stay plain.
func promptVersionForSpeakers(maxSpeakers int) string {
	if maxSpeakers >= 1 && maxSpeakers < MaxSpeakers {
		return PromptVersion + ";max_speakers=" + strconv.Itoa(maxSpeakers)
	}
	return PromptVersion
}

// MaxSpeakersFromPrompt reads a ";max_speakers=N" suffix. A missing suffix is 20.
func MaxSpeakersFromPrompt(version string) int {
	const mark = ";max_speakers="
	i := strings.LastIndex(version, mark)
	if i < 0 {
		return MaxSpeakers
	}
	raw := version[i+len(mark):]
	if cut := strings.IndexByte(raw, ';'); cut >= 0 {
		raw = raw[:cut]
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return MaxSpeakers
	}
	return clampMaxSpeakers(n)
}

func mediaFingerprint(ctx context.Context, q enqueueDB, videoID pgtype.UUID, mediaPath string) (string, error) {
	if fp, err := audioevents.FingerprintFile(mediaPath); err == nil {
		return fp, nil
	}
	if q == nil {
		return "", nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	if video == nil {
		return "", nil
	}
	if video.VideoPath != nil {
		if fp, err := audioevents.FingerprintFile(*video.VideoPath); err == nil {
			return fp, nil
		}
	}
	turns, err := q.GetSpeakerTurns(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	if turns != nil {
		if fp := strings.TrimSpace(turns.SourceFingerprint); fp != "" {
			return fp, nil
		}
	}
	return "", nil
}
