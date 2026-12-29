package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

type preparedCleanup struct {
	deletionID pgtype.UUID
	items      map[uuid.UUID]uuid.UUID
	lease      *pgxpool.Conn
}

func (p *preparedCleanup) release(ctx context.Context) {
	if p.lease == nil {
		return
	}
	_, _ = db.New(p.lease).StorageCleanupReleaseLease(context.WithoutCancel(ctx), "preparation:"+p.deletionID.String())
	p.lease.Release()
	p.lease = nil
}

// prepareDeletion records intent before pinning files, so a process crash can
// never leave an untracked snapshot. It does not soft-delete any database row.
func prepareDeletion(ctx context.Context, dbc *db.DatabaseConnection, plan *PlanResult, target uuid.UUID, actor string, force bool) (out preparedCleanup, err error) {
	root := plan.Root
	if root == "" {
		root = MediaRoot()
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return out, err
	}
	ids, err := videoIDs(ctx, dbc.Pool, plan.Kind, target, false)
	if err != nil {
		return out, err
	}
	if len(ids) == 0 && plan.Kind == Video {
		return out, errors.New("video is no longer available")
	}
	out.deletionID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	out.lease, err = dbc.Pool.Acquire(ctx)
	if err != nil {
		return out, err
	}
	q := db.New(out.lease)
	locked, err := q.StorageCleanupTryLease(ctx, "preparation:"+out.deletionID.String())
	if err != nil || !locked {
		out.release(ctx)
		return out, errors.New("could not acquire cleanup preparation lease")
	}
	_, err = q.StorageCleanupCreatePreparation(ctx, &db.StorageCleanupCreatePreparationParams{ID: out.deletionID, TargetKind: string(plan.Kind), TargetID: pgtype.UUID{Bytes: target, Valid: true}, Actor: actor, Force: force, Confirmed: plan.Confirmed})
	if err != nil {
		out.release(ctx)
		return out, err
	}
	defer func() {
		if err != nil {
			_ = q.StorageCleanupFailPreparation(context.WithoutCancel(ctx), out.deletionID)
			_ = recoverPreparation(context.WithoutCancel(ctx), dbc, out.deletionID)
			out.release(ctx)
		}
	}()
	out.items = make(map[uuid.UUID]uuid.UUID, len(ids))
	paths := make(map[uuid.UUID][]string, len(ids))
	for _, id := range ids {
		paths[id] = []string{}
	}
	for _, name := range plan.Files {
		abs, e := filepath.Abs(name)
		if e != nil {
			return out, e
		}
		matched := false
		for _, id := range ids {
			dir := filepath.Join(root, id.String())
			if !within(dir, abs) {
				continue
			}
			rel, e := filepath.Rel(dir, abs)
			if e != nil {
				return out, e
			}
			paths[id] = append(paths[id], rel)
			matched = true
			break
		}
		if !matched {
			return out, fmt.Errorf("cleanup path is outside the target videos: %s", name)
		}
	}
	for _, video := range ids {
		item := uuid.New()
		out.items[video] = item
		itemID := pgtype.UUID{Bytes: item, Valid: true}
		rawPaths, e := json.Marshal(paths[video])
		if e != nil {
			return out, e
		}
		if e := q.StorageCleanupCreatePreparingItem(ctx, &db.StorageCleanupCreatePreparingItemParams{ID: itemID, DeletionID: out.deletionID, VideoID: pgtype.UUID{Bytes: video, Valid: true}, MediaRoot: root, Files: rawPaths}); e != nil {
			return out, e
		}
		dir := filepath.Join(root, video.String())
		info, e := os.Lstat(dir)
		present := e == nil
		if e != nil && !errors.Is(e, fs.ErrNotExist) {
			return out, e
		}
		if present && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return out, errors.New("cleanup source is not a directory")
		}
		if !present && len(paths[video]) != 0 {
			return out, errors.New("cleanup source disappeared before preparation")
		}
		if present {
			if e = markCleanupDirectory(root, video, item); e != nil {
				return out, e
			}
		}
		if e = snapshotCleanupFiles(root, video, item, paths[video]); e != nil {
			return out, e
		}
		stamps, e := stampCleanupSnapshot(root, item, paths[video])
		if e != nil {
			return out, e
		}
		raw, e := json.Marshal(stamps)
		if e != nil {
			return out, e
		}
		n, e := q.StorageCleanupFinishPreparingItem(ctx, &db.StorageCleanupFinishPreparingItemParams{ID: itemID, SourcePresent: present, Files: raw})
		if e != nil {
			return out, e
		}
		if n != 1 {
			return out, errors.New("cleanup preparation changed")
		}
	}
	return out, nil
}

func samePreparedVideos(ids []uuid.UUID, items map[uuid.UUID]uuid.UUID) bool {
	if len(ids) != len(items) {
		return false
	}
	for _, id := range ids {
		if _, ok := items[id]; !ok {
			return false
		}
	}
	return true
}

func withoutCleanupMarkers(files []string, items map[uuid.UUID]uuid.UUID) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		marker := false
		for _, item := range items {
			if strings.EqualFold(filepath.Base(file), ".rewind-cleanup-"+item.String()) {
				marker = true
				break
			}
		}
		if !marker {
			out = append(out, file)
		}
	}
	return out
}

func equalCleanupPaths(left, right []string) bool {
	a, b := uniquePaths(left), uniquePaths(right)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func withoutClipBlockers(blockers []Blocker) []Blocker {
	out := make([]Blocker, 0, len(blockers))
	for _, b := range blockers {
		if b.Kind == "clip" {
			continue
		}
		out = append(out, b)
	}
	return out
}

func subsetCleanupPaths(chosen, available []string) bool {
	have := map[string]bool{}
	for _, p := range uniquePaths(available) {
		have[p] = true
	}
	for _, p := range uniquePaths(chosen) {
		if !have[p] {
			return false
		}
	}
	return true
}
