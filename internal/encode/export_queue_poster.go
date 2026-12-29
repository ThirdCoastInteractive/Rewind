package encode

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// ExportPosterTimeUS returns the one-third point of the immutable render range.
func ExportPosterTimeUS(snapshot stitch.RenderSnapshot) (int64, error) {
	var end int64
	if snapshot.Options.Scope == "range" && snapshot.Options.EndUS > snapshot.Options.StartUS {
		return snapshot.Options.StartUS + (snapshot.Options.EndUS-snapshot.Options.StartUS)/3, nil
	}
	for _, segment := range snapshot.Resolved {
		if segment.DurationUS <= 0 || segment.StartUS < 0 {
			return 0, fmt.Errorf("invalid snapshot segment timing")
		}
		if segment.StartUS+segment.DurationUS > end {
			end = segment.StartUS + segment.DurationUS
		}
	}
	if end <= 0 {
		return 0, fmt.Errorf("snapshot has no renderable duration")
	}
	return end / 3, nil
}

// RenderExportPoster synchronously renders a PNG from the job's immutable snapshot.
// It never creates a frame job or consumes a queue slot.
func RenderExportPoster(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, snapshot stitch.RenderSnapshot) ([]byte, error) {
	at, err := ExportPosterTimeUS(snapshot)
	if err != nil {
		return nil, err
	}
	return RenderCanonicalFrame(ctx, q, exportsDir, downloadsDir, snapshot, at)
}

// SaveExportPoster writes a generated poster beside the export and returns its path.
func SaveExportPoster(path string, data []byte) (string, error) {
	mu := exportPosterLock(path)
	mu.Lock()
	defer mu.Unlock()
	return saveExportPoster(path, data)
}

func saveExportPoster(path string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("poster image is empty")
	}
	if exportPosterIsValid(path) {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".poster-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", err
	}
	return path, nil
}

func exportPosterIsValid(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	config, err := png.DecodeConfig(f)
	return err == nil && config.Width > 0 && config.Height > 0
}

var exportPosterLocks sync.Map

func exportPosterLock(path string) *sync.Mutex {
	mu, _ := exportPosterLocks.LoadOrStore(filepath.Clean(path), &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// renderSnapshotFromJob decodes the immutable snapshot captured when the job was queued.
func renderSnapshotFromJob(job *db.FindAndLockPendingStitchJobRow) (stitch.RenderSnapshot, error) {
	var snapshot stitch.RenderSnapshot
	if job == nil || len(job.DocumentSnapshot) == 0 {
		return snapshot, fmt.Errorf("job has no immutable render snapshot")
	}
	if err := json.Unmarshal(job.DocumentSnapshot, &snapshot); err != nil {
		return snapshot, fmt.Errorf("decode render snapshot: %w", err)
	}
	return snapshot, nil
}

func posterPathForExport(exportsDir string, id pgtype.UUID) string {
	return filepath.Join(exportsDir, "stitch", uuidString(id)+".poster.png")
}

// ExportPosterPath returns the server-side poster path for a canonical export UUID.
func ExportPosterPath(exportsDir, jobID string) (string, error) {
	var id pgtype.UUID
	if err := id.Scan(jobID); err != nil || !id.Valid || uuidString(id) != jobID {
		return "", fmt.Errorf("invalid export job id")
	}
	return posterPathForExport(exportsDir, id), nil
}

// EnsureExportPoster renders and stores a missing poster from the queued immutable snapshot.
func EnsureExportPoster(ctx context.Context, q *db.Queries, exportsDir, downloadsDir, jobID string, snapshotJSON []byte) (string, error) {
	var id pgtype.UUID
	if err := id.Scan(jobID); err != nil || !id.Valid || uuidString(id) != jobID {
		return "", fmt.Errorf("invalid export job id")
	}
	path := posterPathForExport(exportsDir, id)
	mu := exportPosterLock(path)
	mu.Lock()
	defer mu.Unlock()
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		return path, nil
	}
	var snapshot stitch.RenderSnapshot
	if len(snapshotJSON) == 0 || json.Unmarshal(snapshotJSON, &snapshot) != nil || snapshot.Document.Version == 0 {
		if q == nil {
			return "", fmt.Errorf("immutable render snapshot unavailable")
		}
		job, err := q.GetStitchJob(ctx, id)
		if err != nil || job.Status != db.ExportStatusReady || job.FilePath == "" {
			return "", fmt.Errorf("immutable render snapshot unavailable")
		}
		rel, err := filepath.Rel(exportsDir, job.FilePath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", fmt.Errorf("ready export path is outside exports directory")
		}
		data, err := renderReadyExportPoster(ctx, job.FilePath)
		if err != nil {
			return "", err
		}
		if _, err := saveExportPoster(path, data); err != nil {
			return "", err
		}
		if err := q.UpdateStitchJobPosterPath(ctx, &db.UpdateStitchJobPosterPathParams{ID: id, PosterPath: &path}); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
	data, err := RenderExportPoster(ctx, q, exportsDir, downloadsDir, snapshot)
	if err != nil {
		return "", err
	}
	if _, err := saveExportPoster(path, data); err != nil {
		return "", err
	}
	if err := q.UpdateStitchJobPosterPath(ctx, &db.UpdateStitchJobPosterPathParams{ID: id, PosterPath: &path}); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func renderReadyExportPoster(ctx context.Context, outputPath string) ([]byte, error) {
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", outputPath)
	text, err := probe.Output()
	if err != nil {
		return nil, fmt.Errorf("probe ready export: %w", err)
	}
	duration, err := strconv.ParseFloat(strings.TrimSpace(string(text)), 64)
	if err != nil || duration <= 0 {
		return nil, fmt.Errorf("ready export duration unavailable")
	}
	return renderReadyExportPosterAt(ctx, outputPath, duration)
}

func renderReadyExportPosterAt(ctx context.Context, outputPath string, duration float64) ([]byte, error) {
	if duration <= 0 {
		return nil, fmt.Errorf("ready export duration unavailable")
	}
	poster, err := os.CreateTemp("", "rewind-export-poster-*.png")
	if err != nil {
		return nil, err
	}
	tmpPath := poster.Name()
	_ = poster.Close()
	defer os.Remove(tmpPath)
	proc, err := ffmpeg.Start(ctx, []string{"-hide_banner", "-loglevel", "error", "-y", "-ss", strconv.FormatFloat(duration/3, 'f', 3, 64), "-i", outputPath, "-frames:v", "1", "-vf", "scale=360:-2", tmpPath}, nil)
	if err != nil {
		return nil, err
	}
	if err := proc.Wait(); err != nil {
		return nil, err
	}
	return os.ReadFile(tmpPath)
}

func prepareQueuedExportPoster(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, job *db.FindAndLockPendingStitchJobRow) {
	if job == nil {
		return
	}
	_, _ = EnsureExportPoster(ctx, q, exportsDir, downloadsDir, uuidString(job.ID), job.DocumentSnapshot)
}

func extractReadyExportPoster(ctx context.Context, q *db.Queries, exportsDir string, job *db.FindAndLockPendingStitchJobRow, outputPath string, duration float64) error {
	if duration <= 0 {
		return fmt.Errorf("export duration is not positive")
	}
	path := posterPathForExport(exportsDir, job.ID)
	return extractReadyExportPosterAt(path,
		func() ([]byte, error) { return renderReadyExportPosterAt(ctx, outputPath, duration) },
		func(path string) error {
			return q.UpdateStitchJobPosterPath(ctx, &db.UpdateStitchJobPosterPathParams{ID: job.ID, PosterPath: &path})
		})
}

func extractReadyExportPosterAt(path string, render func() ([]byte, error), persist func(string) error) error {
	mu := exportPosterLock(path)
	mu.Lock()
	defer mu.Unlock()
	if exportPosterIsValid(path) {
		return persist(path)
	}
	data, err := render()
	if err != nil {
		return err
	}
	savedPath, err := saveExportPoster(path, data)
	if err != nil {
		return err
	}
	if err := persist(savedPath); err != nil {
		_ = os.Remove(savedPath)
		return err
	}
	return nil
}
