package exportq

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"thirdcoast.systems/rewind/internal/db"
)

// SnapshotOptions is the exports page filter and the per-status window.
// Limits applies to queued, ready, error, and cancelled. A missing status
// defaults to 50, an explicit 0 returns none, and values above 2000 clamp.
// Processing is never windowed.
type SnapshotOptions struct {
	Lane         string
	Kind         string
	Status       string
	ProjectID    string
	FolderID     string
	Orientation  string
	CreatedAfter *time.Time
	Query        string
	Limits       map[string]int
}

// Snapshot is the exports page: visible rows, totals, and worker control from
// one stitch_jobs scan of stored columns. The live tick uses Live.
type Snapshot struct {
	Jobs             []Job
	Processing       []Job
	Totals           Totals
	Paused           bool
	Concurrency      int
	MemoryLimitBytes int64
	ProcessingIDs    []string
	OldestQueuedAt   *time.Time
	MaxEventID       int64
	Cursors          map[string]string
}

// JobSection is the card list a status renders in. Failed and cancelled share one.
func JobSection(status string) string {
	switch status {
	case "processing", "queued", "ready":
		return status
	default:
		return "failed"
	}
}

// JobProgressKey changes only when the live card must be patched.
func JobProgressKey(job Job) string {
	return fmt.Sprintf("%s|%s|%.0f|%s", job.Status, job.Stage, job.Progress, JobSection(job.Status))
}

func windowLimit(limits map[string]int, status string) int {
	if limits == nil {
		return 50
	}
	v, ok := limits[status]
	if !ok || v < 0 {
		return 50
	}
	if v > 2000 {
		return 2000
	}
	return v
}

// Snapshot reads the filtered queue once. Admins see every row. Everyone else
// is limited to jobs they created. It does not call List, queueProjection, or
// the per-row authorize callback.
func (s *Service) Snapshot(ctx context.Context, actor Actor, o SnapshotOptions) (Snapshot, error) {
	lane := o.Lane
	if lane == "" {
		lane = "all"
	}
	var owner any
	if !actor.Admin {
		if strings.TrimSpace(actor.UserID) == "" {
			return Snapshot{}, ErrInvalid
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
	args := []any{
		lane,
		o.Kind,
		project,
		folder,
		strings.ToLower(o.Orientation),
		after,
		o.Query,
		owner,
		windowLimit(o.Limits, "queued"),
		windowLimit(o.Limits, "ready"),
		windowLimit(o.Limits, "error"),
		windowLimit(o.Limits, "cancelled"),
	}
	var (
		paused        bool
		concurrency   int
		memory        int64
		maxEventID    int64
		orderRevision int64
		totalsJSON    []byte
		jobsJSON      []byte
		oldest        *time.Time
	)
	err := s.pool.QueryRow(ctx, snapshotSQL, args...).Scan(&paused, &concurrency, &memory, &maxEventID, &orderRevision, &totalsJSON, &jobsJSON, &oldest)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, err
	}
	if err != nil {
		return Snapshot{}, err
	}
	var rawTotals map[string]map[string]int64
	if err := json.Unmarshal(totalsJSON, &rawTotals); err != nil {
		return Snapshot{}, err
	}
	var rawRows []snapshotRow
	if err := json.Unmarshal(jobsJSON, &rawRows); err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{
		Totals:           rollupTotals(rawTotals),
		Paused:           paused,
		Concurrency:      concurrency,
		MemoryLimitBytes: memory,
		OldestQueuedAt:   oldest,
		MaxEventID:       maxEventID,
		Cursors:          map[string]string{},
	}
	for _, row := range rawRows {
		job := row.job()
		if row.Status == "processing" && row.InFilter {
			out.Processing = append(out.Processing, job)
		}
		if row.InPage && snapshotStatusVisible(o.Status, row.Status) {
			out.Jobs = append(out.Jobs, job)
		}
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

// Worker is the queue chrome derived from the snapshot. Recent actions are not included.
func (s Snapshot) Worker() QueueState {
	return QueueState{
		Paused:           s.Paused,
		Concurrency:      s.Concurrency,
		MemoryLimitBytes: s.MemoryLimitBytes,
		Lanes: map[string]LaneCounts{
			"exports": laneCounts(s.Totals, "exports"),
			"frames":  laneCounts(s.Totals, "frames"),
		},
		ProcessingIDs:  append([]string(nil), s.ProcessingIDs...),
		OldestQueuedAt: s.OldestQueuedAt,
	}
}

func laneCounts(t Totals, lane string) LaneCounts {
	if t == nil || t[lane] == nil {
		return LaneCounts{}
	}
	return LaneCounts{Queued: t[lane]["queued"], Processing: t[lane]["processing"]}
}

func snapshotStatusVisible(filter, status string) bool {
	switch filter {
	case "", "all":
		return true
	default:
		return filter == status
	}
}

func rollupTotals(raw map[string]map[string]int64) Totals {
	out := Totals{"all": {}, "exports": {}, "frames": {}}
	for lane, counts := range raw {
		if out[lane] == nil {
			out[lane] = map[string]int64{}
		}
		for status, n := range counts {
			out[lane][status] += n
			out[lane]["all"] += n
			out["all"][status] += n
			out["all"]["all"] += n
		}
	}
	return out
}

func snapshotCursors(o SnapshotOptions, lane string, totals Totals, jobs []Job, orderRevision int64) map[string]string {
	cursors := map[string]string{}
	byStatus := map[string][]Job{}
	for _, job := range jobs {
		byStatus[job.Status] = append(byStatus[job.Status], job)
	}
	for _, status := range []string{"queued", "ready", "error", "cancelled"} {
		limit := windowLimit(o.Limits, status)
		got := byStatus[status]
		if limit <= 0 || len(got) == 0 {
			continue
		}
		total := totals["all"][status]
		if lane != "all" {
			total = totals[lane][status]
		}
		if int64(len(got)) >= total {
			continue
		}
		cursors[status] = encodeListCursor(got[len(got)-1], listFilterKey(ListOptions{
			Lane:         lane,
			Kind:         o.Kind,
			Status:       []string{status},
			ProjectID:    o.ProjectID,
			FolderID:     o.FolderID,
			Orientation:  o.Orientation,
			CreatedAfter: o.CreatedAfter,
			Query:        o.Query,
		}, orderRevision))
	}
	return cursors
}

func listFilterKey(o ListOptions, orderRevision int64) string {
	lane := o.Lane
	if lane == "" {
		lane = "all"
	}
	key := fmt.Sprintf("%s|%s|%s|%s|%s|%v|%v|%s|%s|%t", lane, strings.Join(o.Status, ","), o.ProjectID, o.FolderID, strings.ToLower(o.Orientation), o.CreatedAfter, o.CreatedBefore, o.Query, o.Kind, o.AllUsers)
	return key + fmt.Sprintf("|order:%d", orderRevision)
}

func encodeListCursor(j Job, filterKey string) string {
	raw, err := json.Marshal(cursor{Rank: rank(j.Status), Priority: j.Priority, QueuePos: j.QueuePos, Kind: j.Kind, Short: j.Short, Created: cursorTime(j), ID: j.ID, Filter: filterKey})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

type snapshotRow struct {
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	Attempts        int             `json:"attempts"`
	ProjectID       *string         `json:"project_id"`
	ProjectTitle    string          `json:"project_title"`
	Kind            string          `json:"kind"`
	Status          string          `json:"status"`
	Priority        int             `json:"priority"`
	QueuePos        *float64        `json:"queue_pos"`
	IsShort         bool            `json:"is_short"`
	Orientation     string          `json:"orientation"`
	Stage           string          `json:"stage"`
	ProgressPct     int             `json:"progress_pct"`
	ProgressOutUs   int64           `json:"progress_out_us"`
	ProgressSpeed   *float64        `json:"progress_speed"`
	StartedAt       *snapshotTime   `json:"started_at"`
	LastProgressAt  *snapshotTime   `json:"last_progress_at"`
	CreatedAt       snapshotTime    `json:"created_at"`
	FinishedAt      *snapshotTime   `json:"finished_at"`
	DurationSeconds float64         `json:"duration_seconds"`
	SizeBytes       int64           `json:"size_bytes"`
	LoudnessLUFS    *float64        `json:"loudness_lufs"`
	PosterPath      string          `json:"poster_path"`
	LastError       string          `json:"last_error"`
	CreatedByAgent  string          `json:"created_by_agent"`
	OwnerID         string          `json:"owner_id"`
	OwnerName       string          `json:"owner_name"`
	CensorResult    json.RawMessage `json:"censor_result"`
	LaneName        string          `json:"lane_name"`
	InFilter        bool            `json:"in_filter"`
	InPage          bool            `json:"in_page"`
	ClaimRN         int64           `json:"claim_rn"`
	PageRN          int64           `json:"page_rn"`
}

func (r snapshotRow) job() Job {
	j := Job{
		ID: r.ID, Title: r.Title, CreatedBy: r.CreatedByAgent, Attempts: r.Attempts, ProjectID: r.ProjectID, ProjectTitle: r.ProjectTitle,
		Kind: r.Kind, Status: r.Status, Priority: r.Priority, QueuePos: r.QueuePos, Short: r.IsShort,
		Orientation: r.Orientation, Stage: r.Stage, Progress: float64(r.ProgressPct),
		StartedAt: snapshotTimePtr(r.StartedAt), LastProgressAt: snapshotTimePtr(r.LastProgressAt), CreatedAt: r.CreatedAt.Time, FinishedAt: snapshotTimePtr(r.FinishedAt),
		SizeBytes: r.SizeBytes, Error: r.LastError,
		Author:       Author{Kind: "human", ID: r.OwnerID, Name: r.OwnerName},
		CensorResult: decodeCensorResult(r.CensorResult),
	}
	if r.PosterPath != "" {
		j.PosterURL = "/api/stitch/" + r.ID + "/poster"
	}
	if r.Status == "queued" && r.ClaimRN > 0 {
		j.Position = int(r.ClaimRN)
	}
	if r.DurationSeconds > 0 {
		d := r.DurationSeconds
		j.DurationSeconds = &d
	}
	if r.ProgressSpeed != nil {
		v := *r.ProgressSpeed
		j.Speed = &v
		if v > 0 && r.DurationSeconds > float64(r.ProgressOutUs)/1e6 {
			eta := (r.DurationSeconds - float64(r.ProgressOutUs)/1e6) / v
			j.ETASecs = &eta
		}
	}
	if r.LoudnessLUFS != nil {
		v := *r.LoudnessLUFS
		j.LoudnessLUFS = &v
	}
	return j
}

// snapshotTime accepts the RFC3339 and Postgres JSON datetime shapes.
type snapshotTime struct{ time.Time }

func (t *snapshotTime) UnmarshalJSON(data []byte) error {
	if string(data) == "null" || string(data) == `""` {
		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, err := parseSnapshotTime(text)
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}

func parseSnapshotTime(text string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-07",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05-07",
	}
	var last error
	for _, layout := range layouts {
		parsed, err := time.Parse(layout, text)
		if err == nil {
			return parsed, nil
		}
		last = err
	}
	return time.Time{}, last
}

func snapshotTimePtr(t *snapshotTime) *time.Time {
	if t == nil || t.Time.IsZero() {
		return nil
	}
	v := t.Time
	return &v
}

const snapshotSQL = db.ExportSnapshotSQL
