package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type previewRange struct {
	Range
	Index int `json:"index"`
	Count int `json:"count"`
}

// FFmpeg errors can include URLs and signed query strings. Keep them out of
// both local diagnostics and user-visible results.
var privatePreviewText = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://\S+|(?:authorization|bearer|secret|password|token|signature|api[_-]?key)[ :=]+[^\r\n]*|\?\S+=\S+)`)

func previewFailure(err error) string {
	if err == nil {
		return "missing cache entry"
	}
	message := privatePreviewText.ReplaceAllString(strings.TrimSpace(err.Error()), "[redacted]")
	return message[:min(600, len(message))]
}

// Count and enqueue under the same transaction lock. This bounds both one
// owner's backlog and total work even if several API servers are online.
const previewMutex = "SELECT pg_advisory_xact_lock(hashtextextended('rewind.editorial.previews',0))"

func (r *request) queuePreview(all []Range, start, end int, audio bool) (M, error) {
	if e := r.exec(previewMutex); e != nil {
		return nil, e
	}
	capacity, e := r.q.EditorialPreviewCapacity(r, r.User)
	if e != nil {
		return nil, e
	}
	if capacity.Active >= 64 || capacity.Personal >= 8 {
		return nil, errors.New("preview queue full, wait for a preview or cancel one")
	}
	page := make([]previewRange, 0, end-start)
	for i := start; i < end; i++ {
		page = append(page, previewRange{all[i], i, len(all)})
	}
	kind := "frames"
	if audio {
		kind = "audio"
	}
	t, e := r.q.EditorialPreviewCreate(r, &db.EditorialPreviewCreateParams{OwnerID: r.User, Actor: r.Identity, ProjectID: id(r.Project), JobID: id(r.Job), Revision: r.Revision, Kind: kind, Ranges: data(page)})
	if e != nil {
		return nil, e
	}
	return r.previewStatus(t)
}
func (r *request) readPreview() (M, error) {
	if r.op == "cancel_project_preview" {
		if r.Task == "" {
			return nil, errors.New("task_id required")
		}
		t, e := r.q.EditorialPreviewCancel(r, &db.EditorialPreviewCancelParams{OwnerID: r.User, ProjectID: id(r.Project), JobID: id(r.Job), Revision: r.Revision, TaskID: id(r.Task)})
		if errors.Is(e, pgx.ErrNoRows) {
			return nil, Conflict
		}
		if e != nil {
			return nil, e
		}
		return r.previewStatus(t)
	}
	t, e := r.q.EditorialPreviewRead(r, &db.EditorialPreviewReadParams{OwnerID: r.User, ProjectID: id(r.Project), JobID: id(r.Job), TaskID: id(r.Task)})
	if errors.Is(e, pgx.ErrNoRows) {
		if r.Task == "" {
			return M{"status": "none", "items": []M{}, "completed": 0, "total": 0, "has_more": false}, nil
		}
		return nil, Missing
	}
	if e != nil {
		return nil, e
	}
	return r.previewStatus(t)
}
func (r *request) previewStatus(t *db.EditorialPreview) (M, error) {
	var page []previewRange
	var results []M
	if json.Unmarshal(t.Ranges, &page) != nil || len(page) == 0 || json.Unmarshal(t.Results, &results) != nil {
		return nil, errors.New("invalid saved preview")
	}
	next := page[0].Index + len(page)
	out := M{"task_id": t.ID.String(), "project_id": t.ProjectID.String(), "revision": t.Revision, "kind": t.Kind, "status": t.Status,
		"completed": len(results), "total": len(page), "available": page[0].Count, "has_more": next < page[0].Count, "next_offset": next, "items": []M{}, "updated_at": t.UpdatedAt.Time}
	if t.JobID.Valid {
		out["job_id"] = t.JobID.String()
	}
	if t.Error != "" && t.Status == "failed" {
		out["error"] = t.Error
	}
	// Persist references, never bearer URLs. Recheck project access in Run and
	// sign on read only, with the remaining life of the private file cache.
	if r.op == "get_project_preview" && t.Status != "cancelled" {
		for _, item := range results {
			key := str(item["cache_id"])
			delete(item, "cache_id")
			created, ok := stitch.PreviewFileTime(key)
			if !ok || r.PreviewURL == nil {
				item["status"] = "expired"
				if t.Status == "complete" {
					out["status"] = "failed"
					out["error"] = "A preview expired. Request a fresh preview."
				}
				continue
			}
			link, e := r.PreviewURL(key, created)
			if e != nil {
				return nil, e
			}
			item["asset_url"] = link
		}
		out["items"] = results
	}
	return out, nil
}

// PreviewRenderer returns a cached sample and its technical metadata. The
// worker grants only the fixed render operation authorized by each request.
type PreviewRenderer func(context.Context, *db.EditorialPreview, Range) (M, error)

func claimPreview(ctx context.Context, dbc *db.DatabaseConnection) (*db.EditorialPreview, error) {
	tx, e := dbc.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, previewMutex); e != nil {
		return nil, e
	}
	t, e := db.New(tx).EditorialPreviewClaim(ctx)
	if e != nil {
		return nil, e
	}
	return t, tx.Commit(ctx)
}

// RunPreviewWorkers starts two bounded consumers. Each renders one sample at
// a time, with no database transaction held during FFmpeg or image processing.
func RunPreviewWorkers(ctx context.Context, dbc *db.DatabaseConnection, render PreviewRenderer) {
	if plugin.LiveIngest() != nil || dbc == nil || dbc.Pool == nil || render == nil {
		return
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				task, e := claimPreview(ctx, dbc)
				if e == nil {
					processPreview(ctx, dbc, task, render)
					continue
				}
				if !errors.Is(e, pgx.ErrNoRows) && ctx.Err() == nil {
					slog.Warn("preview queue unavailable", "err", e)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}()
	}
	wg.Wait()
}

func processPreview(ctx context.Context, dbc *db.DatabaseConnection, t *db.EditorialPreview, render PreviewRenderer) {
	q := dbc.Queries(ctx)
	release := func(retry bool, message string) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		if _, err := q.EditorialPreviewRelease(cleanup, &db.EditorialPreviewReleaseParams{TaskID: t.ID, LeaseID: t.LeaseID, Retry: retry, Reason: message}); err != nil {
			slog.Warn("preview lease will expire", "task", t.ID.String(), "err", err)
		}
	}
	var page []previewRange
	var items []M
	if t.Attempts > 3 || json.Unmarshal(t.Ranges, &page) != nil || json.Unmarshal(t.Results, &items) != nil || len(page) <= len(items) {
		release(false, "Repeated interruptions. Start a new preview.")
		return
	}
	// Resume from the first missing cache entry if the host was down for longer
	// than a preview's lifetime. A completed prefix never needs a second decode.
	for i, item := range items {
		if _, ok := stitch.PreviewFileTime(str(item["cache_id"])); !ok {
			items = items[:i]
			break
		}
	}
	check := func(c context.Context) bool {
		ok, e := q.EditorialPreviewAllowed(c, &db.EditorialPreviewAllowedParams{TaskID: t.ID, LeaseID: t.LeaseID})
		return e == nil && ok
	}
	child, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		poll := time.NewTicker(time.Second)
		defer poll.Stop()
		for {
			select {
			case <-child.Done():
				return
			case <-poll.C:
				if _, e := q.EditorialPreviewRenew(child, &db.EditorialPreviewRenewParams{TaskID: t.ID, LeaseID: t.LeaseID}); e != nil || !check(child) {
					stop()
					return
				}
			}
		}
	}()
	defer func() { stop(); <-stopped }()
	for _, sample := range page[len(items):] {
		if !check(child) {
			release(ctx.Err() != nil, "Access, assignment or revision changed. Refresh the project.")
			return
		}
		c, cancel := context.WithTimeout(child, 90*time.Second)
		item, e := render(c, t, sample.Range)
		cancel()
		if child.Err() != nil || !check(child) {
			release(ctx.Err() != nil, "Access, assignment or revision changed. Refresh the project.")
			return
		}
		if e != nil || item == nil || !id(str(item["cache_id"])).Valid {
			slog.Warn("preview render failed", "task", t.ID.String(), "kind", t.Kind, "attempt", t.Attempts, "start_us", sample.Start, "reason", previewFailure(e))
			if e != nil && strings.Contains(e.Error(), "has no word timings") {
				release(false, "Transcribe the source recording or repair its word timings, then retry.")
				return
			}
			release(t.Attempts < 3, "Could not render the sample. Check the recording and available storage, then retry.")
			return
		}
		delete(item, "asset_url")
		item["role"] = sample.Role
		item["start_us"] = sample.Start
		item["end_us"] = sample.End
		items = append(items, item)
		_, e = q.EditorialPreviewCheckpoint(child, &db.EditorialPreviewCheckpointParams{TaskID: t.ID, LeaseID: t.LeaseID, Results: data(items), Done: len(items) == len(page)})
		if e != nil {
			slog.Warn("preview checkpoint failed", "task", t.ID.String(), "reason", previewFailure(e))
			release(true, "Preview checkpoint interrupted.")
			return
		}
		t.Attempts = 1
	}
}
