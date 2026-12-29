package archive

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
)

// ClaimedMLJob is one ml_jobs row locked for an external worker.
type ClaimedMLJob struct {
	ID, Lease, VideoID, Kind, Checkpoint string
	Attempts                             int32
}

// ReleaseDailyLimitJobs pulls quota waits that are parked well past a short
// retry forward to now. A paid plan can then claim them without waiting for
// the next UTC midnight. A wait of fifteen minutes or less is left alone.
func ReleaseDailyLimitJobs(ctx context.Context) error {
	dbc, err := boundDB()
	if err != nil {
		return err
	}
	err = sqlcQueries(dbc).ReleaseDailyLimit(ctx)
	return err
}

// ParkMLKinds upserts ml_runtime_health so ClaimMLJob skips each kind until
// retry_at (now()+365 days). last_error is workers-ai.
func ParkMLKinds(ctx context.Context, kinds []string) error {
	dbc, err := boundDB()
	if err != nil {
		return err
	}
	var list []string
	for _, kind := range kinds {
		kind = strings.TrimSpace(kind)
		if kind == "" {
			continue
		}
		list = append(list, kind)
	}
	if len(list) == 0 {
		return nil
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, kind := range list {
		if err := sqlcQueries(tx).ParkMLKindArgs(ctx, kind); err != nil {
			return fmt.Errorf("archive: park ml kind %s: %w", kind, err)
		}
	}
	return tx.Commit(ctx)
}

// ClaimParkedMLJob claims one ready job of the given kinds.
// It does not consult ml_runtime_health. No ready row returns (nil, nil).
// A processing row whose lock is older than 15 minutes is queued again first.
func ClaimParkedMLJob(ctx context.Context, workerID string, kinds []string) (*ClaimedMLJob, error) {
	dbc, err := boundDB()
	if err != nil {
		return nil, err
	}
	if len(kinds) == 0 {
		return nil, nil
	}
	if err := sqlcQueries(dbc).ReapStaleMLJobs(ctx); err != nil {
		return nil, err
	}
	var job ClaimedMLJob
	err = func() error {
		v, err := sqlcQueries(dbc).ClaimParkedMLJobArgs(ctx, workerID, kinds)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&job.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&job.Lease, v.LeaseToken); err != nil {
			return err
		}
		if err = sqlcAssign(&job.VideoID, v.VideoID); err != nil {
			return err
		}
		if err = sqlcAssign(&job.Kind, v.Kind); err != nil {
			return err
		}
		if err = sqlcAssign(&job.Checkpoint, v.Checkpoint); err != nil {
			return err
		}
		if err = sqlcAssign(&job.Attempts, v.Attempts); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// HeartbeatMLJob refreshes the processing lease. A missing row or wrong lease is an error.
func HeartbeatMLJob(ctx context.Context, id, lease string) error {
	dbc, err := boundDB()
	if err != nil {
		return err
	}
	jobID, err := parsePGUUID(id)
	if err != nil {
		return err
	}
	leaseID, err := parsePGUUID(lease)
	if err != nil {
		return err
	}
	n, err := dbc.Queries(ctx).HeartbeatMLJob(ctx, &db.HeartbeatMLJobParams{ID: jobID, LeaseToken: leaseID})
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("archive: ml job not processing for this lease")
	}
	return nil
}

// RuntimeFailureCap is the number of sidecar restarts recorded while a runtime
// stays down. Further down probes refresh the error and do not add another try.
const RuntimeFailureCap int32 = 5

// RuntimeObservation is one sidecar's visible health. Status is "up" or "down".
// CountFailure is set only on a restart attempt. ClearCap zeros that counter
// after the runtime has stayed up; a single successful probe must not.
type RuntimeObservation struct {
	Name         string
	Status       string
	LastError    string
	CountFailure bool
	ClearCap     bool
}

// RuntimeView is one runtime in the health payload.
type RuntimeView struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	LastError string `json:"last_error"`
}

// RuntimeHealthView is the health payload. Every runtime is up or down.
type RuntimeHealthView struct {
	Runtimes []RuntimeView `json:"runtimes"`
}

// CanonicalRuntimes is the order of the health payload.
var CanonicalRuntimes = []string{
	"textcls", "sentiment", "toxicity",
	"ollama", "vision", "diarize", "audio_events", "whisper", "voice_match",
}

// RuntimeJobUpdate is reserved for compatibility with existing supervisor callers.
type RuntimeJobUpdate struct{}

// TextclsJobKinds are the sentiment and toxicity queues that share the sidecar.
func TextclsJobKinds() []string {
	return []string{"comment_classify", "speech_tone"}
}

func runtimeJobKinds(runtime string) []string {
	switch runtime {
	case "textcls":
		return []string{"comment_classify", "speech_tone"}
	case "diarize":
		return []string{"diarize", "voice_match"}
	case "audio_events":
		return []string{"audio_events"}
	case "vision":
		return []string{"visual_index", "face_index"}
	case "ollama":
		return []string{"context_windows", "clip_judgment"}
	default:
		return nil
	}
}

// RecordRuntimeHealth writes probe state and parks/releases associated jobs.
func RecordRuntimeHealth(ctx context.Context, dbc *db.DatabaseConnection, obs []RuntimeObservation, jobs RuntimeJobUpdate) error {
	if dbc == nil {
		return fmt.Errorf("archive: database not bound")
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := RecordRuntimeHealthTx(ctx, tx, obs, jobs); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RecordRuntimeHealthTx updates runtime state and parked jobs in an existing transaction.
func RecordRuntimeHealthTx(ctx context.Context, tx pgx.Tx, obs []RuntimeObservation, _ RuntimeJobUpdate) error {
	if tx == nil {
		return fmt.Errorf("archive: transaction not bound")
	}
	for _, ob := range obs {
		name := strings.TrimSpace(ob.Name)
		if name == "" {
			continue
		}
		healthNames := append([]string{name}, runtimeJobKinds(name)...)
		if ob.Status == "up" {
			seen := map[string]bool{}
			for _, healthName := range healthNames {
				if seen[healthName] {
					continue
				}
				seen[healthName] = true
				if err := sqlcQueries(tx).UpsertRuntimeUpArgs(ctx, healthName, ob.ClearCap); err != nil {
					return fmt.Errorf("archive: runtime health %s: %w", healthName, err)
				}
			}
			if kinds := runtimeJobKinds(name); len(kinds) > 0 {
				if err := sqlcQueries(tx).ReleaseRuntimeJobsArgs(ctx, name, kinds); err != nil {
					return fmt.Errorf("archive: release runtime jobs %s: %w", name, err)
				}
			}
			continue
		}
		last := strings.TrimSpace(ob.LastError)
		if last == "" {
			last = name + " runtime is down"
		}
		inc := int32(0)
		if ob.CountFailure {
			inc = 1
		}
		seen := map[string]bool{}
		for _, healthName := range healthNames {
			if seen[healthName] {
				continue
			}
			seen[healthName] = true
			if err := sqlcQueries(tx).UpsertRuntimeDownArgs(ctx, healthName, last, inc, RuntimeFailureCap); err != nil {
				return fmt.Errorf("archive: runtime health %s: %w", healthName, err)
			}
		}
		var downTicks int32
		if err := func() error {
			v, err := sqlcQueries(tx).MlJobsRecordRuntimeHealthTxArgs(ctx, name)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&downTicks, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return fmt.Errorf("archive: runtime down count %s: %w", name, err)
		}
		if downTicks >= 2 {
			if kinds := runtimeJobKinds(name); len(kinds) > 0 {
				if err := sqlcQueries(tx).ParkRuntimeJobsArgs(ctx, name, last, kinds); err != nil {
					return fmt.Errorf("archive: park runtime jobs %s: %w", name, err)
				}
			}
		}
	}
	return nil
}

// RuntimeHealthViewFrom lists every canonical runtime as up or down.
// Sentiment and toxicity share the textcls health row when they have no row
// of their own. A missing row is down: the runtime has not reported in.
func RuntimeHealthViewFrom(rows []*db.MlRuntimeHealth, _ time.Time) RuntimeHealthView {
	by := make(map[string]*db.MlRuntimeHealth, len(rows))
	for _, row := range rows {
		if row != nil && row.Kind != "" {
			by[row.Kind] = row
		}
	}
	out := make([]RuntimeView, 0, len(CanonicalRuntimes))
	for _, name := range CanonicalRuntimes {
		row := by[name]
		if row == nil {
			row = sharedHealthRow(by, name)
		}
		status, last := "down", "runtime is down: health not reported"
		if row != nil {
			status, last = runtimeRowStatus(row)
		}
		out = append(out, RuntimeView{Name: name, Status: status, LastError: last})
	}
	return RuntimeHealthView{Runtimes: out}
}

func sharedHealthRow(by map[string]*db.MlRuntimeHealth, name string) *db.MlRuntimeHealth {
	switch name {
	case "sentiment", "toxicity":
		for _, kind := range []string{"textcls", "speech_tone", "comment_classify"} {
			if row := by[kind]; row != nil {
				return row
			}
		}
		return nil
	case "ollama":
		return by["context_windows"]
	case "vision":
		return by["visual_index"]
	case "whisper":
		return by["transcribe"]
	case "voice_match":
		return by["diarize"]
	default:
		return nil
	}
}

// runtimeDownSignal is the sidecar-down marker. A job cooldown uses the same
// table and must not light the jobs-page banner while the probe is up.
func runtimeDownSignal(last string) bool {
	low := strings.ToLower(strings.TrimSpace(last))
	return strings.Contains(low, "runtime is down") || strings.Contains(low, "health not reported")
}

func runtimeRowStatus(row *db.MlRuntimeHealth) (string, string) {
	last := strings.TrimSpace(row.LastError)
	if runtimeDownSignal(last) {
		return "down", last
	}
	return "up", ""
}

// TextclsFailureCount is the stored restart count for the textcls sidecar.
// No row is zero. The health loop stops spawning once this reaches RuntimeFailureCap.
func TextclsFailureCount(ctx context.Context, dbc *db.DatabaseConnection) (int32, error) {
	if dbc == nil {
		return 0, fmt.Errorf("archive: database not bound")
	}
	var n int32
	err := func() error {
		v, err := sqlcQueries(dbc).MlJobsTextclsFailureCount(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&n, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// FinishMLJob completes a processing job that still holds lease.
// retryAt is stored as given. failed and retry_wait increment failure_count;
// succeeded and superseded zero it. model_digest is not changed.
func FinishMLJob(ctx context.Context, id, lease, status, lastError string, retryAt time.Time) error {
	dbc, err := boundDB()
	if err != nil {
		return err
	}
	jobID, err := parsePGUUID(id)
	if err != nil {
		return err
	}
	leaseID, err := parsePGUUID(lease)
	if err != nil {
		return err
	}
	tag, err := sqlcQueries(dbc).FinishMLJob2Args(ctx, jobID, leaseID, status, lastError, retryAt)
	if err != nil {
		return err
	}
	if tag == 0 {
		return fmt.Errorf("archive: ml job not processing for this lease")
	}
	if err := clipready.ObserveStoredJob(ctx, dbc.Queries(ctx), jobID); err != nil {
		slog.Warn("clip event", "job_id", id, "error", err)
	}
	return nil
}
