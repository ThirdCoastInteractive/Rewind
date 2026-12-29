package exportq

import (
	"context"
	"sort"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/db"
)

// LiveSnapshot is one exports-page read: counts, the visible job window, and
// worker control. It does not read document_snapshot.
type LiveSnapshot struct {
	Totals           Totals
	Jobs             []Job
	Processing       []Job
	Paused           bool
	Concurrency      int
	MemoryLimitBytes int64
	ProcessingIDs    []string
	MaxEventID       int64
	Cursors          map[string]string
}

const liveCountSQL = `
SELECT
  CASE WHEN COALESCE(j.render_kind, 'export') IN ('frame', 'preview') THEN 'frames' ELSE 'exports' END AS lane_name,
  j.status::text AS status,
  count(*)::bigint AS n
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
WHERE j.status::text IN ('processing', 'queued', 'ready', 'error', 'cancelled')
  AND ($1::uuid IS NULL OR j.created_by = $1)
  AND ($2::text = '' OR COALESCE(j.render_kind, 'export') = $2)
  AND ($3::uuid IS NULL OR j.project_id = $3)
  AND ($4::uuid IS NULL OR p.folder_id = $4)
  AND ($5::text = '' OR j.queue_orientation = $5)
  AND ($6::timestamptz IS NULL OR j.created_at >= $6)
  AND ($7::text = '' OR j.title ILIKE '%' || $7 || '%' OR COALESCE(p.title, '') ILIKE '%' || $7 || '%' OR j.id::text ILIKE $7 || '%')
GROUP BY 1, 2`

// liveWindowSQL is the card window. Processing is unpaged. Other statuses honor
// the same limits as the exports page. Stored columns only: no document_snapshot.
const liveWindowSQL = db.ExportLiveWindowSQL

// Live reads queue counts, worker control, and the visible job cards.
// It does not parse render documents.
func (s *Service) Live(ctx context.Context, actor Actor, o SnapshotOptions) (LiveSnapshot, error) {
	var owner any
	if !actor.Admin {
		if strings.TrimSpace(actor.UserID) == "" {
			return LiveSnapshot{}, ErrInvalid
		}
		owner = actor.UserID
	}
	var project, folder, after any
	if o.ProjectID != "" {
		project = o.ProjectID
	}
	if o.FolderID != "" {
		folder = o.FolderID
	}
	if o.CreatedAfter != nil {
		after = *o.CreatedAfter
	}
	args := []any{owner, o.Kind, project, folder, strings.ToLower(o.Orientation), after, o.Query}
	out := LiveSnapshot{Totals: Totals{}}
	var orderRevision int64
	if err := func() error {
		v, err := sqlcQueries(s.pool).LiveLive(ctx)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&out.Paused, v.Paused); err != nil {
			return err
		}
		if err = sqlcAssign(&out.Concurrency, v.Concurrency); err != nil {
			return err
		}
		if err = sqlcAssign(&out.MemoryLimitBytes, v.MemoryLimitBytes); err != nil {
			return err
		}
		if err = sqlcAssign(&out.MaxEventID, v.Coalesce); err != nil {
			return err
		}
		if err = sqlcAssign(&orderRevision, v.Coalesce_2); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return LiveSnapshot{}, err
	}
	counts, err := s.pool.Query(ctx, liveCountSQL, args...)
	if err != nil {
		return LiveSnapshot{}, err
	}
	raw := map[string]map[string]int64{}
	for counts.Next() {
		var lane, status string
		var n int64
		if err := counts.Scan(&lane, &status, &n); err != nil {
			counts.Close()
			return LiveSnapshot{}, err
		}
		if raw[lane] == nil {
			raw[lane] = map[string]int64{}
		}
		raw[lane][status] = n
	}
	if err := counts.Err(); err != nil {
		counts.Close()
		return LiveSnapshot{}, err
	}
	counts.Close()
	out.Totals = rollupTotals(raw)
	lane := o.Lane
	if lane == "" {
		lane = "all"
	}
	windowArgs := append(append([]any{}, args...), lane,
		windowLimit(o.Limits, "queued"),
		windowLimit(o.Limits, "ready"),
		windowLimit(o.Limits, "error"),
		windowLimit(o.Limits, "cancelled"),
	)
	rows, err := s.pool.Query(ctx, liveWindowSQL, windowArgs...)
	if err != nil {
		return LiveSnapshot{}, err
	}
	defer rows.Close()
	for rows.Next() {
		job, laneMatch, err := scanLiveWindowJob(rows)
		if err != nil {
			return LiveSnapshot{}, err
		}
		if job.Status == "processing" {
			out.Processing = append(out.Processing, job)
		}
		if laneMatch && snapshotStatusVisible(o.Status, job.Status) {
			out.Jobs = append(out.Jobs, job)
		}
	}
	if err := rows.Err(); err != nil {
		return LiveSnapshot{}, err
	}
	sort.Slice(out.Processing, func(i, j int) bool {
		if !out.Processing[i].CreatedAt.Equal(out.Processing[j].CreatedAt) {
			return out.Processing[i].CreatedAt.Before(out.Processing[j].CreatedAt)
		}
		return out.Processing[i].ID < out.Processing[j].ID
	})
	if len(out.Processing) > 0 {
		out.ProcessingIDs = make([]string, len(out.Processing))
		for i, job := range out.Processing {
			out.ProcessingIDs[i] = job.ID
		}
	}
	out.Cursors = snapshotCursors(o, lane, out.Totals, out.Jobs, orderRevision)
	return out, nil
}

type liveWindowScanner interface {
	Scan(dest ...any) error
}

func scanLiveWindowJob(rows liveWindowScanner) (Job, bool, error) {
	var job Job
	var projectID *string
	var queuePos *float64
	var isShort bool
	var pct int
	var outUs int64
	var speed *float32
	var started, lastProgress, finished *time.Time
	var dur float64
	var loudness *float32
	var poster, ownerID, ownerName string
	var laneMatch bool
	var claimRN, pageRN int64
	if err := rows.Scan(
		&job.ID, &job.Title, &job.Attempts, &projectID, &job.ProjectTitle, &job.Kind, &job.Status, &job.Priority, &queuePos, &isShort,
		&job.Orientation, &job.Stage, &pct, &outUs, &speed, &started, &lastProgress,
		&job.CreatedAt, &finished, &dur, &job.SizeBytes, &loudness, &poster, &job.Error,
		&ownerID, &job.CreatedBy, &ownerName, &laneMatch, &claimRN, &pageRN,
	); err != nil {
		return Job{}, false, err
	}
	job.ProjectID = projectID
	job.QueuePos = queuePos
	job.Short = isShort
	job.Progress = float64(pct)
	job.StartedAt = started
	job.LastProgressAt = lastProgress
	job.FinishedAt = finished
	job.Author = Author{Kind: "human", ID: ownerID, Name: ownerName}
	if poster != "" {
		job.PosterURL = "/api/stitch/" + job.ID + "/poster"
	}
	if job.Status == "queued" && claimRN > 0 {
		job.Position = int(claimRN)
	}
	if dur > 0 {
		job.DurationSeconds = &dur
	}
	if speed != nil && *speed > 0 && dur > float64(outUs)/1e6 {
		v := float64(*speed)
		job.Speed = &v
		eta := (dur - float64(outUs)/1e6) / v
		job.ETASecs = &eta
	}
	if loudness != nil {
		v := float64(*loudness)
		job.LoudnessLUFS = &v
	}
	_ = pageRN
	return job, laneMatch, nil
}
