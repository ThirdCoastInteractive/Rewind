// Package uploadretention retires only local, verified public stitch MP4s.
// It never changes a YouTube video, project, poster or source recording.
package uploadretention

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
)

type Target struct {
	VideoID string
	Bytes   int64
}

type Reader interface {
	ReadUploadStates(context.Context, youtube.Account, []string) (map[string]youtube.UploadState, error)
}

type Result struct {
	IDs   []string
	Bytes int64
}

type candidate = db.ListUploadRetentionCandidatesRow

// RunDaily is enabled per installation. Avoid running on each encoder restart.
func RunDaily(ctx context.Context, pool *pgxpool.Pool, dir string) {
	if os.Getenv("REWIND_CLEAN_VERIFIED_UPLOADS") != "true" {
		return
	}
	slog.Info("verified public upload cleanup enabled", "retention_days", 14, "hour_utc", 3)
	for ctx.Err() == nil {
		now := time.Now().UTC()
		next := now.Truncate(24 * time.Hour).Add(3 * time.Hour)
		if !next.After(now) {
			next = next.Add(24 * time.Hour)
		}
		timer := time.NewTimer(next.Sub(now))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		run, cancel := context.WithTimeout(ctx, 10*time.Minute)
		result, err := Sweep(run, pool, dir, youtube.Client{}, nil, true)
		cancel()
		if err != nil {
			slog.Error("verified upload cleanup failed", "error", err)
			continue
		}
		slog.Info("verified upload cleanup complete", "exports", len(result.IDs), "bytes", result.Bytes)
	}
}

func confirmed(item *candidate, state youtube.UploadState) bool {
	return item.YoutubeVideoID != "" && state.ID == item.YoutubeVideoID && state.Snippet.ChannelID != "" &&
		state.Status.UploadStatus == "processed" && state.ProcessingDetails.ProcessingStatus == "succeeded" &&
		state.Status.PrivacyStatus == "public" && state.Status.PublishAt == "" && item.Bytes > 0 &&
		state.FileDetails.FileSize == strconv.FormatInt(item.Bytes, 10)
}

func validName(id, name string) bool {
	return name == id+".mp4" || name == id+".audio-reviewed.mp4"
}

func matches(root *os.Root, name string, size, mtime int64) bool {
	st, err := root.Lstat(name)
	return err == nil && st.Mode().IsRegular() && singleLink(st) && size > 0 && mtime > 0 && st.Size() == size && st.ModTime().UnixNano() == mtime
}

func openStitch(base string) (*os.Root, error) {
	if !filepath.IsAbs(base) || filepath.Clean(base) != base {
		return nil, errors.New("invalid exports root")
	}
	dir := filepath.Join(base, "stitch")
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	if dir != real {
		return nil, errors.New("refusing an aliased exports root")
	}
	return os.OpenRoot(dir)
}

func local(root *os.Root, row *candidate) bool {
	name := filepath.Base(row.FilePath)
	return validName(row.ID.String(), name) && row.FilePath == filepath.Join(root.Name(), name) && matches(root, name, row.Bytes, row.Mtime)
}

// Sweep takes a fresh owner read outside PostgreSQL locks. A non-nil allow
// list limits a manual pass to the exact reviewed job/video/size tuples.
func Sweep(ctx context.Context, pool *pgxpool.Pool, dir string, reader Reader, allow map[string]Target, apply bool) (Result, error) {
	var result Result
	root, err := openStitch(dir)
	if err != nil {
		return result, err
	}
	defer root.Close()
	if apply {
		if err := recoverPending(ctx, pool, root, allow); err != nil {
			return result, err
		}
	}
	q := db.New(pool)
	accounts, err := q.ListActiveYouTubeCredentials(ctx)
	if err != nil {
		return result, err
	}
	rows, err := q.ListUploadRetentionCandidates(ctx)
	if err != nil {
		return result, err
	}
	groups := make(map[pgtype.UUID][]*candidate)
	for _, row := range rows {
		if allow != nil && allow[row.ID.String()] != (Target{row.YoutubeVideoID, row.Bytes}) {
			continue
		}
		if !local(root, row) {
			continue
		}
		owner := row.ReadbackAccountID
		if !owner.Valid && len(accounts) == 1 {
			owner = accounts[0].ID
		}
		if owner.Valid {
			groups[owner] = append(groups[owner], row)
		}
	}
	verified := make(map[pgtype.UUID]*candidate)
	for _, account := range accounts {
		items := groups[account.ID]
		if len(items) == 0 {
			continue
		}
		ids := make([]string, 0, len(items))
		for _, row := range items {
			ids = append(ids, row.YoutubeVideoID)
		}
		a := youtube.Account{ID: account.ID, ClientID: account.ClientID, ClientSecret: account.ClientSecret, RefreshToken: account.RefreshToken}
		states, err := reader.ReadUploadStates(ctx, a, ids)
		if err != nil {
			return result, err
		}
		for _, row := range items {
			if confirmed(row, states[row.YoutubeVideoID]) {
				verified[row.ID] = row
			}
		}
	}
	if len(verified) == 0 {
		return result, nil
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(context.Background())
	q = db.New(tx)
	ids := make([]pgtype.UUID, 0, len(verified))
	for id := range verified {
		ids = append(ids, id)
	}
	ids, err = q.LockUploadRetentionSources(ctx, ids)
	if err != nil || len(ids) == 0 {
		return result, err
	}
	refs, err := q.ReferencedUploadExports(ctx, ids)
	if err != nil {
		return result, err
	}
	for _, id := range refs {
		delete(verified, id)
	}
	locked, err := q.LockVerifiedUploads(ctx, ids)
	if err != nil {
		return result, err
	}

	// The original name is recoverable until the DB commit succeeds. On a
	// lost commit response, consult both durable records before unlinking.
	staged := make(map[string]*candidate)
	committing := false
	defer func() {
		if !committing {
			for name := range staged {
				if err := restore(root, name); err != nil {
					slog.Error("restore staged upload", "name", name, "error", err)
				}
			}
		}
	}()
	for _, r := range locked {
		row := verified[r.ID]
		if row == nil || *row != candidate(*r) || !local(root, row) {
			continue
		}
		if apply {
			name := filepath.Base(row.FilePath)
			if _, err := root.Lstat(name + pending); !errors.Is(err, fs.ErrNotExist) {
				return Result{}, errors.New("existing upload cleanup staging path")
			}
			if err := root.Rename(name, name+pending); err != nil {
				return Result{}, err
			}
			staged[name] = row
			if !matches(root, name+pending, row.Bytes, row.Mtime) {
				return Result{}, errors.New("export changed while staging")
			}
			n, err := q.RetireVerifiedUpload(ctx, row.ID)
			if err != nil {
				return Result{}, err
			}
			if n != 1 {
				return Result{}, errors.New("upload record changed during retention")
			}
		}
		result.IDs = append(result.IDs, row.ID.String())
		result.Bytes += row.Bytes
	}
	if !apply {
		return result, nil
	}
	committing = true
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	for name, row := range staged {
		if !matches(root, name+pending, row.Bytes, row.Mtime) {
			return result, errors.New("staged export changed after commit")
		}
		if err := root.Remove(name + pending); err != nil {
			return result, fmt.Errorf("cleanup pending until next sweep: %w", err)
		}
	}
	return result, nil
}

const pending = ".rewind-retiring"

func restore(root *os.Root, name string) error {
	if _, err := root.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("cannot overwrite a restored export")
	}
	return root.Rename(name+pending, name)
}

func recoverPending(ctx context.Context, pool *pgxpool.Pool, root *os.Root, allow map[string]Target) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), pending)
		if !ok || len(name) < 36 {
			continue
		}
		var id pgtype.UUID
		if id.Scan(name[:36]) != nil || !validName(id.String(), name) {
			continue
		}
		if _, ok := allow[id.String()]; allow != nil && !ok {
			continue
		}
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			q := db.New(tx)
			got, err := q.LockUploadRetentionSources(ctx, []pgtype.UUID{id})
			if err != nil || len(got) == 0 {
				return err
			}
			state, err := q.VerifiedRemovalState(ctx, id)
			if err != nil {
				return err
			}
			if allow != nil && allow[id.String()] != (Target{state.YoutubeVideoID, state.Bytes}) {
				return errors.New("staged export outside reviewed set")
			}
			if !matches(root, e.Name(), state.Bytes, state.Mtime) {
				return errors.New("unrecognized staged export")
			}
			if state.Retired && state.FilePath == "" {
				return root.Remove(e.Name())
			}
			if state.FilePath == filepath.Join(root.Name(), name) {
				return restore(root, name)
			}
			return errors.New("staged file no longer matches job")
		})
		if err != nil {
			return err
		}
	}
	return nil
}
