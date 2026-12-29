// Package storage plans, protects, and executes archive storage deletions.
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// Kind identifies the library object being removed.
type Kind string

const (
	Video   Kind = "video"
	Channel Kind = "channel"
)

// Blocker describes a library reference that prevents deletion.
type Blocker struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title"`
}

// PlanResult describes the impact of a delete request.
type PlanResult struct {
	Kind             Kind             `json:"kind"`
	ID               string           `json:"target_id"`
	Bytes            int64            `json:"bytes_freed"`
	Files            []string         `json:"-"`
	FileCount        int              `json:"file_count"`
	Rows             map[string]int64 `json:"rows"`
	Blockers         []Blocker        `json:"blockers"`
	Protected        bool             `json:"protected"`
	PurgeAfter       *time.Time       `json:"purge_after"`
	DeletionID       string           `json:"deletion_id,omitempty"`
	DryRun           bool             `json:"dry_run"`
	Root             string           `json:"-"`
	ArchivedProjects int              `json:"-"`
	// AllowPartial keeps files that are not in Files. Confirmed deletes a
	// protected video the user selected. Filter deletes leave those ids out.
	AllowPartial bool `json:"-"`
	Confirmed    bool `json:"-"`
}

// Volume describes capacity for one local storage root.
type Volume struct {
	Path       string `json:"path"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
}

// ChannelRow summarizes storage by channel.
type ChannelRow struct {
	ChannelID     string     `json:"channel_id"`
	Name          string     `json:"name"`
	Bytes         int64      `json:"bytes"`
	VideoCount    int64      `json:"video_count"`
	ClipCount     int64      `json:"clip_count"`
	LastClippedAt *time.Time `json:"last_clipped_at"`
	Protected     bool       `json:"protected"`
}

type mediaRow struct {
	id, title, uploader         string
	channelID                   string
	path, thumbnail             *string
	size                        *int64
	protected, channelProtected bool
}

// MediaRoot returns the configured local media root when available.
func MediaRoot() string {
	if root, ok := plugin.LocalRoot(); ok {
		return root
	}
	if root := strings.TrimSpace(os.Getenv("DOWNLOADS_DIR")); root != "" {
		return root
	}
	return "/downloads"
}

// PlanDelete gathers file sizes, database row counts, and blockers without writing.
func PlanDelete(ctx context.Context, dbc *db.DatabaseConnection, kind Kind, id uuid.UUID, root string) (*PlanResult, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database is required")
	}
	return buildPlan(ctx, dbc, kind, id, root, false)
}

type storageDBTX interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func withTx(ctx context.Context, pool interface {
	Begin(context.Context) (pgx.Tx, error)
}, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func buildPlan(ctx context.Context, q storageDBTX, kind Kind, id uuid.UUID, root string, includeDeleted bool) (*PlanResult, error) {
	return buildPlanMode(ctx, q, kind, id, root, includeDeleted, true)
}

func buildPlanMode(ctx context.Context, q storageDBTX, kind Kind, id uuid.UUID, root string, includeDeleted, scanFiles bool) (*PlanResult, error) {
	if kind != Video && kind != Channel {
		return nil, fmt.Errorf("invalid storage target kind %q", kind)
	}
	if root == "" {
		root = MediaRoot()
	}
	plan := &PlanResult{Kind: kind, ID: id.String(), Rows: map[string]int64{}, Blockers: []Blocker{}, Files: []string{}, Root: root}
	rows, err := loadMediaRows(ctx, q, kind, id, includeDeleted)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 && kind == Video {
		return nil, pgx.ErrNoRows
	}
	if len(rows) == 0 && kind == Channel {
		channelCondition := "AND deleted_at IS NULL"
		if includeDeleted {
			channelCondition = ""
		}
		var protected bool
		if err := q.QueryRow(ctx, `SELECT protected FROM channels WHERE id=$1 `+channelCondition, id).Scan(&protected); err != nil {
			return nil, err
		}
		plan.Protected = protected
		if protected {
			plan.Blockers = append(plan.Blockers, Blocker{Kind: "protected_channel", ID: id.String(), Title: "protected channel"})
		}
		plan.Rows["channels"] = 1
		return plan, nil
	}
	videoUUIDs := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		videoID, parseErr := uuid.Parse(row.id)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid video id %q: %w", row.id, parseErr)
		}
		videoUUIDs = append(videoUUIDs, videoID)
	}
	counts, countErr := childRowCounts(ctx, q, videoUUIDs)
	if countErr != nil {
		return nil, countErr
	}
	for table, count := range counts {
		plan.Rows[table] += count
	}
	for _, row := range rows {
		plan.Protected = plan.Protected || row.protected || row.channelProtected
		if row.protected {
			plan.Blockers = append(plan.Blockers, Blocker{Kind: "protected_video", ID: row.id, Title: row.title})
		}
		if row.channelProtected {
			plan.Blockers = append(plan.Blockers, Blocker{Kind: "protected_channel", ID: row.channelID, Title: row.uploader})
		}
		if scanFiles {
			files, bytes, fileErr := listVideoFiles(root, row)
			if fileErr != nil {
				return nil, fileErr
			}
			plan.Files = append(plan.Files, files...)
			plan.Bytes += bytes
		}
		plan.Rows["videos"]++
		blockers, bErr := blockersForVideo(ctx, q, row.id)
		if bErr != nil {
			return nil, bErr
		}
		plan.Blockers = append(plan.Blockers, blockers...)
	}
	if kind == Channel {
		var protected bool
		channelCondition := "AND deleted_at IS NULL"
		if includeDeleted {
			channelCondition = ""
		}
		if err := q.QueryRow(ctx, `SELECT protected FROM channels WHERE id=$1 `+channelCondition, id).Scan(&protected); err != nil {
			return nil, err
		}
		plan.Protected = plan.Protected || protected
		if protected {
			plan.Blockers = append(plan.Blockers, Blocker{Kind: "protected_channel", ID: id.String(), Title: "protected channel"})
		}
		plan.Rows["channels"] = 1
	}
	plan.FileCount = len(plan.Files)
	return plan, nil
}

// Execute soft-deletes a safe plan and writes its audit record.
// archiveProjects archives stitch projects that cite the target before the
// blocker check. force still only archives clips. Other blockers still refuse.
func Execute(ctx context.Context, dbc *db.DatabaseConnection, plan *PlanResult, actor string, force bool, grace time.Duration, archiveProjects bool) error {
	return execute(ctx, dbc, plan, actor, force, grace, false, archiveProjects)
}

// ScheduleMediaRelease queues removal of local media while keeping the library entry.
func ScheduleMediaRelease(ctx context.Context, dbc *db.DatabaseConnection, id uuid.UUID, actor string) (*PlanResult, error) {
	root, local := plugin.LocalRoot()
	if !local {
		return nil, errors.New("media release requires local storage")
	}
	plan, err := PlanDelete(ctx, dbc, Video, id, root)
	if err != nil {
		return nil, err
	}
	if err := execute(ctx, dbc, plan, actor, false, time.Nanosecond, true, false); err != nil {
		return nil, err
	}
	wakeCleanup()
	return plan, nil
}

func execute(ctx context.Context, dbc *db.DatabaseConnection, plan *PlanResult, actor string, force bool, grace time.Duration, mediaRelease bool, archiveProjects bool) error {
	if plan == nil || plan.ID == "" {
		return errors.New("delete plan is required")
	}
	if grace <= 0 {
		grace = 24 * time.Hour
	}
	if plan.Protected && !plan.Confirmed {
		return errors.New("protected video or channel cannot be deleted")
	}
	for _, b := range plan.Blockers {
		if plan.AllowPartial && b.Kind == "clip" {
			continue
		}
		if plan.Confirmed && (b.Kind == "protected_video" || b.Kind == "protected_channel") {
			continue
		}
		if !ignoresBlocker(b.Kind, force, archiveProjects) {
			return fmt.Errorf("delete blocked by %s %s", b.Kind, b.ID)
		}
	}
	id, err := uuid.Parse(plan.ID)
	if err != nil {
		return err
	}
	var releasePath string
	if mediaRelease {
		path, e := db.New(dbc.Pool).StorageCleanupMediaPath(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if e != nil {
			if !plan.AllowPartial {
				return e
			}
		} else if path != nil && strings.TrimSpace(*path) != "" {
			clean := filepath.Clean(*path)
			found := false
			for _, file := range plan.Files {
				if filepath.Clean(file) == clean {
					found = true
					break
				}
			}
			if found {
				releasePath = *path
			} else if !plan.AllowPartial {
				return errors.New("media release source is missing or outside the video directory")
			}
		} else if !plan.AllowPartial {
			return errors.New("media release requires a local source path")
		}
	}
	prepared, err := prepareDeletion(ctx, dbc, plan, id, actor, force)
	if err != nil {
		return err
	}
	defer prepared.release(ctx)
	plan.DeletionID = prepared.deletionID.String()
	defer func() {
		if err != nil {
			_ = db.New(dbc.Pool).StorageCleanupFailPreparation(context.WithoutCancel(ctx), prepared.deletionID)
			_ = recoverPreparation(context.WithoutCancel(ctx), dbc, prepared.deletionID)
		}
	}()
	// File discovery can be slow on large archives. Validate the manifest
	// outside the scheduling transaction; the worker rechecks file identities
	// after its claim before removing anything.
	freshFiles, err := buildPlan(ctx, dbc.Pool, plan.Kind, id, plan.Root, false)
	if err != nil {
		return err
	}
	freshList := withoutCleanupMarkers(freshFiles.Files, prepared.items)
	if plan.AllowPartial {
		if !subsetCleanupPaths(plan.Files, freshList) {
			err = errors.New("target files changed during cleanup preparation")
			return err
		}
	} else if !equalCleanupPaths(freshList, plan.Files) {
		err = errors.New("target files changed during cleanup preparation")
		return err
	}
	var purgeAfter time.Time
	var executedPlan *PlanResult
	archivedProjects := 0
	err = withTx(ctx, dbc.Pool, func(tx pgx.Tx) error {
		if plan.Kind == Video {
			var locked uuid.UUID
			if e := func() error {
				v, err := sqlcQueries(tx).StorageExecuteArgs(ctx, id)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&locked, v); err != nil {
					return err
				}
				return nil
			}(); e != nil {
				return e
			}
		} else {
			var locked uuid.UUID
			if e := func() error {
				v, err := sqlcQueries(tx).StorageExecute2Args(ctx, id)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&locked, v); err != nil {
					return err
				}
				return nil
			}(); e != nil {
				return e
			}
		}
		ids, e := videoIDs(ctx, tx, plan.Kind, id, false)
		if e != nil {
			return e
		}
		if len(ids) == 0 && plan.Kind == Video {
			return pgx.ErrNoRows
		}
		if !samePreparedVideos(ids, prepared.items) {
			return errors.New("target videos changed during cleanup preparation")
		}
		if mediaRelease && releasePath != "" {
			available, e := db.New(tx).StorageCleanupCheckMediaRelease(ctx, &db.StorageCleanupCheckMediaReleaseParams{ID: pgtype.UUID{Bytes: id, Valid: true}, VideoPath: &releasePath})
			if e != nil {
				return e
			}
			if !available {
				return errors.New("video media is no longer available for release")
			}
		}
		if plan.Kind == Video {
			var channel *uuid.UUID
			if e := func() error {
				v, err := sqlcQueries(tx).StorageExecute3Args(ctx, id)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&channel, v); err != nil {
					return err
				}
				return nil
			}(); e != nil {
				return e
			}
			if channel != nil {
				var locked uuid.UUID
				if e = func() error {
					v, err := sqlcQueries(tx).StorageExecute4Args(ctx, *channel)
					if err != nil {
						return err
					}
					if err = sqlcAssign(&locked, v); err != nil {
						return err
					}
					return nil
				}(); e != nil {
					return e
				}
			}
		}
		fresh, e := buildPlanMode(ctx, tx, plan.Kind, id, plan.Root, false, false)
		if e != nil {
			return e
		}
		if fresh.Protected && !plan.Confirmed {
			return errors.New("protected video or channel cannot be deleted")
		}
		if force {
			if e = sqlcQueries(tx).StorageExecute5Args(ctx, ids); e != nil {
				return e
			}
		}
		if archiveProjects {
			qy := sqlcQueries(tx)
			for _, vid := range ids {
				n, archiveErr := qy.ArchiveStitchProjectsForVideo(ctx, pgtype.UUID{Bytes: vid, Valid: true})
				if archiveErr != nil {
					return archiveErr
				}
				archivedProjects += int(n)
			}
		}
		fresh, e = buildPlanMode(ctx, tx, plan.Kind, id, plan.Root, false, false)
		if e != nil {
			return e
		}
		for _, b := range fresh.Blockers {
			if plan.AllowPartial && b.Kind == "clip" {
				continue
			}
			if plan.Confirmed && (b.Kind == "protected_video" || b.Kind == "protected_channel") {
				continue
			}
			return fmt.Errorf("delete blocked by %s %s", b.Kind, b.ID)
		}
		fresh.Files = plan.Files
		fresh.FileCount = len(fresh.Files)
		fresh.Bytes = plan.Bytes
		executedPlan = fresh
		purgeAfter = time.Now().UTC().Add(grace)
		if plan.Kind == Video {
			e = sqlcQueries(tx).StorageExecute6Args(ctx, id, purgeAfter)
		} else {
			e = sqlcQueries(tx).StorageExecute7Args(ctx, id, purgeAfter)
			if e == nil {
				e = sqlcQueries(tx).StorageExecute8Args(ctx, id, purgeAfter)
			}
		}
		if e != nil {
			return e
		}
		filesJSON, e := json.Marshal(fresh.Files)
		if e != nil {
			return e
		}
		blockersJSON, e := json.Marshal(fresh.Blockers)
		if e != nil {
			return e
		}
		if mediaRelease {
			n, err := db.New(tx).StorageCleanupSetMediaRelease(ctx, prepared.deletionID)
			if err != nil {
				return err
			}
			if n != 1 {
				return errors.New("media release preparation is no longer active")
			}
		}
		n, e := db.New(tx).StorageCleanupCompletePreparation(ctx, &db.StorageCleanupCompletePreparationParams{ID: prepared.deletionID, BytesFreed: fresh.Bytes, Files: filesJSON, Blockers: blockersJSON})
		if e != nil {
			return e
		}
		if n != 1 {
			return errors.New("cleanup preparation is no longer active")
		}
		return nil
	})
	if err == nil {
		plan.Bytes = executedPlan.Bytes
		plan.Files = executedPlan.Files
		plan.FileCount = executedPlan.FileCount
		plan.Rows = executedPlan.Rows
		plan.Blockers = executedPlan.Blockers
		plan.Protected = executedPlan.Protected
		plan.PurgeAfter = &purgeAfter
		plan.ArchivedProjects = archivedProjects
	}
	return err
}

// ignoresBlocker reports blockers a delete may clear before it retries the check.
// force archives clips. archiveProjects archives stitch projects. Everything else still blocks.
func ignoresBlocker(kind string, force, archiveProjects bool) bool {
	if kind == "clip" && force {
		return true
	}
	return kind == "stitch_project" && archiveProjects
}

// SetProtected changes the protection flag for a video or channel.
func SetProtected(ctx context.Context, dbc *db.DatabaseConnection, kind Kind, id uuid.UUID, protected bool) error {
	if kind == Video {
		count, err := sqlcQueries(dbc.Pool).StorageSetProtectedArgs(ctx, id, protected)
		if err == nil && count == 0 {
			return errors.New("video not found or cleanup has already started")
		}
		return err
	}
	if kind == Channel {
		count, err := sqlcQueries(dbc.Pool).StorageSetProtected2Args(ctx, id, protected)
		if err == nil && count == 0 {
			return errors.New("channel not found or cleanup has already started")
		}
		return err
	}
	return fmt.Errorf("invalid storage target kind %q", kind)
}

// Restore clears a soft delete until cleanup has claimed the target.
func Restore(ctx context.Context, dbc *db.DatabaseConnection, kind Kind, id uuid.UUID) error {
	return withTx(ctx, dbc.Pool, func(tx pgx.Tx) error {
		if kind == Video {
			return restoreVideo(ctx, sqlcQueries(tx), id)
		}
		if kind != Channel {
			return fmt.Errorf("invalid storage target kind %q", kind)
		}
		var purgeAfter *time.Time
		if err := func() error {
			v, err := sqlcQueries(tx).StorageRestore3Args(ctx, id)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&purgeAfter, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		if purgeAfter == nil {
			return errors.New("channel is no longer restorable")
		}
		if err := sqlcQueries(tx).StorageRestore4Args(ctx, id); err != nil {
			return err
		}
		if err := sqlcQueries(tx).StorageRestore5Args(ctx, id, *purgeAfter); err != nil {
			return err
		}
		if err := sqlcQueries(tx).StorageCleanupCancelChannel(ctx, pgtype.UUID{Bytes: id, Valid: true}); err != nil {
			return err
		}
		err := sqlcQueries(tx).StorageRestore6Args(ctx, id)
		return err
	})
}

// RestoreVideoForRearchive only accepts a newer explicit download by the user
// who scheduled the pending deletion. Eligibility and cancellation share a lock.
func RestoreVideoForRearchive(ctx context.Context, dbc *db.DatabaseConnection, videoID, downloadID pgtype.UUID) error {
	return withTx(ctx, dbc.Pool, func(tx pgx.Tx) error {
		q := sqlcQueries(tx)
		_, err := q.StorageLockVideoForRearchive(ctx, &db.StorageLockVideoForRearchiveParams{
			VideoID: videoID, DownloadJobID: downloadID,
		})
		if err != nil {
			return err
		}
		return restoreVideo(ctx, q, uuid.UUID(videoID.Bytes))
	})
}

func restoreVideo(ctx context.Context, q *db.Queries, id uuid.UUID) error {
	count, err := q.StorageRestoreArgs(ctx, id)
	if err != nil {
		return err
	}
	if count == 0 {
		return pgx.ErrNoRows
	}
	if err := q.StorageCleanupCancelVideo(ctx, pgtype.UUID{Bytes: id, Valid: true}); err != nil {
		return err
	}
	return q.StorageRestore2Args(ctx, id)
}

// ListChannels returns per-channel storage totals.
func ListChannels(ctx context.Context, dbc *db.DatabaseConnection, sortBy string, limit, page int) ([]ChannelRow, error) {
	if limit < 1 || limit > 100 {
		limit = 50
	}
	if page < 1 {
		page = 1
	}
	order := "bytes DESC, c.id"
	switch sortBy {
	case "name":
		order = "c.uploader, c.id"
	case "last_clipped":
		order = "last_clipped_at DESC NULLS LAST, c.id"
	}
	query := `SELECT c.id,c.uploader,COALESCE(vs.bytes,0)::bigint,COALESCE(vs.video_count,0)::bigint,COALESCE(cs.clip_count,0)::bigint,cs.last_clipped_at,c.protected
FROM channels c
	LEFT JOIN LATERAL (SELECT COALESCE(SUM(file_size),0)::bigint AS bytes,COUNT(*)::bigint AS video_count FROM videos WHERE channel_row_id=c.id AND media <> 'metadata' AND deleted_at IS NULL) vs ON true
LEFT JOIN LATERAL (SELECT COUNT(*)::bigint AS clip_count,MAX(created_at) AS last_clipped_at FROM clips WHERE video_id IN (SELECT id FROM videos WHERE channel_row_id=c.id AND media <> 'metadata' AND deleted_at IS NULL) AND archived_at IS NULL) cs ON true
WHERE c.deleted_at IS NULL ORDER BY ` + order + ` LIMIT $1 OFFSET $2`
	rows, err := dbc.Pool.Query(ctx, query, limit, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChannelRow{}
	for rows.Next() {
		var r ChannelRow
		var id uuid.UUID
		if err := rows.Scan(&id, &r.Name, &r.Bytes, &r.VideoCount, &r.ClipCount, &r.LastClippedAt, &r.Protected); err != nil {
			return nil, err
		}
		r.ChannelID = id.String()
		out = append(out, r)
	}
	return out, rows.Err()
}

// VolumeStats returns total, free, and used space for a configured local root.
func VolumeStats(root string) []Volume {
	if strings.TrimSpace(root) == "" {
		root = MediaRoot()
	}
	total, free, err := diskUsage(root)
	if err != nil {
		return []Volume{}
	}
	return []Volume{{Path: root, TotalBytes: total, FreeBytes: free, UsedBytes: total - free}}
}

func loadMediaRows(ctx context.Context, q storageDBTX, kind Kind, id uuid.UUID, includeDeleted bool) ([]mediaRow, error) {
	deleted := "AND v.deleted_at IS NULL"
	if includeDeleted {
		deleted = "AND v.deleted_at IS NOT NULL"
	}
	query := `SELECT v.id::text,v.title,v.uploader,COALESCE((SELECT c.id::text FROM channels c WHERE c.protected AND (c.id=v.channel_row_id OR (btrim(c.uploader)<>'' AND btrim(v.uploader)<>'' AND c.uploader=v.uploader)) ORDER BY c.id LIMIT 1),''),v.video_path,v.thumbnail_path,v.file_size,v.protected,COALESCE((SELECT bool_or(c.protected) FROM channels c WHERE c.id=v.channel_row_id OR (btrim(c.uploader)<>'' AND btrim(v.uploader)<>'' AND c.uploader=v.uploader)),false) FROM videos v WHERE v.id=$1 ` + deleted
	args := []any{id}
	if kind == Channel {
		query = `SELECT v.id::text,v.title,v.uploader,c.id::text,v.video_path,v.thumbnail_path,v.file_size,v.protected,COALESCE((SELECT bool_or(pc.protected) FROM channels pc WHERE pc.id=v.channel_row_id OR (btrim(pc.uploader)<>'' AND btrim(v.uploader)<>'' AND pc.uploader=v.uploader)),false) FROM videos v JOIN channels c ON c.id=v.channel_row_id WHERE c.id=$1 ` + deleted
		args = []any{id}
	}
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []mediaRow{}
	for rows.Next() {
		var r mediaRow
		if err := rows.Scan(&r.id, &r.title, &r.uploader, &r.channelID, &r.path, &r.thumbnail, &r.size, &r.protected, &r.channelProtected); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func blockersForVideo(ctx context.Context, q storageDBTX, id string) ([]Blocker, error) {
	var videoID pgtype.UUID
	if err := videoID.Scan(id); err != nil {
		return nil, err
	}
	qy := sqlcQueries(q)
	out := []Blocker{}
	clips, err := qy.StorageBlockersForVideo(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, row := range clips {
		if row == nil {
			continue
		}
		out = append(out, Blocker{Kind: "clip", ID: row.ID, Title: row.Title})
	}
	projects, err := qy.StorageBlockersForVideo2(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, row := range projects {
		if row == nil {
			continue
		}
		out = append(out, Blocker{Kind: "stitch_project", ID: row.ID, Title: row.Title})
	}
	assignments, err := qy.StorageAssignmentBlockersForVideo(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, row := range assignments {
		if row != nil {
			out = append(out, Blocker{Kind: "clipping_job", ID: row.ID, Title: row.Title})
		}
	}
	renders, err := qy.StorageRenderBlockersForVideo(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, row := range renders {
		if row != nil {
			out = append(out, Blocker{Kind: "export_job", ID: row.ID, Title: row.Title})
		}
	}
	clipExports, err := qy.StorageBlockersForVideo3(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, row := range clipExports {
		if row == nil {
			continue
		}
		out = append(out, Blocker{Kind: "export_job", ID: row.CeID, Title: row.Column2})
	}
	compose, err := qy.StorageBlockersForVideo4(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, row := range compose {
		if row == nil {
			continue
		}
		out = append(out, Blocker{Kind: "export_job", ID: row.ID, Title: row.Column2})
	}
	targets, err := qy.StorageBlockersForVideo5(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, row := range targets {
		if row == nil {
			continue
		}
		out = append(out, Blocker{Kind: "voice_campaign_target", ID: row.ID, Title: row.State})
	}
	active, err := qy.StorageActiveJobsForVideo(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, row := range active {
		if row != nil {
			out = append(out, Blocker{Kind: row.Kind, ID: row.ID, Title: "active work"})
		}
	}
	return out, nil
}

func childRowCounts(ctx context.Context, q storageDBTX, ids []uuid.UUID) (map[string]int64, error) {
	if len(ids) == 0 {
		return map[string]int64{}, nil
	}
	rows, err := sqlcQueries(q).StorageChildRowCounts(ctx)
	if err != nil {
		return nil, err
	}
	refs := [][2]string{}
	for _, sqlcRow := range rows {
		var table, column string
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&table, sqlcRow.Relname); err != nil {
				return err
			}
			if err := sqlcAssign(&column, sqlcRow.Attname); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		refs = append(refs, [2]string{table, column})
	}
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, ref := range refs {
		table, column := ref[0], ref[1]
		query := `SELECT count(*) FROM ` + pgx.Identifier{table}.Sanitize() + ` WHERE ` + pgx.Identifier{column}.Sanitize() + `=ANY($1::uuid[])`
		var n int64
		if err := q.QueryRow(ctx, query, ids).Scan(&n); err != nil {
			return nil, fmt.Errorf("count video references %s.%s: %w", table, column, err)
		}
		if n > 0 {
			out[table] += n
		}
	}
	return out, nil
}

func videoIDs(ctx context.Context, q storageDBTX, kind Kind, id uuid.UUID, includeDeleted bool) ([]uuid.UUID, error) {
	query := `SELECT id FROM videos WHERE id=$1`
	if kind == Channel {
		query = `SELECT id FROM videos WHERE channel_row_id=$1`
	}
	if includeDeleted {
		query += ` AND deleted_at IS NOT NULL`
	} else {
		query += ` AND deleted_at IS NULL`
	}
	query += ` ORDER BY id`
	rows, err := q.Query(ctx, query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []uuid.UUID{}
	for rows.Next() {
		var v uuid.UUID
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

var videoFKPolicies = map[string]string{
	"clip_range_claims": "cascade", "live_speaker_state": "cascade", "overlap_readings": "cascade", "voice_regions": "cascade",
	"audio_event_sets": "cascade", "channel_edges": "null", "clips": "delete_archived", "commenter_edges": "null",
	"compose_jobs": "cascade", "compose_projects": "cascade", "context_window_sets": "cascade", "context_windows": "cascade",
	"discards": "delete", "extension_marks": "cascade",
	"domain_events": "cascade", "download_jobs": "null", "face_corrections": "cascade", "face_index_selections": "cascade",
	"face_index_sets": "cascade", "ingest_jobs": "null", "markers": "cascade", "ml_jobs": "cascade", "osint_flags": "cascade",
	"playback_positions": "cascade", "show_note_blocks": "null", "show_note_references": "null", "speaker_turns": "cascade",
	"player_sessions":   "null",
	"editorial_sources": "block",
	"speech_scores":     "cascade", "stitch_source_layouts": "cascade", "storage_project_video_refs": "block", "storage_render_video_refs": "block", "story_moments": "cascade", "thumbnail_template_usage": "null", "transcript_mirrors": "cascade", "user_videos": "cascade",
	"speaker_match_proposals": "cascade", "speaker_match_rejections": "cascade", "video_hidden_speakers": "cascade", "video_shows": "cascade",
	"requested_video_context": "cascade",
	"video_comments":          "cascade", "video_processing_deadzones": "cascade", "video_revisions": "cascade", "video_speaker_identities": "cascade", "video_tags": "cascade",
	"video_transcripts": "cascade", "vision_asset_checks": "cascade", "visual_index_sets": "cascade", "voice_auto_matches": "cascade",
	"voice_campaign_targets": "block", "voice_profile_references": "cascade",
}

func deleteVideoRow(ctx context.Context, q storageDBTX, id uuid.UUID) error {
	rows, err := sqlcQueries(q).StorageDeleteVideoRow(ctx)
	if err != nil {
		return err
	}
	type ref struct{ table, column string }
	refs := []ref{}
	for _, sqlcRow := range rows {
		var r ref
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&r.table, sqlcRow.Relname); err != nil {
				return err
			}
			if err := sqlcAssign(&r.column, sqlcRow.Attname); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		refs = append(refs, r)
	}
	if err != nil {
		return err
	}
	for _, r := range refs {
		policy, ok := videoFKPolicies[r.table]
		if !ok {
			return fmt.Errorf("video foreign key table %q has no deletion policy", r.table)
		}
		if policy == "cascade" {
			continue
		}
		if policy == "block" {
			var n int64
			stmt := `SELECT count(*) FROM ` + pgx.Identifier{r.table}.Sanitize() + ` WHERE ` + pgx.Identifier{r.column}.Sanitize() + `=$1`
			if err := q.QueryRow(ctx, stmt, id).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				return fmt.Errorf("video reference %s blocks deletion", r.table)
			}
			continue
		}
		if policy == "null" {
			stmt := `UPDATE ` + pgx.Identifier{r.table}.Sanitize() + ` SET ` + pgx.Identifier{r.column}.Sanitize() + `=NULL WHERE ` + pgx.Identifier{r.column}.Sanitize() + `=$1`
			if _, err := q.Exec(ctx, stmt, id); err != nil {
				return fmt.Errorf("clear video reference %s.%s: %w", r.table, r.column, err)
			}
			continue
		}
		stmt := `DELETE FROM ` + pgx.Identifier{r.table}.Sanitize() + ` WHERE ` + pgx.Identifier{r.column}.Sanitize() + `=$1`
		if policy == "delete_archived" {
			stmt += ` AND archived_at IS NOT NULL`
		}
		if _, err := q.Exec(ctx, stmt, id); err != nil {
			return fmt.Errorf("delete video reference %s.%s: %w", r.table, r.column, err)
		}
	}
	err = sqlcQueries(q).StorageDeleteVideoRow2Args(ctx, id)
	return err
}

func uniquePaths(paths []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func existingPurgePaths(root string, paths []string) ([]string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	existing := make([]string, 0, len(paths))
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if !within(rootAbs, abs) {
			return nil, fmt.Errorf("refusing purge path outside media root: %s", path)
		}
		if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("inspect purge path %s: %w", path, err)
		}
		existing = append(existing, abs)
	}
	return existing, nil
}

func validateVideoPaths(ctx context.Context, root string, kind Kind, target uuid.UUID, q storageDBTX, paths []string) error {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	ids, err := videoIDs(ctx, q, kind, target, true)
	if err != nil {
		return err
	}
	realRoot, rootErr := filepath.EvalSymlinks(rootAbs)
	if rootErr != nil {
		return rootErr
	}
	for _, p := range paths {
		abs, e := filepath.Abs(p)
		if e != nil {
			return e
		}
		allowed := false
		for _, id := range ids {
			dir := filepath.Join(rootAbs, id.String())
			if within(dir, abs) {
				realDir, de := filepath.EvalSymlinks(dir)
				parent := filepath.Dir(abs)
				for {
					if _, statErr := os.Lstat(parent); statErr == nil {
						break
					}
					next := filepath.Dir(parent)
					if next == parent {
						break
					}
					parent = next
				}
				realParent, pe := filepath.EvalSymlinks(parent)
				allowed = de == nil && pe == nil && within(realRoot, realDir) && withinOrEqual(realDir, realParent)
				break
			}
		}
		if !allowed {
			return fmt.Errorf("refusing path outside target video directory: %s", p)
		}
	}
	return nil
}

func listVideoFiles(root string, row mediaRow) ([]string, int64, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, 0, err
	}
	videoDir := filepath.Join(rootAbs, row.id)
	files := map[string]bool{}
	st, err := os.Lstat(videoDir)
	if err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
		err = filepath.WalkDir(videoDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if errors.Is(walkErr, fs.ErrNotExist) {
					return nil
				}
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			info, e := d.Info()
			if e != nil {
				return e
			}
			if info.Mode().IsRegular() {
				files[path] = true
			}
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, 0, err
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, 0, err
	}
	for _, p := range []*string{row.path, row.thumbnail} {
		if p == nil || strings.TrimSpace(*p) == "" {
			continue
		}
		abs, e := filepath.Abs(*p)
		if e != nil {
			return nil, 0, e
		}
		if !within(videoDir, abs) {
			continue
		}
		resolvedVideoDir, dirErr := filepath.EvalSymlinks(videoDir)
		resolvedParent, parentErr := filepath.EvalSymlinks(filepath.Dir(abs))
		if dirErr != nil || parentErr != nil || !within(resolvedVideoDir, resolvedParent) {
			continue
		}
		info, e := os.Lstat(abs)
		if e == nil && info.Mode().IsRegular() {
			files[abs] = true
		} else if e != nil && !errors.Is(e, fs.ErrNotExist) {
			return nil, 0, e
		}
	}
	out := make([]string, 0, len(files))
	var total int64
	for p := range files {
		info, e := os.Stat(p)
		if e != nil {
			if errors.Is(e, fs.ErrNotExist) {
				continue
			}
			return nil, 0, e
		}
		out = append(out, p)
		total += info.Size()
	}
	sort.Strings(out)
	return out, total, nil
}

func within(root, path string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func withinOrEqual(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}
func safeRemove(root, path string) error {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	rootAbs, e := filepath.Abs(root)
	if e != nil {
		return e
	}
	abs, e := filepath.Abs(path)
	if e != nil {
		return e
	}
	if !within(rootAbs, abs) {
		return fmt.Errorf("refusing to remove path outside media root")
	}
	realRoot, e := filepath.EvalSymlinks(rootAbs)
	if e != nil {
		return e
	}
	parent, e := filepath.EvalSymlinks(filepath.Dir(abs))
	if e != nil {
		return e
	}
	if !within(realRoot, parent) {
		return fmt.Errorf("refusing to remove path through symlink outside media root")
	}
	return os.Remove(abs)
}
