package exportq

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// DeleteResult is the committed file and row removal for one export.
type DeleteResult struct {
	ExportID       string   `json:"export_id"`
	Deleted        bool     `json:"deleted"`
	FilesDeleted   []string `json:"files_deleted"`
	AlreadyMissing []string `json:"already_missing"`
	BytesFreed     int64    `json:"bytes_freed"`
}

// DeleteAllowed reports the statuses whose rendered file may be removed.
// Queued and processing exports stay until they are cancelled.
func DeleteAllowed(status string) bool {
	switch status {
	case "ready", "error", "cancelled":
		return true
	default:
		return false
	}
}

// Delete removes one finished export's files and its stitch_jobs row.
// The row is locked first. A file delete error rolls the row back and names the path.
// A listed file that is already gone is already_missing.
func (s *Service) Delete(ctx context.Context, a Actor, exportID, exportsDir string) (DeleteResult, error) {
	id := strings.TrimSpace(exportID)
	if _, err := uuid.Parse(id); err != nil {
		return DeleteResult{}, ErrInvalid
	}
	if s == nil || s.pool == nil {
		return DeleteResult{}, fmt.Errorf("export %s: database unavailable", id)
	}
	if err := s.allowed(ctx, a, id); err != nil {
		return DeleteResult{}, err
	}
	if strings.TrimSpace(exportsDir) == "" {
		exportsDir = "/exports"
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DeleteResult{}, err
	}
	defer tx.Rollback(ctx)
	var status, filePath, posterPath string
	var sizeBytes int64
	err = func() error {
		v, err := sqlcQueries(tx).DeleteDeleteArgs(ctx, id)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&status, v.Status); err != nil {
			return err
		}
		if err = sqlcAssign(&filePath, v.FilePath); err != nil {
			return err
		}
		if err = sqlcAssign(&posterPath, v.PosterPath); err != nil {
			return err
		}
		if err = sqlcAssign(&sizeBytes, v.SizeBytes); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return DeleteResult{}, ErrNotFound
	}
	if err != nil {
		return DeleteResult{}, err
	}
	if !DeleteAllowed(status) {
		return DeleteResult{}, fmt.Errorf("export %s is %s; cancel it first", id, status)
	}
	paths := exportFileList(id, filePath, posterPath, exportsDir)
	deleted, missing, bytes, err := removeListedFiles(paths)
	if err != nil {
		return DeleteResult{}, fmt.Errorf("export %s: %w", id, err)
	}
	after := map[string]any{
		"export_id":       id,
		"files_deleted":   deleted,
		"already_missing": missing,
		"bytes_freed":     bytes,
	}
	if _, err := s.event(ctx, tx, a, id, "deleted", "deleted export", map[string]any{"status": status, "size_bytes": sizeBytes}, after); err != nil {
		return DeleteResult{}, err
	}
	tag, err := sqlcQueries(tx).DeleteDelete2Args(ctx, id)
	if err != nil {
		return DeleteResult{}, err
	}
	if tag != 1 {
		return DeleteResult{}, ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return DeleteResult{}, err
	}
	return DeleteResult{
		ExportID: id, Deleted: true,
		FilesDeleted: deleted, AlreadyMissing: missing, BytesFreed: bytes,
	}, nil
}

func exportFileList(id, filePath, posterPath, exportsDir string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, path)
	}
	add(filePath)
	add(posterPath)
	if id == "" || strings.TrimSpace(exportsDir) == "" {
		return out
	}
	poster := filepath.Join(exportsDir, "stitch", id+".poster.png")
	if seen[poster] {
		return out
	}
	st, err := os.Stat(poster)
	if err != nil || st.IsDir() {
		return out
	}
	add(poster)
	return out
}

func removeListedFiles(paths []string) (deleted, missing []string, bytes int64, err error) {
	deleted = []string{}
	missing = []string{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		st, statErr := os.Stat(path)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				missing = append(missing, path)
				continue
			}
			return deleted, missing, bytes, fmt.Errorf("%s: %w", path, statErr)
		}
		n := st.Size()
		if rmErr := os.Remove(path); rmErr != nil {
			if os.IsNotExist(rmErr) {
				missing = append(missing, path)
				continue
			}
			return deleted, missing, bytes, fmt.Errorf("%s: %w", path, rmErr)
		}
		deleted = append(deleted, path)
		bytes += n
	}
	return deleted, missing, bytes, nil
}
