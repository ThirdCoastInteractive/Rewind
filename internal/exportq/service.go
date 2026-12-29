package exportq

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"thirdcoast.systems/rewind/internal/db"
)

// Service applies the shared export queue policy used by HTTP and MCP.
type Service struct {
	pool      *pgxpool.Pool
	authorize AccessFunc
	logTail   LogTailFunc
}

// New returns a queue service backed by PostgreSQL.
func New(pool *pgxpool.Pool, authorize AccessFunc) *Service {
	return &Service{pool: pool, authorize: authorize}
}

// SetLogTailProvider installs a shared log source used by authorized Detail calls.
func (s *Service) SetLogTailProvider(provider LogTailFunc) {
	s.logTail = provider
}

// MutationResult describes the committed IDs and operation result.
type MutationResult struct {
	Status           string          `json:"status"`
	Updated          int             `json:"updated"`
	IDs              []string        `json:"ids"`
	Cancelled        int             `json:"cancelled,omitempty"`
	Killed           []string        `json:"killed,omitempty"`
	Requeued         int             `json:"requeued,omitempty"`
	Holds            []HoldView      `json:"holds,omitempty"`
	EventID          int64           `json:"event_id,omitempty"`
	Position         int             `json:"position,omitempty"`
	Priority         int             `json:"priority,omitempty"`
	QueuePos         *float64        `json:"queue_pos,omitempty"`
	Paused           *bool           `json:"paused,omitempty"`
	Concurrency      *int            `json:"concurrency,omitempty"`
	MemoryLimitBytes *int64          `json:"memory_limit_bytes,omitempty"`
	Positions        []PositionEntry `json:"positions,omitempty"`
}

// PositionEntry reports one job's current one-based claim position and priority.
type PositionEntry struct {
	ID       string   `json:"id"`
	Position int      `json:"position"`
	Priority int      `json:"priority"`
	QueuePos *float64 `json:"queue_pos,omitempty"`
}

type cursor struct {
	Rank     int       `json:"r"`
	Priority int       `json:"p"`
	QueuePos *float64  `json:"q,omitempty"`
	Kind     string    `json:"k,omitempty"`
	Short    bool      `json:"s,omitempty"`
	Created  time.Time `json:"c"`
	ID       string    `json:"i"`
	Filter   string    `json:"f"`
}

func cursorTime(j Job) time.Time {
	if rank(j.Status) >= 2 && j.FinishedAt != nil {
		return *j.FinishedAt
	}
	return j.CreatedAt
}

// List returns matching accessible jobs and totals, authorizing rows before either is computed.
func (s *Service) List(ctx context.Context, actor Actor, o ListOptions) (ListResult, error) {
	if o.AllUsers && !actor.Admin {
		return ListResult{}, ErrForbidden
	}
	if o.PageSize <= 0 {
		o.PageSize = 50
	}
	if o.PageSize > 200 {
		o.PageSize = 200
	}
	if o.ID != "" {
		if _, err := uuid.Parse(o.ID); err != nil {
			return ListResult{}, ErrInvalid
		}
		// A single id drops the other filters, including the schedule pass.
		o.skipSchedule = true
	}
	where, args, err := s.listingWhere(actor, o)
	if err != nil {
		return ListResult{}, err
	}
	lane := o.Lane
	if lane == "" {
		lane = "all"
	}
	statuses := o.Status
	if len(statuses) == 0 {
		statuses = nil
	}
	filterKey := fmt.Sprintf("%s|%s|%s|%s|%s|%v|%v|%s|%s|%t", lane, strings.Join(statuses, ","), o.ProjectID, o.FolderID, strings.ToLower(o.Orientation), o.CreatedAfter, o.CreatedBefore, o.Query, o.Kind, o.AllUsers)
	var orderRevision int64
	if err := func() error {
		v, err := sqlcQueries(s.pool).ServiceList(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&orderRevision, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return ListResult{}, err
	}
	filterKey += fmt.Sprintf("|order:%d", orderRevision)
	query := `SELECT j.id::text, j.title, j.attempts, j.project_id::text, COALESCE(p.title,''), COALESCE(j.render_kind,'export'), j.status::text, j.priority, j.queue_pos, j.is_short, j.queue_orientation, COALESCE(j.stage,''), j.progress_pct, j.progress_out_us, j.progress_speed, j.started_at, j.last_progress_at, j.created_at, j.finished_at, COALESCE(j.duration_seconds,CASE WHEN j.range_end_us>j.range_start_us THEN (j.range_end_us-j.range_start_us)::float8/1000000 ELSE 0 END), j.size_bytes, j.loudness_lufs, COALESCE(j.last_error,''), j.created_by::text, j.created_by_agent, COALESCE(u.user_name,''), CASE WHEN jsonb_typeof(j.censor_result) = 'object' THEN j.censor_result - 'spans' ELSE j.censor_result END FROM stitch_jobs j LEFT JOIN stitch_projects p ON p.id=j.project_id LEFT JOIN users u ON u.id=j.created_by WHERE ` + where + ` ORDER BY CASE j.status::text WHEN 'processing' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END, CASE WHEN j.status::text='queued' THEN j.priority END, CASE WHEN j.status::text='queued' THEN j.queue_pos END NULLS LAST, CASE WHEN j.status::text='queued' AND COALESCE(j.render_kind,'export')='export' THEN 0 WHEN j.status::text='queued' THEN 1 END, CASE WHEN j.status::text='queued' THEN CASE WHEN j.is_short THEN 0 ELSE 1 END END, CASE WHEN j.status::text='queued' THEN j.created_at END, COALESCE(j.finished_at,j.created_at) DESC, j.id`
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return ListResult{}, err
	}
	defer rows.Close()
	accessible := []Job{}
	totals := Totals{}
	for rows.Next() {
		var j Job
		var pid *string
		var qpos *float64
		var short bool
		var orient string
		var stage string
		var pct int
		var out int64
		var speed *float32
		var started, last, finished *time.Time
		var dur float64
		var loud *float32
		var owner, name string
		var censorRaw []byte
		if err := rows.Scan(&j.ID, &j.Title, &j.Attempts, &pid, &j.ProjectTitle, &j.Kind, &j.Status, &j.Priority, &qpos, &short, &orient, &stage, &pct, &out, &speed, &started, &last, &j.CreatedAt, &finished, &dur, &j.SizeBytes, &loud, &j.Error, &owner, &j.CreatedBy, &name, &censorRaw); err != nil {
			return ListResult{}, err
		}
		j.ProjectID = pid
		j.QueuePos = qpos
		j.Short = short
		j.Orientation = orient
		j.Stage = stage
		j.PosterURL = "/api/stitch/" + j.ID + "/poster"
		j.Progress = float64(pct)
		j.StartedAt = started
		j.LastProgressAt = last
		j.FinishedAt = finished
		if dur > 0 {
			j.DurationSeconds = &dur
		}
		if speed != nil {
			v := float64(*speed)
			j.Speed = &v
			if v > 0 && dur > float64(out)/1e6 {
				eta := (dur - float64(out)/1e6) / v
				j.ETASecs = &eta
			}
		}
		if loud != nil {
			v := float64(*loud)
			j.LoudnessLUFS = &v
		}
		j.Author = Author{Kind: "human", ID: owner, Name: name}
		j.CensorResult = decodeCensorResult(censorRaw)
		ok := true
		if s.authorize != nil && !o.listingScope {
			ok, err = s.authorize(ctx, actor, j.ID)
			if err != nil {
				return ListResult{}, err
			}
		}
		if !ok {
			continue
		}
		accessible = append(accessible, j)
		lm := laneOf(j.Kind)
		if totals["all"] == nil {
			totals["all"] = map[string]int64{}
		}
		totals["all"]["all"]++
		totals["all"][j.Status]++
		if totals[lm] == nil {
			totals[lm] = map[string]int64{}
		}
		totals[lm]["all"]++
		totals[lm][j.Status]++
	}
	if err := rows.Err(); err != nil {
		return ListResult{}, err
	}
	if !o.skipSchedule {
		queue, globalPositions, estimates, ok, e := s.queueProjection(ctx, actor)
		if e != nil {
			return ListResult{}, e
		}
		_ = queue // The complete readable queue supplies observed runtimes for estimates.
		for i := range accessible {
			if p := globalPositions[accessible[i].ID]; p > 0 {
				accessible[i].Position = p
			}
			if estimate, exists := estimates[accessible[i].ID]; ok && exists {
				start, seconds := estimate.at, estimate.seconds
				accessible[i].EstimatedStartAt = &start
				accessible[i].EstimatedStartSeconds = &seconds
			}
		}
	}
	start := 0
	if o.Cursor != "" {
		raw, e := base64.RawURLEncoding.DecodeString(o.Cursor)
		if e != nil {
			return ListResult{}, ErrInvalid
		}
		var c cursor
		if json.Unmarshal(raw, &c) != nil {
			return ListResult{}, ErrInvalid
		}
		if c.Filter != filterKey {
			return ListResult{}, ErrInvalid
		}
		anchorFound := false
		firstAfter := len(accessible)
		for i, j := range accessible {
			if j.ID == c.ID {
				anchorFound = j.Priority == c.Priority && equalFloat(j.QueuePos, c.QueuePos) && j.Kind == c.Kind && j.Short == c.Short && rank(j.Status) == c.Rank && cursorTime(j).Equal(c.Created)
			}
			if afterCursor(j, c) && firstAfter == len(accessible) {
				firstAfter = i
			}
		}
		if !anchorFound {
			return ListResult{}, ErrInvalid
		}
		start = firstAfter
	}
	end := start + o.PageSize
	if end > len(accessible) {
		end = len(accessible)
	}
	page := accessible[start:end]
	if o.skipSchedule {
		queuePosition := 0
		for _, j := range accessible[:start] {
			if j.Status == "queued" {
				queuePosition++
			}
		}
		for i := range page {
			if page[i].Status == "queued" {
				queuePosition++
				page[i].Position = queuePosition
			}
		}
	} else {
		for i := range page {
			if p := accessible[start+i].Position; p > 0 {
				page[i].Position = p
			}
		}
	}
	result := ListResult{Jobs: page, Totals: totals}
	gate := s.queueGate(ctx)
	for i := range result.Jobs {
		result.Jobs[i] = DecorateJob(result.Jobs[i], gate)
	}
	if end < len(accessible) && end > start {
		j := accessible[end-1]
		r := rank(j.Status)
		raw, _ := json.Marshal(cursor{Rank: r, Priority: j.Priority, QueuePos: j.QueuePos, Kind: j.Kind, Short: j.Short, Created: cursorTime(j), ID: j.ID, Filter: filterKey})
		result.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return result, nil
}

// decodeCensorResult turns a stored censor_result into the queue summary.
// SQL null, JSON null, and a value that is not the summary object stay nil.
func decodeCensorResult(raw []byte) *CensorResult {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return nil
	}
	var result CensorResult
	if json.Unmarshal(raw, &result) != nil {
		return nil
	}
	return &result
}

func equalFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func rank(s string) int {
	switch s {
	case "processing":
		return 0
	case "queued":
		return 1
	default:
		return 2
	}
}

// queueProjection calculates positions and conservative start estimates from the full accessible queue.
func (s *Service) queueProjection(ctx context.Context, actor Actor) ([]Job, map[string]int, map[string]struct {
	at      time.Time
	seconds float64
}, bool, error) {
	all := []Job{}
	o := ListOptions{Lane: "all", Status: []string{"processing", "queued"}, PageSize: 200, skipSchedule: true}
	for {
		page, err := s.List(ctx, actor, o)
		if err != nil {
			return nil, nil, nil, false, err
		}
		all = append(all, page.Jobs...)
		if page.NextCursor == "" {
			break
		}
		o.Cursor = page.NextCursor
	}
	positions, err := s.queuedClaimPositions(ctx)
	if err != nil {
		return nil, nil, nil, false, err
	}
	var total int
	if err := func() error {
		v, err := sqlcQueries(s.pool).ServiceQueueProjection2(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&total, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return nil, nil, nil, false, err
	}
	if total != len(all) {
		return all, positions, map[string]struct {
			at      time.Time
			seconds float64
		}{}, false, nil
	}
	var paused bool
	var concurrency int
	if err := func() error {
		v, err := sqlcQueries(s.pool).ServiceQueueProjection3(ctx)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&paused, v.Paused); err != nil {
			return err
		}
		if err = sqlcAssign(&concurrency, v.Concurrency); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return nil, nil, nil, false, err
	}
	if paused || concurrency < 1 {
		return all, positions, map[string]struct {
			at      time.Time
			seconds float64
		}{}, false, nil
	}
	avail := make([]time.Time, concurrency)
	now := time.Now()
	observedSpeeds := []float64{}
	for _, j := range all {
		if j.Status != "processing" {
			continue
		}
		if j.ETASecs == nil || j.LastProgressAt == nil || now.Sub(*j.LastProgressAt) > 2*time.Minute {
			return all, positions, map[string]struct {
				at      time.Time
				seconds float64
			}{}, false, nil
		}
		if j.Speed != nil && *j.Speed > 0 {
			observedSpeeds = append(observedSpeeds, *j.Speed)
		}
		best := 0
		for i := 1; i < len(avail); i++ {
			if avail[i].Before(avail[best]) {
				best = i
			}
		}
		avail[best] = now.Add(time.Duration(*j.ETASecs * float64(time.Second)))
	}
	if len(observedSpeeds) == 0 {
		return all, positions, map[string]struct {
			at      time.Time
			seconds float64
		}{}, false, nil
	}
	sort.Float64s(observedSpeeds)
	observedSpeed := observedSpeeds[len(observedSpeeds)/2]
	estimates := map[string]struct {
		at      time.Time
		seconds float64
	}{}
	for _, j := range all {
		if j.Status != "queued" {
			continue
		}
		if j.DurationSeconds == nil || *j.DurationSeconds <= 0 {
			return all, positions, map[string]struct {
				at      time.Time
				seconds float64
			}{}, false, nil
		}
		best := 0
		for i := 1; i < len(avail); i++ {
			if avail[i].Before(avail[best]) {
				best = i
			}
		}
		start := avail[best]
		if start.IsZero() {
			start = now
		}
		seconds := start.Sub(now).Seconds()
		if seconds < 0 {
			seconds = 0
		}
		estimates[j.ID] = struct {
			at      time.Time
			seconds float64
		}{start, seconds}
		// Duration is output media time; scale it by observed processing speed to
		// avoid presenting media duration as wall-clock runtime.
		avail[best] = start.Add(time.Duration((*j.DurationSeconds / observedSpeed) * float64(time.Second)))
	}
	return all, positions, estimates, true, nil
}

func (s *Service) queuedClaimPositions(ctx context.Context) (map[string]int, error) {
	positions := map[string]int{}
	if s == nil || s.pool == nil {
		return positions, nil
	}
	ids, err := sqlcQueries(s.pool).StitchQueuedClaimOrder(ctx)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		positions[id] = i + 1
	}
	return positions, nil
}

func (s *Service) queueGate(ctx context.Context) QueueGateView {
	if s == nil || s.pool == nil {
		return QueueGateView{}
	}
	row, err := sqlcQueries(s.pool).ExportQueueGate(ctx)
	if err != nil || row == nil {
		return QueueGateView{}
	}
	return QueueGateView{Paused: row.Paused, Concurrency: int(row.Concurrency), Processing: int(row.Column4)}
}

func afterCursor(j Job, c cursor) bool {
	r := rank(j.Status)
	if r != c.Rank {
		return r > c.Rank
	}
	if r == 1 {
		if j.Priority != c.Priority {
			return j.Priority > c.Priority
		}
		if (j.QueuePos == nil) != (c.QueuePos == nil) {
			return j.QueuePos == nil
		}
		if j.QueuePos != nil && c.QueuePos != nil && *j.QueuePos != *c.QueuePos {
			return *j.QueuePos > *c.QueuePos
		}
		jk, ck := 1, 1
		if j.Kind == "export" {
			jk = 0
		}
		if c.Kind == "export" {
			ck = 0
		}
		if jk != ck {
			return jk > ck
		}
		if j.Short != c.Short {
			return !j.Short
		}
		if !cursorTime(j).Equal(c.Created) {
			return cursorTime(j).After(c.Created)
		}
	} else if !cursorTime(j).Equal(c.Created) {
		return cursorTime(j).Before(c.Created)
	}
	return j.ID > c.ID
}
func laneOf(k string) string {
	if k == "frame" || k == "preview" {
		return "frames"
	}
	return "exports"
}

// selectorScope maps a kind filter onto the list lane. An empty kind matches
// every render kind. Callers that must stay export-only pass "export".
func selectorScope(kind string) (lane, exact string) {
	kind = strings.TrimSpace(kind)
	switch kind {
	case "", "all", "any":
		return "all", ""
	case "frame", "preview":
		return "all", kind
	default:
		return "exports", kind
	}
}

// SelectIDs resolves legacy filter selectors to accessible job IDs before a mutation.
func (s *Service) SelectIDs(ctx context.Context, actor Actor, sel Selector) ([]string, error) {
	if sel.Limit <= 0 {
		sel.Limit = 200
	}
	if sel.Limit > 1000 {
		sel.Limit = 1000
	}
	lane, kind := selectorScope(sel.Kind)
	statuses := []string{"queued"}
	if sel.IncludeProcessing {
		statuses = append(statuses, "processing")
	}
	o := ListOptions{ID: sel.JobID, Lane: lane, Kind: kind, Status: statuses, ProjectID: sel.ProjectID, FolderID: sel.FolderID, Orientation: sel.Orientation, CreatedBefore: sel.CreatedBefore, PageSize: 200}
	ids := make([]string, 0, min(sel.Limit, 200))
	for len(ids) < sel.Limit {
		page, err := s.List(ctx, actor, o)
		if err != nil {
			return nil, err
		}
		for _, j := range page.Jobs {
			ids = append(ids, j.ID)
			if len(ids) == sel.Limit {
				break
			}
		}
		if page.NextCursor == "" || len(ids) == sel.Limit {
			break
		}
		o.Cursor = page.NextCursor
	}
	return ids, nil
}

func (s *Service) allowed(ctx context.Context, a Actor, id string) error {
	var owner string
	err := s.pool.QueryRow(ctx, "SELECT created_by::text FROM stitch_jobs WHERE id=$1::uuid", id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if a.Kind == "bot" && !a.Admin && owner != a.UserID {
		return ErrForbidden
	}
	if s.authorize == nil && !a.Admin && owner != a.UserID {
		return ErrForbidden
	}
	if s.authorize != nil {
		ok, e := s.authorize(ctx, a, id)
		if e != nil {
			return e
		}
		if !ok {
			return ErrForbidden
		}
	}
	return nil
}

func (s *Service) canRead(ctx context.Context, a Actor, id string) error {
	var owner string
	err := s.pool.QueryRow(ctx, "SELECT created_by::text FROM stitch_jobs WHERE id=$1::uuid", id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if s.authorize != nil {
		ok, e := s.authorize(ctx, a, id)
		if e != nil {
			return e
		}
		if !ok {
			return ErrForbidden
		}
		return nil
	}
	if !a.Admin && owner != a.UserID {
		return ErrForbidden
	}
	return nil
}
func (s *Service) event(ctx context.Context, tx pgx.Tx, a Actor, id, kind, detail string, before, after any) (int64, error) {
	b, _ := json.Marshal(before)
	af, _ := json.Marshal(after)
	var operationID string
	if err := func() error {
		v, err := sqlcQueries(tx).ServiceEvent(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&operationID, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return 0, err
	}
	if _, err := sqlcQueries(tx).ServiceEvent2Args(ctx, operationID); err != nil {
		return 0, err
	}
	var eid int64
	err := func() error {
		v, err := sqlcQueries(tx).ServiceEvent3Args(ctx, id, kind, detail, string(b), string(af), authorKind(a), a.ID, a.Name, operationID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&eid, v); err != nil {
			return err
		}
		return nil
	}()
	return eid, err
}
func eventJobID(raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	id := raw
	return &id
}

func authorKind(a Actor) string {
	if a.Kind == "bot" {
		return "bot"
	}
	return "human"
}

// listingWhere is the exports listing filter: lane, status, project, folder,
// orientation, time, query, kind, id, and the SQL owner scope. A single id
// drops the other predicates so Postgres does not see untyped parameters
// (SQLSTATE 42P18). listingScope counts with created_by in SQL instead of
// calling authorize.
func (s *Service) listingWhere(actor Actor, o ListOptions) (string, []any, error) {
	if o.ID != "" {
		if _, err := uuid.Parse(o.ID); err != nil {
			return "", nil, ErrInvalid
		}
	}
	lane := o.Lane
	if lane == "" {
		lane = "all"
	}
	statuses := o.Status
	if len(statuses) == 0 {
		statuses = nil
	}
	var proj, folder, after, before any
	if o.ProjectID != "" {
		proj = o.ProjectID
	}
	if o.FolderID != "" {
		folder = o.FolderID
	}
	if o.CreatedAfter != nil {
		after = *o.CreatedAfter
	}
	if o.CreatedBefore != nil {
		before = *o.CreatedBefore
	}
	args := []any{lane, statuses, proj, folder, strings.ToLower(o.Orientation), after, o.Query, o.Kind, nil, before}
	where := []string{
		"($1::text='all' OR ($1='exports' AND COALESCE(j.render_kind,'export')='export') OR ($1='frames' AND COALESCE(j.render_kind,'export') IN ('frame','preview')))",
		"($2::text[] IS NULL OR j.status::text=ANY($2::text[]))",
		"($3::uuid IS NULL OR j.project_id=$3)",
		"($4::uuid IS NULL OR EXISTS(SELECT 1 FROM stitch_projects p WHERE p.id=j.project_id AND p.folder_id=$4))",
		"($5::text='' OR j.queue_orientation=$5)",
		"($6::timestamptz IS NULL OR j.created_at >= $6)",
		"($7::text='' OR j.title ILIKE '%'||$7||'%' OR COALESCE(p.title,'') ILIKE '%'||$7||'%' OR j.id::text ILIKE $7||'%')",
		"($8::text='' OR COALESCE(j.render_kind,'export')=$8)",
		"($9::uuid IS NULL OR j.id=$9::uuid)",
		"($10::timestamptz IS NULL OR j.created_at <= $10)",
	}
	sqlOwner := !o.AllUsers && !actor.Admin && (s.authorize == nil || o.listingScope)
	if o.ID != "" {
		// Drop unused nil filters. Postgres cannot type parameters the statement does not reference (SQLSTATE 42P18).
		args = []any{o.ID}
		where = []string{"j.id=$1::uuid"}
		if sqlOwner {
			where = append(where, "j.created_by=$2::uuid")
			args = append(args, actor.UserID)
		}
	} else if sqlOwner {
		where = append(where, "j.created_by=$11::uuid")
		args = append(args, actor.UserID)
	}
	return strings.Join(where, " AND "), args, nil
}

// queueFromListingSQL aggregates the listing filter. Counts stay in SQL.
// The constant status predicate lets the planner use the queue index even
// when the listing status argument is a parameter. It reads stored queue
// columns only.
const queueFromListingSQL = `
SELECT
  c.paused,
  c.concurrency,
  c.memory_limit_bytes,
  a.exports_queued,
  a.exports_processing,
  a.frames_queued,
  a.frames_processing,
  a.processing_ids,
  a.processing_export_ids,
  a.oldest_queued_at
FROM export_queue_control c
CROSS JOIN (
  SELECT
    count(*) FILTER (WHERE lane = 'exports' AND status = 'queued')::bigint AS exports_queued,
    count(*) FILTER (WHERE lane = 'exports' AND status = 'processing')::bigint AS exports_processing,
    count(*) FILTER (WHERE lane = 'frames' AND status = 'queued')::bigint AS frames_queued,
    count(*) FILTER (WHERE lane = 'frames' AND status = 'processing')::bigint AS frames_processing,
    COALESCE(array_agg(id ORDER BY created_at, id) FILTER (WHERE status = 'processing'), '{}'::text[]) AS processing_ids,
    COALESCE(array_agg(id ORDER BY created_at, id) FILTER (WHERE status = 'processing' AND lane = 'exports'), '{}'::text[]) AS processing_export_ids,
    min(created_at) FILTER (WHERE status = 'queued') AS oldest_queued_at
  FROM (
    SELECT j.id::text AS id,
           j.status::text AS status,
           j.created_at,
           CASE WHEN COALESCE(j.render_kind, 'export') IN ('frame', 'preview') THEN 'frames' ELSE 'exports' END AS lane
    FROM stitch_jobs j
    LEFT JOIN stitch_projects p ON p.id = j.project_id
    WHERE {{LISTING_WHERE}}
      AND j.status::text IN ('queued', 'processing')
  ) listed
) a
WHERE c.id = true`

func queueListingSQL(where string) string {
	return strings.ReplaceAll(queueFromListingSQL, "{{LISTING_WHERE}}", where)
}

// listingQuery is the queue read: the exports listing filter plus SQL counts.
// It does not call Snapshot or authorize.
func (s *Service) listingQuery(actor Actor, o ListOptions) (string, []any, error) {
	o.listingScope = true
	o.skipSchedule = true
	if !actor.Admin {
		if _, err := uuid.Parse(strings.TrimSpace(actor.UserID)); err != nil {
			return queueListingSQL("false"), nil, nil
		}
	}
	where, args, err := s.listingWhere(actor, o)
	if err != nil {
		return "", nil, err
	}
	return queueListingSQL(where), args, nil
}

// Queue returns worker settings and per-lane counts from the listing query.
// It does not rebuild an export snapshot or authorize each job.
func (s *Service) Queue(ctx context.Context, actor Actor) (QueueState, error) {
	var out QueueState
	out.Lanes = map[string]LaneCounts{"exports": {}, "frames": {}}
	query, args, err := s.listingQuery(actor, ListOptions{
		Lane:     "all",
		Status:   []string{"queued", "processing"},
		AllUsers: actor.Admin,
	})
	if err != nil {
		return out, err
	}
	var exportsQueued, exportsProcessing, framesQueued, framesProcessing int64
	var ids []string
	err = s.pool.QueryRow(ctx, query, args...).Scan(
		&out.Paused,
		&out.Concurrency,
		&out.MemoryLimitBytes,
		&exportsQueued,
		&exportsProcessing,
		&framesQueued,
		&framesProcessing,
		&ids,
		&out.ProcessingExportIDs,
		&out.OldestQueuedAt,
	)
	if err != nil {
		return out, err
	}
	out.Lanes["exports"] = LaneCounts{Queued: exportsQueued, Processing: exportsProcessing}
	out.Lanes["frames"] = LaneCounts{Queued: framesQueued, Processing: framesProcessing}
	if len(ids) > 0 {
		out.ProcessingIDs = ids
	}
	return out, nil
}

// Detail returns one accessible job with its timeline and retained log tail.
func (s *Service) Detail(ctx context.Context, actor Actor, id string, logLines int) (DetailResult, error) {
	if logLines <= 0 {
		logLines = 50
	}
	if logLines > 200 {
		logLines = 200
	}
	res, err := s.List(ctx, actor, ListOptions{Lane: "all", PageSize: 1, ID: id, Status: []string{"processing", "queued", "ready", "error", "cancelled"}})
	if err != nil {
		return DetailResult{}, err
	}
	var job Job
	found := false
	for _, j := range res.Jobs {
		if j.ID == id {
			job = j
			found = true
			break
		}
	}
	if !found {
		return DetailResult{}, ErrNotFound
	}
	var lines []string
	if s.logTail != nil {
		lines, _ = s.logTail(ctx, id, logLines)
	}
	if len(lines) == 0 {
		var tail string
		_ = s.pool.QueryRow(ctx, "SELECT COALESCE(log_tail,'') FROM stitch_jobs WHERE id=$1", id).Scan(&tail)
		trimmed := strings.TrimRight(tail, "\n")
		if trimmed != "" {
			lines = strings.Split(trimmed, "\n")
		}
	}
	if len(lines) > logLines {
		lines = lines[len(lines)-logLines:]
	}
	rows, e := sqlcQueries(s.pool).ServiceDetailArgs(ctx, id)
	if e != nil {
		return DetailResult{}, e
	}
	out := DetailResult{Job: job, Stage: job.Stage, Progress: job.Progress, ETASeconds: job.ETASecs, Speed: job.Speed, LogTail: lines}
	for _, sqlcRow := range rows {
		var ev Event
		var jid, aid, an *string
		var b, af []byte
		var ak string
		if e := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&ev.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&jid, sqlcRow.JobID); err != nil {
				return err
			}
			if err := sqlcAssign(&ev.At, sqlcRow.At); err != nil {
				return err
			}
			if err := sqlcAssign(&ev.Kind, sqlcRow.Kind); err != nil {
				return err
			}
			if err := sqlcAssign(&ev.Detail, sqlcRow.Detail); err != nil {
				return err
			}
			if err := sqlcAssign(&b, sqlcRow.BeforeValue); err != nil {
				return err
			}
			if err := sqlcAssign(&af, sqlcRow.AfterValue); err != nil {
				return err
			}
			if err := sqlcAssign(&ak, sqlcRow.AuthorKind); err != nil {
				return err
			}
			if err := sqlcAssign(&aid, sqlcRow.AuthorID); err != nil {
				return err
			}
			if err := sqlcAssign(&an, sqlcRow.AuthorName); err != nil {
				return err
			}
			return nil
		}(); e != nil {
			return out, e
		}
		ev.JobID = jid
		ev.Author = Author{Kind: ak}
		if aid != nil {
			ev.Author.ID = *aid
		}
		if an != nil {
			ev.Author.Name = *an
		}
		if len(b) > 0 {
			_ = json.Unmarshal(b, &ev.Before)
		}
		if len(af) > 0 {
			_ = json.Unmarshal(af, &ev.After)
		}
		out.Timeline = append(out.Timeline, ev)
	}
	out.PosterURL = "/api/stitch/" + id + "/poster"
	out.AssetURL = "/api/stitch/" + id + "/download"
	return out, e
}

func (s *Service) mutate(ctx context.Context, a Actor, ids []string, validate func(pgx.Tx, string) error, apply func(pgx.Tx, string) (int64, error), dry bool) (MutationResult, error) {
	if len(ids) == 0 {
		return MutationResult{}, ErrInvalid
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return MutationResult{}, e
	}
	defer tx.Rollback(ctx)
	seen := map[string]bool{}
	forbidden := []string{}
	forbiddenSet := map[string]bool{}
	addForbidden := func(id string) {
		if !forbiddenSet[id] {
			forbiddenSet[id] = true
			forbidden = append(forbidden, id)
		}
	}
	for _, id := range ids {
		if seen[id] {
			return MutationResult{}, ErrInvalid
		}
		seen[id] = true
		accessErr := s.allowed(ctx, a, id)
		var owner string
		if e := func() error {
			v, err := sqlcQueries(tx).ServiceMutateArgs(ctx, id)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&owner, v); err != nil {
				return err
			}
			return nil
		}(); e != nil {
			return MutationResult{}, ErrNotFound
		}
		if accessErr != nil {
			if errors.Is(accessErr, ErrForbidden) {
				addForbidden(id)
			} else {
				return MutationResult{}, accessErr
			}
		}
		if a.Kind == "bot" && !a.Admin && owner != a.UserID {
			addForbidden(id)
		}
	}
	if len(forbidden) > 0 {
		return MutationResult{}, &ForbiddenIDsError{IDs: forbidden}
	}
	if validate != nil {
		for _, id := range ids {
			if e := validate(tx, id); e != nil {
				return MutationResult{}, e
			}
		}
	}
	if dry {
		return MutationResult{Status: "dry_run", Updated: len(ids), IDs: ids}, nil
	}
	res := MutationResult{Status: "ok", IDs: []string{}}
	for _, id := range ids {
		n, er := apply(tx, id)
		if er != nil {
			return MutationResult{}, er
		}
		if n > 0 {
			res.Updated += int(n)
			res.IDs = append(res.IDs, id)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return MutationResult{}, e
	}
	return res, nil
}

// SetPriority updates every selected render kind atomically.
func (s *Service) SetPriority(ctx context.Context, a Actor, r PriorityRequest) (MutationResult, error) {
	pri := 0
	if r.Priority != nil {
		pri = *r.Priority
	} else {
		switch r.Tier {
		case "high":
			pri = 10
		case "normal":
			pri = 100
		case "low":
			pri = 500
		default:
			return MutationResult{}, ErrInvalid
		}
	}
	if pri < 0 || pri > 1000 {
		return MutationResult{}, ErrInvalid
	}
	var lastEvent int64
	res, err := s.mutate(ctx, a, r.IDs, nil, func(tx pgx.Tx, id string) (int64, error) {
		var before int
		if err := tx.QueryRow(ctx, "SELECT priority FROM stitch_jobs WHERE id=$1::uuid FOR UPDATE", id).Scan(&before); err != nil {
			return 0, err
		}
		tag, e := tx.Exec(ctx, "UPDATE stitch_jobs SET priority=$1,updated_at=now() WHERE id=$2::uuid", pri, id)
		if e != nil {
			return 0, e
		}
		if tag.RowsAffected() > 0 {
			lastEvent, e = s.event(ctx, tx, a, id, "priority", "priority updated", before, pri)
		}
		return tag.RowsAffected(), e
	}, r.DryRun)
	res.EventID = lastEvent
	return res, err
}

// Cancel marks selected queued or processing jobs cancelled.
func (s *Service) Cancel(ctx context.Context, a Actor, r IDsRequest) (MutationResult, error) {
	deadline := time.Now().Add(5 * time.Second)
	processing := map[string]bool{}
	eligible := map[string]bool{}
	out, err := s.mutate(ctx, a, r.IDs, func(tx pgx.Tx, id string) error {
		var st string
		if err := tx.QueryRow(ctx, "SELECT status::text FROM stitch_jobs WHERE id=$1", id).Scan(&st); err != nil {
			return err
		}
		processing[id] = st == "processing"
		eligible[id] = st == "queued" || st == "processing"
		return nil
	}, func(tx pgx.Tx, id string) (int64, error) {
		var st string
		if e := tx.QueryRow(ctx, "SELECT status::text FROM stitch_jobs WHERE id=$1 FOR UPDATE", id).Scan(&st); e != nil {
			return 0, e
		}
		if st != "queued" && st != "processing" {
			return 0, nil
		}
		tag, e := sqlcQueries(tx).ServiceCancelArgs(ctx, id)
		if e != nil {
			return 0, e
		}
		if tag > 0 {
			_, e = s.event(ctx, tx, a, id, "cancelled", "cancel requested", nil, nil)
		}
		return tag, e
	}, r.DryRun)
	if err != nil {
		return out, err
	}
	out.Cancelled = out.Updated
	if r.DryRun {
		out.IDs = out.IDs[:0]
		out.Updated = 0
		for _, id := range r.IDs {
			if eligible[id] {
				out.IDs = append(out.IDs, id)
				out.Updated++
			}
		}
		out.Cancelled = out.Updated
		return out, nil
	}
	for id, wasProcessing := range processing {
		if !wasProcessing {
			continue
		}
		for {
			var status string
			var pid *int32
			var locked *time.Time
			e := s.pool.QueryRow(ctx, "SELECT status::text,pid,locked_at FROM stitch_jobs WHERE id=$1", id).Scan(&status, &pid, &locked)
			if e != nil {
				return out, e
			}
			if status != "cancelled" {
				break
			}
			if pid == nil && locked == nil {
				out.Killed = append(out.Killed, id)
				break
			}
			if time.Now().After(deadline) {
				break
			}
			select {
			case <-ctx.Done():
				return out, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return out, nil
}

// Retry requeues failed or cancelled jobs without deleting their records.
func (s *Service) Retry(ctx context.Context, a Actor, r IDsRequest) (MutationResult, error) {
	return s.retryFailed(ctx, a, r)
}

func (s *Service) retryFailed(ctx context.Context, a Actor, r IDsRequest) (MutationResult, error) {
	releaseQueued := make(map[string]bool)
	out, e := s.mutate(ctx, a, r.IDs, func(tx pgx.Tx, id string) error {
		job, err := db.New(tx).LockExportRetryJob(ctx, id)
		if err != nil {
			return err
		}
		if job.Pid != nil || job.LockedAt.Valid {
			return ErrInvalid
		}
		needs, err := jobNeedsAttention(ctx, tx, id)
		if err != nil {
			return err
		}
		// A prior failure can block an already queued export of this revision.
		// Reopen the shared budget in place instead of creating a second render.
		if job.Status == "queued" && job.QueuedExport && needs {
			releaseQueued[id] = true
		} else if job.Status != "error" && job.Status != "cancelled" {
			return ErrInvalid
		}
		return attentionDecision(r.Reason, needs)
	}, func(tx pgx.Tx, id string) (int64, error) {
		needs, err := jobNeedsAttention(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		if needs {
			if err = attentionDecision(r.Reason, true); err != nil {
				return 0, err
			}
			if err = clearExportAttention(ctx, tx, id, strings.TrimSpace(r.Reason)); err != nil {
				return 0, err
			}
		}
		if releaseQueued[id] {
			if !needs {
				return 0, ErrInvalid
			}
			_, e := s.event(ctx, tx, a, id, "retried", "queued export released", nil, nil)
			return 1, e
		}
		tag, e := sqlcQueries(tx).ServiceRetryArgs(ctx, id)
		if e != nil {
			return 0, e
		}
		if tag > 0 {
			_, e = s.event(ctx, tx, a, id, "retried", "job requeued", nil, nil)
		}
		return tag, e
	}, r.DryRun)
	if e == nil {
		out.Requeued = out.Updated
		if !r.DryRun && out.Requeued > 0 {
			out.Positions, e = s.positionsForIDs(ctx, out.IDs)
		}
	}
	return out, e
}

func (s *Service) positionsForIDs(ctx context.Context, ids []string) ([]PositionEntry, error) {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	rows, err := s.pool.Query(ctx, `SELECT id::text,priority,queue_pos FROM stitch_jobs WHERE status='queued' ORDER BY priority,queue_pos NULLS LAST,CASE WHEN COALESCE(render_kind,'export')='export' THEN 0 ELSE 1 END,CASE WHEN is_short THEN 0 ELSE 1 END,created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := make([]PositionEntry, 0, len(ids))
	for position := 1; rows.Next(); position++ {
		var entry PositionEntry
		if err := rows.Scan(&entry.ID, &entry.Priority, &entry.QueuePos); err != nil {
			return nil, err
		}
		if wanted[entry.ID] {
			entry.Position = position
			entries = append(entries, entry)
			delete(wanted, entry.ID)
		}
	}
	return entries, rows.Err()
}

// SetWorker updates shared pause and concurrency controls.
func (s *Service) SetWorker(ctx context.Context, a Actor, r WorkerRequest) (MutationResult, error) {
	if !a.Admin && a.Kind == "bot" {
		return MutationResult{}, ErrForbidden
	}
	if r.Concurrency != nil && (*r.Concurrency < 0 || *r.Concurrency > 32) || r.Step != nil && (*r.Step != 1 && *r.Step != -1) {
		return MutationResult{}, ErrInvalid
	}
	if r.MemoryLimitBytes != nil && *r.MemoryLimitBytes < 0 {
		return MutationResult{}, ErrInvalid
	}
	if r.DryRun {
		out := MutationResult{Status: "dry_run"}
		var paused bool
		var concurrency int
		var memory int64
		if err := s.pool.QueryRow(ctx, "SELECT paused,concurrency,memory_limit_bytes FROM export_queue_control WHERE id=true").Scan(&paused, &concurrency, &memory); err != nil {
			return MutationResult{}, err
		}
		if r.Paused != nil {
			paused = *r.Paused
		}
		if r.Concurrency != nil {
			concurrency = *r.Concurrency
		} else if r.Step != nil {
			concurrency = stepConcurrency(concurrency, *r.Step)
		}
		if r.MemoryLimitBytes != nil {
			memory = *r.MemoryLimitBytes
		}
		out.Paused = &paused
		out.Concurrency = &concurrency
		out.MemoryLimitBytes = &memory
		return out, nil
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return MutationResult{}, e
	}
	defer tx.Rollback(ctx)
	res := MutationResult{Status: "ok"}
	var lastEvent int64
	if r.Paused != nil {
		var before bool
		if e = tx.QueryRow(ctx, "SELECT paused FROM export_queue_control WHERE id=true FOR UPDATE").Scan(&before); e != nil {
			return res, e
		}
		if _, e = tx.Exec(ctx, "UPDATE export_queue_control SET paused=$1,updated_at=now() WHERE id=true", *r.Paused); e != nil {
			return res, e
		}
		res.Paused = r.Paused
		lastEvent, e = s.event(ctx, tx, a, "", "worker", fmt.Sprintf("paused=%t", *r.Paused), before, *r.Paused)
		if e != nil {
			return res, e
		}
	}
	if r.Concurrency != nil || r.Step != nil {
		var before int
		if e = tx.QueryRow(ctx, "SELECT concurrency FROM export_queue_control WHERE id=true FOR UPDATE").Scan(&before); e != nil {
			return res, e
		}
		next := before
		if r.Concurrency != nil {
			next = *r.Concurrency
		} else {
			next = stepConcurrency(before, *r.Step)
		}
		if next < 0 || next > 32 {
			return res, ErrInvalid
		}
		if _, e = tx.Exec(ctx, "UPDATE export_queue_control SET concurrency=$1,updated_at=now() WHERE id=true", next); e != nil {
			return res, e
		}
		res.Concurrency = &next
		lastEvent, e = s.event(ctx, tx, a, "", "concurrency", "worker concurrency updated", before, next)
		if e != nil {
			return res, e
		}
	}
	if r.MemoryLimitBytes != nil {
		var before int64
		if e = tx.QueryRow(ctx, "SELECT memory_limit_bytes FROM export_queue_control WHERE id=true FOR UPDATE").Scan(&before); e != nil {
			return res, e
		}
		if _, e = tx.Exec(ctx, "UPDATE export_queue_control SET memory_limit_bytes=$1,updated_at=now() WHERE id=true", *r.MemoryLimitBytes); e != nil {
			return res, e
		}
		lastEvent, e = s.event(ctx, tx, a, "", "memory_limit", "worker memory limit updated", before, *r.MemoryLimitBytes)
		if e != nil {
			return res, e
		}
	}
	res.EventID = lastEvent
	if e = tx.Commit(ctx); e != nil {
		return res, e
	}
	// Idle stitch workers only notice a higher limit on their poll unless woken.
	if _, nerr := s.pool.Exec(ctx, "SELECT pg_notify('stitch_jobs', 'export_queue')"); nerr != nil {
		slog.Warn("export queue notify failed", "error", nerr)
	}
	return res, nil
}

func stepConcurrency(current, step int) int {
	next := current + step
	if next < 1 {
		return 1
	}
	if next > 8 {
		return 8
	}
	return next
}

// Reorder moves queued jobs while preserving claim order and every untouched row's relative order.
func (s *Service) Reorder(ctx context.Context, a Actor, r ReorderRequest) (MutationResult, error) {
	ids := append([]string(nil), r.IDs...)
	if r.ID != "" {
		if len(ids) != 0 {
			return MutationResult{}, ErrInvalid
		}
		ids = []string{r.ID}
	}
	if len(ids) == 0 || (r.BeforeID != "" && r.AfterID != "") || (r.ToTop && r.ToBottom) || ((r.BeforeID != "" || r.AfterID != "") && (r.ToTop || r.ToBottom)) {
		return MutationResult{}, ErrInvalid
	}
	selected := map[string]bool{}
	for _, id := range ids {
		if id == "" || selected[id] {
			return MutationResult{}, ErrInvalid
		}
		selected[id] = true
	}
	anchor := r.BeforeID
	if anchor == "" {
		anchor = r.AfterID
	}
	if selected[anchor] && anchor != "" {
		return MutationResult{}, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	defer tx.Rollback(ctx)
	// This row lock serializes service reorder operations. The worker claim query also takes a share lock here.
	var controlExists bool
	if err = func() error {
		v, err := sqlcQueries(tx).ServiceReorder(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&controlExists, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return MutationResult{}, err
	}
	type qr struct {
		id       string
		priority int
		pos      *float64
		kind     string
		short    bool
		created  time.Time
	}
	rows, err := sqlcQueries(tx).ServiceReorder2(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	queue := []qr{}
	byID := map[string]qr{}
	for _, sqlcRow := range rows {
		var x qr
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&x.id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&x.priority, sqlcRow.Priority); err != nil {
				return err
			}
			if err := sqlcAssign(&x.pos, sqlcRow.QueuePos); err != nil {
				return err
			}
			if err := sqlcAssign(&x.kind, sqlcRow.RenderKind); err != nil {
				return err
			}
			if err := sqlcAssign(&x.short, sqlcRow.IsShort); err != nil {
				return err
			}
			if err := sqlcAssign(&x.created, sqlcRow.CreatedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return MutationResult{}, err
		}
		queue = append(queue, x)
		byID[x.id] = x
	}
	if err != nil {
		return MutationResult{}, err
	}
	forbidden := []string{}
	forbiddenSet := map[string]bool{}
	addForbidden := func(id string) {
		if !forbiddenSet[id] {
			forbiddenSet[id] = true
			forbidden = append(forbidden, id)
		}
	}
	for _, id := range ids {
		x, ok := byID[id]
		if !ok {
			return MutationResult{}, ErrInvalid
		}
		accessErr := s.allowed(ctx, a, id)
		if accessErr != nil && !errors.Is(accessErr, ErrForbidden) {
			return MutationResult{}, accessErr
		}
		if a.Kind == "bot" && !a.Admin {
			var owner string
			if e := func() error {
				v, err := sqlcQueries(tx).ServiceReorder3Args(ctx, id)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&owner, v); err != nil {
					return err
				}
				return nil
			}(); e != nil || owner != a.UserID {
				addForbidden(id)
			}
		}
		if errors.Is(accessErr, ErrForbidden) {
			addForbidden(id)
		}
		_ = x
	}
	if len(forbidden) > 0 {
		return MutationResult{}, &ForbiddenIDsError{IDs: forbidden}
	}
	if anchor != "" {
		if _, ok := byID[anchor]; !ok {
			return MutationResult{}, ErrInvalid
		}
		if err = s.canRead(ctx, a, anchor); err != nil {
			return MutationResult{}, err
		}
	}
	// Explicit moves preserve the visible order of the selected run; IDs-only keeps caller order.
	if anchor != "" || r.ToTop || r.ToBottom {
		order := map[string]int{}
		for i, x := range queue {
			order[x.id] = i
		}
		sort.SliceStable(ids, func(i, j int) bool { return order[ids[i]] < order[ids[j]] })
	}
	pri := 0
	insert := 0
	if r.ToTop || r.ToBottom {
		edge := -1
		if r.ToTop {
			edge = 0
		} else {
			edge = len(queue) - 1
		}
		for edge >= 0 && edge < len(queue) && selected[queue[edge].id] {
			if r.ToTop {
				edge++
			} else {
				edge--
			}
		}
		if edge < 0 || edge >= len(queue) {
			pri = byID[ids[0]].priority
		} else {
			pri = queue[edge].priority
		}
		if r.ToTop {
			insert = 0
		} else {
			insert = int(^uint(0) >> 1)
		}
	} else if anchor != "" {
		pri = byID[anchor].priority
	} else {
		pri = byID[ids[0]].priority
		for _, id := range ids {
			if byID[id].priority != pri {
				return MutationResult{}, ErrInvalid
			}
		}
	}
	bucket := []qr{}
	for _, x := range queue {
		if x.priority == pri && !selected[x.id] {
			bucket = append(bucket, x)
		}
	}
	if r.ToTop {
		insert = 0
	} else if r.ToBottom {
		insert = len(bucket)
	} else if anchor != "" {
		for i, x := range bucket {
			if x.id == anchor {
				insert = i
				if r.AfterID != "" {
					insert++
				}
				break
			}
		}
	} else { // restore run to the same gap in its bucket
		first := len(queue)
		for i, x := range queue {
			if selected[x.id] && x.priority == pri && i < first {
				first = i
			}
		}
		for i, x := range queue {
			if i < first && x.priority == pri && !selected[x.id] {
				insert++
			}
		}
	}
	if insert < 0 || insert > len(bucket) {
		return MutationResult{}, ErrInvalid
	}
	var normBefore []float64
	needsNorm := false
	for _, x := range bucket {
		if x.pos == nil {
			needsNorm = true
		}
	}
	// Rebalance only the destination priority bucket when no usable fractional gap exists.
	assign := func() ([]float64, bool) {
		left, right := float64(0), float64(0)
		hasLeft, hasRight := false, false
		if insert > 0 && bucket[insert-1].pos != nil {
			left = *bucket[insert-1].pos
			hasLeft = true
		}
		if insert < len(bucket) && bucket[insert].pos != nil {
			right = *bucket[insert].pos
			hasRight = true
		}
		if !hasLeft && !hasRight {
			return nil, false
		}
		if !hasLeft {
			right = *bucket[0].pos
			v := make([]float64, len(ids))
			for i := range v {
				v[i] = right - float64(len(ids)-i)
				if math.IsInf(v[i], 0) || math.IsNaN(v[i]) || !(v[i] < right) || (i > 0 && v[i] <= v[i-1]) {
					return nil, false
				}
			}
			return v, true
		}
		if !hasRight {
			v := make([]float64, len(ids))
			for i := range v {
				v[i] = left + float64(i+1)
				if math.IsInf(v[i], 0) || math.IsNaN(v[i]) || !(v[i] > left) || (i > 0 && v[i] <= v[i-1]) {
					return nil, false
				}
			}
			return v, true
		}
		gap := right - left
		if gap <= 0 {
			return nil, false
		}
		v := make([]float64, len(ids))
		for i := range v {
			v[i] = left + gap*float64(i+1)/float64(len(ids)+1)
			if !(v[i] > left && v[i] < right) || (i > 0 && v[i] <= v[i-1]) {
				return nil, false
			}
		}
		return v, true
	}
	positions, ok := assign()
	rebalanced := needsNorm || (!ok && len(bucket) > 0)
	if rebalanced {
		normBefore = make([]float64, len(bucket))
		for i := range bucket {
			normBefore[i] = float64(i)
		}
		for i, x := range bucket {
			if err = sqlcQueries(tx).ServiceReorder4Args(ctx, float64(i), x.id); err != nil {
				return MutationResult{}, err
			}
			bucket[i].pos = &normBefore[i]
		}
		positions, ok = assign()
		if !ok {
			return MutationResult{}, ErrInvalid
		}
	}
	if !ok && len(bucket) == 0 {
		positions = make([]float64, len(ids))
		for i := range positions {
			positions[i] = float64(insert + i)
			if math.IsInf(positions[i], 0) || math.IsNaN(positions[i]) || (i > 0 && positions[i] <= positions[i-1]) {
				return MutationResult{}, ErrInvalid
			}
		}
	}
	firstPos := positions[0]
	if r.DryRun {
		return MutationResult{Status: "dry_run", Updated: len(ids), IDs: ids, Priority: pri, QueuePos: &firstPos, Position: insert + 1}, nil
	}
	// Capture source effective positions before mutation so undo remains exact after a first-time rebalance.
	original := map[string]map[string]any{}
	undoPos := map[string]float64{}
	if rebalanced {
		gap := map[string]int{}
		survivors := 0
		for _, q := range queue {
			if q.priority != pri {
				continue
			}
			if selected[q.id] {
				gap[q.id] = survivors
			} else {
				survivors++
			}
		}
		for _, id := range ids {
			x := byID[id]
			if x.priority != pri {
				continue
			}
			g := gap[id]
			ordinal, groupSize := 0, 0
			for _, q := range queue {
				if q.priority == pri && selected[q.id] && gap[q.id] == g {
					if q.id == id {
						ordinal = groupSize
					}
					groupSize++
				}
			}
			var v float64
			if g == 0 {
				v = float64(ordinal - groupSize)
			} else if g == survivors {
				v = float64(survivors + ordinal)
			} else {
				v = float64(g-1) + float64(ordinal+1)/float64(groupSize+1)
			}
			undoPos[id] = v
		}
	}
	for _, id := range ids {
		x := byID[id]
		beforePos := x.pos
		if x.priority == pri && rebalanced {
			v := undoPos[id]
			beforePos = &v
		}
		original[id] = map[string]any{"priority": x.priority, "queue_pos": x.pos, "effective_queue_pos": beforePos}
	}
	for i, id := range ids {
		newPos := positions[i]
		if err = sqlcQueries(tx).ServiceReorder5Args(ctx, pri, newPos, id); err != nil {
			return MutationResult{}, err
		}
		ev, err := s.event(ctx, tx, a, id, "reorder", "queue position changed", original[id], map[string]any{"priority": pri, "queue_pos": newPos})
		if err != nil {
			return MutationResult{}, err
		}
		_ = ev
	}
	var eventID int64
	if err = func() error {
		v, err := sqlcQueries(tx).ServiceReorder6(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&eventID, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return MutationResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return MutationResult{}, err
	}
	return MutationResult{Status: "ok", Updated: len(ids), IDs: ids, Priority: pri, QueuePos: &firstPos, Position: insert + 1, EventID: eventID}, nil
}

// RecentEvents returns recent actions visible to the actor.
func (s *Service) RecentEvents(ctx context.Context, actor Actor, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	rows, err := sqlcQueries(s.pool).ServiceRecentEventsArgs(ctx, (actor.Admin && s.authorize == nil) || s.authorize != nil, actor.UserID, limit)
	if err != nil {
		return nil, err
	}
	out := []Event{}
	for _, sqlcRow := range rows {
		var ev Event
		var jid, aid, an *string
		var b, af []byte
		var ak string
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&ev.ID, sqlcRow.ID); err != nil {
				return err
			}
			var jobText string
			if err := sqlcAssign(&jobText, sqlcRow.JobID); err != nil {
				return err
			}
			jid = eventJobID(jobText)
			if err := sqlcAssign(&ev.At, sqlcRow.At); err != nil {
				return err
			}
			if err := sqlcAssign(&ev.Kind, sqlcRow.Kind); err != nil {
				return err
			}
			if err := sqlcAssign(&ev.Detail, sqlcRow.Detail); err != nil {
				return err
			}
			if err := sqlcAssign(&b, sqlcRow.BeforeValue); err != nil {
				return err
			}
			if err := sqlcAssign(&af, sqlcRow.AfterValue); err != nil {
				return err
			}
			if err := sqlcAssign(&ak, sqlcRow.AuthorKind); err != nil {
				return err
			}
			if err := sqlcAssign(&aid, sqlcRow.AuthorID); err != nil {
				return err
			}
			if err := sqlcAssign(&an, sqlcRow.AuthorName); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		if jid != nil && s.authorize != nil {
			ok, e := s.authorize(ctx, actor, *jid)
			if e != nil {
				return nil, e
			}
			if !ok {
				continue
			}
		}
		ev.JobID = jid
		ev.Author = Author{Kind: ak}
		if aid != nil {
			ev.Author.ID = *aid
		}
		if an != nil {
			ev.Author.Name = *an
		}
		if len(b) > 0 {
			_ = json.Unmarshal(b, &ev.Before)
		}
		if len(af) > 0 {
			_ = json.Unmarshal(af, &ev.After)
		}
		out = append(out, ev)
	}
	return out, err
}

// Undo reverts a recent priority, reorder, or pause action created by this service.
func (s *Service) Undo(ctx context.Context, actor Actor, eventID int64) (MutationResult, error) {
	if actor.Kind == "bot" {
		return MutationResult{}, ErrForbidden
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = sqlcQueries(tx).ServiceUndo(ctx); err != nil {
		return MutationResult{}, err
	}
	queueLocks, lockErr := sqlcQueries(tx).ServiceUndo2(ctx)
	if lockErr != nil {
		return MutationResult{}, lockErr
	}
	for _, sqlcRow := range queueLocks {
		var ignored string
		if lockErr = sqlcAssign(&ignored, sqlcRow); lockErr != nil {
			return MutationResult{}, lockErr
		}
	}
	if lockErr != nil {
		return MutationResult{}, lockErr
	}
	var jobID *string
	var kind string
	var before, after []byte
	var at time.Time
	var operationID string
	if err = tx.QueryRow(ctx, "SELECT job_id::text,kind,before_value,after_value,at,operation_id FROM stitch_job_events WHERE id=$1 FOR UPDATE", eventID).Scan(&jobID, &kind, &before, &after, &at, &operationID); err != nil {
		return MutationResult{}, err
	}
	var alreadyUndone bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM stitch_job_events WHERE undo_of_event_id=$1)", eventID).Scan(&alreadyUndone); err != nil {
		return MutationResult{}, err
	}
	if alreadyUndone {
		return MutationResult{}, ErrInvalid
	}
	if time.Since(at) > 10*time.Second {
		return MutationResult{}, ErrInvalid
	}
	var id = ""
	if jobID != nil {
		id = *jobID
		if err = s.allowed(ctx, actor, id); err != nil {
			return MutationResult{}, err
		}
	}
	if kind == "priority" || kind == "reorder" {
		groupRows, qerr := sqlcQueries(tx).ServiceUndo3Args(ctx, operationID, kind)
		if qerr != nil {
			return MutationResult{}, qerr
		}
		type item struct {
			id            string
			before, after []byte
		}
		items := []item{}
		for _, sqlcRow := range groupRows {
			var it item
			var jid *string
			if qerr = func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&jid, sqlcRow.JobID); err != nil {
					return err
				}
				if err := sqlcAssign(&it.before, sqlcRow.BeforeValue); err != nil {
					return err
				}
				if err := sqlcAssign(&it.after, sqlcRow.AfterValue); err != nil {
					return err
				}
				return nil
			}(); qerr != nil {
				return MutationResult{}, qerr
			}
			if jid != nil {
				it.id = *jid
			}
			items = append(items, it)
		}
		if qerr != nil {
			return MutationResult{}, qerr
		}
		groupIDs := make([]string, 0, len(items))
		for _, it := range items {
			if it.id != "" {
				groupIDs = append(groupIDs, it.id)
			}
		}
		restoreSeen := map[string]bool{}
		if len(items) > 1 {
			ids := make([]string, 0, len(items))
			for _, it := range items {
				if it.id == "" {
					return MutationResult{}, ErrInvalid
				}
				if err = s.allowed(ctx, actor, it.id); err != nil {
					return MutationResult{}, err
				}
				if kind == "priority" {
					var old, want int
					var current int
					var status string
					if json.Unmarshal(it.before, &old) != nil || json.Unmarshal(it.after, &want) != nil {
						return MutationResult{}, ErrInvalid
					}
					if err = tx.QueryRow(ctx, "SELECT priority,status::text FROM stitch_jobs WHERE id=$1 FOR UPDATE", it.id).Scan(&current, &status); err != nil {
						return MutationResult{}, err
					}
					if current != want || status != "queued" {
						return MutationResult{}, ErrInvalid
					}
					if _, err = tx.Exec(ctx, "UPDATE stitch_jobs SET priority=$1 WHERE id=$2", old, it.id); err != nil {
						return MutationResult{}, err
					}
				} else {
					var old, want struct {
						Priority          int      `json:"priority"`
						QueuePos          *float64 `json:"queue_pos"`
						EffectiveQueuePos *float64 `json:"effective_queue_pos"`
					}
					var currentP int
					var currentQ *float64
					var status string
					if json.Unmarshal(it.before, &old) != nil || json.Unmarshal(it.after, &want) != nil {
						return MutationResult{}, ErrInvalid
					}
					if err = tx.QueryRow(ctx, "SELECT priority,queue_pos,status::text FROM stitch_jobs WHERE id=$1 FOR UPDATE", it.id).Scan(&currentP, &currentQ, &status); err != nil {
						return MutationResult{}, err
					}
					if currentQ == nil || want.QueuePos == nil || *currentQ != *want.QueuePos || currentP != want.Priority || status != "queued" {
						return MutationResult{}, ErrInvalid
					}
					restore := old.QueuePos
					if restore == nil && old.EffectiveQueuePos != nil {
						restore = old.EffectiveQueuePos
					}
					if restore != nil {
						key := fmt.Sprintf("%d:%0.17g", old.Priority, *restore)
						if restoreSeen[key] {
							return MutationResult{}, ErrInvalid
						}
						restoreSeen[key] = true
						if err = ensurePositionAvailable(ctx, tx, old.Priority, *restore, groupIDs); err != nil {
							return MutationResult{}, err
						}
					}
					if _, err = tx.Exec(ctx, "UPDATE stitch_jobs SET priority=$1,queue_pos=$2 WHERE id=$3", old.Priority, restore, it.id); err != nil {
						return MutationResult{}, err
					}
				}
				ids = append(ids, it.id)
			}
			eid, err := s.event(ctx, tx, actor, "", "undo", "bulk queue action undone", nil, map[string]any{"event_id": eventID})
			if err != nil {
				return MutationResult{}, err
			}
			if _, err = tx.Exec(ctx, "UPDATE stitch_job_events SET undo_of_event_id=$1 WHERE id=$2", eventID, eid); err != nil {
				return MutationResult{}, err
			}
			if err = tx.Commit(ctx); err != nil {
				return MutationResult{}, err
			}
			return MutationResult{Status: "ok", Updated: len(ids), IDs: ids, EventID: eid}, nil
		}
	}
	var prior any
	if len(before) > 0 {
		if err = json.Unmarshal(before, &prior); err != nil {
			return MutationResult{}, ErrInvalid
		}
	}
	switch kind {
	case "priority":
		var p int
		raw, _ := json.Marshal(prior)
		if err = json.Unmarshal(raw, &p); err != nil {
			return MutationResult{}, ErrInvalid
		}
		var current int
		var status string
		var expected int
		if err = tx.QueryRow(ctx, "SELECT priority,status::text FROM stitch_jobs WHERE id=$1 FOR UPDATE", id).Scan(&current, &status); err != nil {
			return MutationResult{}, err
		}
		if err = json.Unmarshal(after, &expected); err != nil || current != expected || status != "queued" {
			return MutationResult{}, ErrInvalid
		}
		if _, err = tx.Exec(ctx, "UPDATE stitch_jobs SET priority=$1 WHERE id=$2", p, id); err != nil {
			return MutationResult{}, err
		}
	case "reorder":
		var vals struct {
			Priority          int      `json:"priority"`
			QueuePos          *float64 `json:"queue_pos"`
			EffectiveQueuePos *float64 `json:"effective_queue_pos"`
		}
		raw, _ := json.Marshal(prior)
		if err = json.Unmarshal(raw, &vals); err != nil {
			return MutationResult{}, ErrInvalid
		}
		var curPriority int
		var curQueue *float64
		var status string
		if err = tx.QueryRow(ctx, "SELECT priority,queue_pos,status::text FROM stitch_jobs WHERE id=$1 FOR UPDATE", id).Scan(&curPriority, &curQueue, &status); err != nil {
			return MutationResult{}, err
		}
		var expected struct {
			Priority int      `json:"priority"`
			QueuePos *float64 `json:"queue_pos"`
		}
		if err = json.Unmarshal(after, &expected); err != nil || curPriority != expected.Priority || curQueue == nil || expected.QueuePos == nil || *curQueue != *expected.QueuePos || status != "queued" {
			return MutationResult{}, ErrInvalid
		}
		restore := vals.QueuePos
		if restore == nil && vals.EffectiveQueuePos != nil {
			restore = vals.EffectiveQueuePos
		}
		if restore != nil {
			if err = ensurePositionAvailable(ctx, tx, vals.Priority, *restore, []string{id}); err != nil {
				return MutationResult{}, err
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE stitch_jobs SET priority=$1,queue_pos=$2 WHERE id=$3", vals.Priority, restore, id); err != nil {
			return MutationResult{}, err
		}
	case "worker":
		var paused bool
		if err = json.Unmarshal(before, &paused); err != nil {
			return MutationResult{}, ErrInvalid
		}
		var current, expected bool
		if err = tx.QueryRow(ctx, "SELECT paused FROM export_queue_control WHERE id=true FOR UPDATE").Scan(&current); err != nil {
			return MutationResult{}, err
		}
		if err = json.Unmarshal(after, &expected); err != nil || current != expected {
			return MutationResult{}, ErrInvalid
		}
		if _, err = tx.Exec(ctx, "UPDATE export_queue_control SET paused=$1,updated_at=now() WHERE id=true", paused); err != nil {
			return MutationResult{}, err
		}
	default:
		return MutationResult{}, ErrInvalid
	}
	eid, err := s.event(ctx, tx, actor, id, "undo", "queue action undone", nil, map[string]any{"event_id": eventID})
	if err != nil {
		return MutationResult{}, err
	}
	if _, err = tx.Exec(ctx, "UPDATE stitch_job_events SET undo_of_event_id=$1 WHERE id=$2", eventID, eid); err != nil {
		return MutationResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return MutationResult{}, err
	}
	return MutationResult{Status: "ok", Updated: 1, IDs: []string{id}, EventID: eid}, nil
}

func ensurePositionAvailable(ctx context.Context, tx pgx.Tx, priority int, position float64, excludeIDs []string) error {
	var occupied bool
	if err := func() error {
		v, err := sqlcQueries(tx).ServiceEnsurePositionAvailableArgs(ctx, priority, position, excludeIDs)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&occupied, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return err
	}
	if occupied {
		return ErrInvalid
	}
	return nil
}
