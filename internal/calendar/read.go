package calendar

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/toolerr"
)

type projectMeta struct {
	kind, showID, showName, title, thumb, review, description, playlist, youtube string
	tags                                                                         []string
	duration                                                                     float64
}

func (s *Service) channelID(ctx context.Context, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id != "" {
		return id, nil
	}
	ch, err := s.DefaultChannel(ctx)
	if err != nil {
		return "", err
	}
	return ch.ID, nil
}

func (s *Service) projectMeta(ctx context.Context, projectID string) (projectMeta, error) {
	var m projectMeta
	var doc, segs []byte
	err := s.row(ctx, `
		SELECT COALESCE(p.title,''),
			CASE
				WHEN COALESCE(p.review_status,'') = 'upload' AND p.revision IS DISTINCT FROM p.upload_ready_revision THEN ''
				ELSE COALESCE(p.review_status,'')
			END,
			COALESCE(p.description,''),
			COALESCE(p.youtube_playlist,''), COALESCE(p.youtube_video_id,''), COALESCE(p.tags, '{}'),
			COALESCE(p.document, '{}'::jsonb), COALESCE(p.segments, '[]'::jsonb),
			COALESCE((SELECT t.id::text FROM stitch_thumbnails t
				WHERE t.project_id = p.id AND t.status = 'rendered'
				ORDER BY t.updated_at DESC LIMIT 1), '')
		FROM stitch_projects p WHERE p.id = $1::uuid`, projectID).Scan(
		&m.title, &m.review, &m.description, &m.playlist, &m.youtube, &m.tags, &doc, &segs, &m.thumb)
	if err != nil {
		return m, err
	}
	if m.thumb != "" {
		m.thumb = "/stitch/thumbnails/" + m.thumb + "/preview.jpg"
	}
	m.kind = projectKind(doc)
	spans := collectSpans(doc, segs)
	m.duration = spanSeconds(spans)
	shows, err := s.primaryShows(ctx, []string{projectID})
	if err != nil {
		return m, err
	}
	if label, ok := shows[strings.ToLower(projectID)]; ok {
		m.showID, m.showName = label.id, label.name
	}
	return m, nil
}

func projectKind(doc []byte) string {
	var dimensions struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	}
	_ = json.Unmarshal(doc, &dimensions)
	if dimensions.Width > 0 && dimensions.Height > dimensions.Width {
		return "short"
	}
	return "long"
}

// GetCalendar returns items, air windows, open slots, locks, and occurrences.
func (s *Service) GetCalendar(ctx context.Context, channelID string, from, to time.Time, kinds, statuses []string) (View, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return View{}, err
	}
	if err = s.syncPosted(ctx, channelID); err != nil {
		return View{}, err
	}
	if err = s.Materialize(ctx, channelID, time.Now()); err != nil {
		return View{}, err
	}
	items, err := s.loadItems(ctx, channelID, from, to, kinds, statuses)
	if err != nil {
		return View{}, err
	}
	air, err := s.airEvents(ctx, from, to)
	if err != nil {
		return View{}, err
	}
	locks, err := s.slotLocks(ctx, channelID, from, to)
	if err != nil {
		return View{}, err
	}
	occs, err := s.loadOccurrences(ctx, channelID, "", from, to, true)
	if err != nil {
		return View{}, err
	}
	slots, err := s.openSlotsForWindow(ctx, channelID, "", from, to, 200, "", locks, occs)
	if err != nil {
		return View{}, err
	}
	return View{Items: items, AirEvents: air, OpenSlots: slots, SlotLocks: locks, Occurrences: occs}, nil
}

func (s *Service) syncPosted(ctx context.Context, channelID string) error {
	// An automatic transfer can finish without the MCP calendar callback.
	// Only reconcile a receipt for this exact project, revision and slot.
	// A private upload without a schedule is not a calendar publication.
	if err := s.exec(ctx, `
		UPDATE calendar_items c
		SET youtube_video_id=u.youtube_video_id,
		    status=CASE WHEN u.privacy='public' THEN 'published' ELSE 'scheduled' END,
		    locked=true, updated_at=now(), version=c.version+1,
		    auto_publish_error='', auto_publish_retry_at=NULL
		FROM youtube_uploads u
		JOIN stitch_projects p ON p.id=u.project_id AND p.youtube_video_id=u.youtube_video_id
		JOIN stitch_jobs j ON j.id=u.export_id AND j.project_id=p.id AND j.project_revision=p.revision
		WHERE c.channel_id=$1 AND c.project_id=p.id AND c.status='planned'
		  AND COALESCE(c.youtube_video_id,'')='' AND COALESCE(u.youtube_video_id,'')<>''
		  AND u.export_kind='stitch' AND u.status='uploaded' AND u.deleted_at IS NULL
		  AND (u.scheduled_publish_at=c.publish_at OR
		       (u.privacy='public' AND u.scheduled_publish_at IS NULL AND c.publish_at<=u.uploaded_at))`, channelID); err != nil {
		return err
	}
	rows, err := s.query(ctx, `
		SELECT p.id::text, COALESCE(p.youtube_video_id, u.youtube_video_id, ''),
			COALESCE(u.scheduled_publish_at, u.uploaded_at, p.updated_at)
		FROM stitch_projects p
		LEFT JOIN LATERAL (
			SELECT youtube_video_id, scheduled_publish_at, uploaded_at
			FROM youtube_uploads
			WHERE project_id = p.id AND status = 'uploaded'
			ORDER BY uploaded_at DESC NULLS LAST LIMIT 1
		) u ON true
		WHERE (COALESCE(p.youtube_video_id,'') <> '' OR u.youtube_video_id IS NOT NULL)
		AND NOT EXISTS (
			SELECT 1 FROM calendar_items c WHERE c.project_id = p.id AND c.status <> 'failed'
		)
		LIMIT 500`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type posted struct {
		id, yt string
		when   time.Time
	}
	var batch []posted
	for rows.Next() {
		var row posted
		if err = rows.Scan(&row.id, &row.yt, &row.when); err != nil {
			return err
		}
		batch = append(batch, row)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(batch) == 0 {
		return nil
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, row := range batch {
		st := "published"
		if row.when.After(time.Now()) {
			st = "scheduled"
		}
		if err = s.upsertPosted(ctx, tx, channelID, row.id, row.yt, st, row.when); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ReadCalendarItems lists scheduled items without refreshing the calendar.
func (s *Service) ReadCalendarItems(ctx context.Context, channelID string, from, to time.Time) ([]Item, error) {
	return s.loadItems(ctx, channelID, from, to, nil, nil)
}

const automaticPublishIssueColumns = `
		CASE WHEN i.auto_publish_version = i.version AND COALESCE(i.youtube_video_id, '') = ''
		      AND EXISTS (
		          SELECT 1 FROM stitch_jobs j JOIN stitch_projects p ON p.id = j.project_id
		          WHERE j.id = i.auto_publish_export_id AND j.project_id = i.project_id
		            AND j.project_revision = p.revision AND j.status = 'ready'
		            AND j.superseded_at IS NULL AND j.file_deleted_at IS NULL
		            AND COALESCE(p.youtube_video_id, '') = ''
		      )
		     THEN i.auto_publish_error ELSE '' END,
		i.auto_publish_retry_at IS NULL`

func (s *Service) loadItems(ctx context.Context, channelID string, from, to time.Time, kinds, statuses []string) ([]Item, error) {
	rows, err := s.query(ctx, `
		SELECT i.id::text, COALESCE(i.project_id::text,''), i.kind, COALESCE(cr.name,''), COALESCE(i.show_id::text,''),
			i.title, i.thumbnail_url, COALESCE(i.youtube_video_id,''), i.status, i.publish_at,
			(COALESCE(i.youtube_video_id,'') <> '' OR i.status IN ('scheduled','published')),
			COALESCE(i.duplicate_of::text,''), i.human_locked, i.locked_by, i.lock_reason, i.last_moved_by,
			(i.human_pinned_publish_at IS NOT NULL), i.version::int,
			COALESCE((SELECT f.id::text FROM calendar_flags f WHERE f.calendar_item_id = i.id AND f.status IN ('open','claimed') ORDER BY f.created_at DESC LIMIT 1), ''),
			COALESCE((SELECT count(*)::int FROM calendar_feedback fb WHERE fb.target_type = 'item' AND fb.target_ref = i.id::text AND fb.status <> 'resolved'), 0), `+automaticPublishIssueColumns+`
		FROM calendar_items i
		LEFT JOIN creators cr ON cr.id = i.show_id
		WHERE i.channel_id = $1::uuid
		AND ($2::timestamptz IS NULL OR i.publish_at IS NULL OR i.publish_at >= $2)
		AND ($3::timestamptz IS NULL OR i.publish_at IS NULL OR i.publish_at < $3)
		AND (cardinality($4::text[]) = 0 OR i.kind = ANY($4))
		AND (cardinality($5::text[]) = 0 OR i.status = ANY($5))
		ORDER BY i.publish_at NULLS LAST, i.created_at`, channelID, nilTime(from), nilTime(to), textArr(kinds), textArr(statuses))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items, err := scanItems(rows)
	if err != nil {
		return nil, err
	}
	rows.Close()
	items, err = s.applyDuplicateMarks(ctx, items)
	if err != nil {
		return nil, err
	}
	s.attachParents(ctx, channelID, items)
	return items, nil
}

// applyDuplicateMarks stores a duplicate pointer only when more than half of
// the checked project is already inside one posted upload. A shorter share is
// returned on the item for display and is not written. When the overlap query
// fails, stored pointers are still corrected one project at a time.
func (s *Service) applyDuplicateMarks(ctx context.Context, items []Item) ([]Item, error) {
	ids := make([]string, 0, len(items))
	for i := range items {
		if items[i].ProjectID != "" {
			ids = append(ids, items[i].ProjectID)
		}
	}
	hits, err := s.FootageOverlaps(ctx, ids)
	if err != nil {
		return s.correctDuplicateMarks(ctx, items)
	}
	for i := range items {
		dup := ""
		if hit, ok := hits[strings.ToLower(items[i].ProjectID)]; ok {
			copied := hit
			items[i].FootageOverlap = &copied
			if hit.Blocks {
				dup = hit.ProjectID
			}
		}
		if dup == items[i].DuplicateOf || items[i].ID == "" {
			items[i].DuplicateOf = dup
			continue
		}
		if err = s.exec(ctx, `
			UPDATE calendar_items
			SET duplicate_of = NULLIF($2, '')::uuid
			WHERE id = $1::uuid
			AND duplicate_of IS DISTINCT FROM NULLIF($2, '')::uuid`, items[i].ID, dup); err != nil {
			return nil, err
		}
		items[i].DuplicateOf = dup
	}
	return items, nil
}

// correctDuplicateMarks replaces a stored duplicate pointer that no longer
// meets the source-overlap rule, including one left by the old per-video check.
func (s *Service) correctDuplicateMarks(ctx context.Context, items []Item) ([]Item, error) {
	for i := range items {
		if items[i].DuplicateOf == "" || items[i].ProjectID == "" {
			continue
		}
		dup, err := s.DuplicateOf(ctx, items[i].ProjectID)
		if err != nil {
			return nil, err
		}
		if dup == items[i].DuplicateOf {
			continue
		}
		if err = s.exec(ctx, `
			UPDATE calendar_items
			SET duplicate_of = NULLIF($2, '')::uuid
			WHERE id = $1::uuid
			AND duplicate_of IS DISTINCT FROM NULLIF($2, '')::uuid`, items[i].ID, dup); err != nil {
			return nil, err
		}
		items[i].DuplicateOf = dup
	}
	return items, nil
}

func scanItems(rows pgx.Rows) ([]Item, error) {
	out := []Item{}
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func scanItem(row pgx.Row) (Item, error) {
	var item Item
	var at *time.Time
	err := row.Scan(&item.ID, &item.ProjectID, &item.Kind, &item.Show, &item.ShowID, &item.Title, &item.ThumbnailURL,
		&item.YouTubeVideoID, &item.Status, &at, &item.Locked, &item.DuplicateOf, &item.HumanLocked, &item.LockedBy,
		&item.LockReason, &item.LastMovedBy, &item.HumanPinned, &item.Version, &item.OpenFlagID, &item.OpenFeedbackCount,
		&item.PublishError, &item.PublishBlocked)
	if err != nil {
		return Item{}, err
	}
	if at != nil {
		item.publishAt = *at
		item.PublishAt = stamp(*at)
	}
	item.PublishBlocked = item.PublishBlocked && item.PublishError != ""
	item.ThumbnailURL = previewThumb(item.ThumbnailURL)
	return item, nil
}

func previewThumb(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	rest := strings.TrimPrefix(raw, "/stitch/thumbnails/")
	if rest != raw && rest != "" && !strings.Contains(rest, "/") {
		return "/stitch/thumbnails/" + strings.TrimRight(rest, "/") + "/preview.jpg"
	}
	return raw
}

func (s *Service) itemByID(ctx context.Context, id string) (Item, error) {
	return scanItem(s.row(ctx, `
		SELECT i.id::text, COALESCE(i.project_id::text,''), i.kind, COALESCE(cr.name,''), COALESCE(i.show_id::text,''),
			i.title, i.thumbnail_url, COALESCE(i.youtube_video_id,''), i.status, i.publish_at,
			(COALESCE(i.youtube_video_id,'') <> '' OR i.status IN ('scheduled','published')),
			COALESCE(i.duplicate_of::text,''), i.human_locked, i.locked_by, i.lock_reason, i.last_moved_by,
			(i.human_pinned_publish_at IS NOT NULL), i.version::int,
			COALESCE((SELECT f.id::text FROM calendar_flags f WHERE f.calendar_item_id = i.id AND f.status IN ('open','claimed') ORDER BY f.created_at DESC LIMIT 1), ''),
			COALESCE((SELECT count(*)::int FROM calendar_feedback fb WHERE fb.target_type = 'item' AND fb.target_ref = i.id::text AND fb.status <> 'resolved'), 0), `+automaticPublishIssueColumns+`
		FROM calendar_items i LEFT JOIN creators cr ON cr.id = i.show_id
		WHERE i.id = $1::uuid`, id))
}

func (s *Service) itemByProject(ctx context.Context, projectID string) (Item, error) {
	return scanItem(s.row(ctx, `
		SELECT i.id::text, COALESCE(i.project_id::text,''), i.kind, COALESCE(cr.name,''), COALESCE(i.show_id::text,''),
			i.title, i.thumbnail_url, COALESCE(i.youtube_video_id,''), i.status, i.publish_at,
			(COALESCE(i.youtube_video_id,'') <> '' OR i.status IN ('scheduled','published')),
			COALESCE(i.duplicate_of::text,''), i.human_locked, i.locked_by, i.lock_reason, i.last_moved_by,
			(i.human_pinned_publish_at IS NOT NULL), i.version::int,
			COALESCE((SELECT f.id::text FROM calendar_flags f WHERE f.calendar_item_id = i.id AND f.status IN ('open','claimed') ORDER BY f.created_at DESC LIMIT 1), ''),
			COALESCE((SELECT count(*)::int FROM calendar_feedback fb WHERE fb.target_type = 'item' AND fb.target_ref = i.id::text AND fb.status <> 'resolved'), 0), `+automaticPublishIssueColumns+`
		FROM calendar_items i LEFT JOIN creators cr ON cr.id = i.show_id
		WHERE i.project_id = $1::uuid AND i.status <> 'failed'
		ORDER BY i.updated_at DESC LIMIT 1`, projectID))
}

func (s *Service) airEvents(ctx context.Context, from, to time.Time) ([]AirEvent, error) {
	rows, err := s.query(ctx, `
		SELECT c.name, r.days_of_week, r.start_time::text, r.end_earliest::text, r.end_latest::text
		FROM show_air_rules r JOIN creators c ON c.id = r.show_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type rule struct {
		show          string
		days          []int32
		start, lo, hi string
	}
	var rules []rule
	for rows.Next() {
		var r rule
		if err = rows.Scan(&r.show, &r.days, &r.start, &r.lo, &r.hi); err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if to.IsZero() {
		to = from.Add(14 * 24 * time.Hour)
	}
	loc := chicagoLoc()
	start := from.In(loc)
	end := to.In(loc)
	var out []AirEvent
	for day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc); day.Before(end); day = day.AddDate(0, 0, 1) {
		iso := int32(isoWeekday(day))
		for _, r := range rules {
			if !contains32(r.days, iso) {
				continue
			}
			begin := clockOn(day, r.start)
			if !begin.Before(end) || begin.Before(start) && begin.Add(24*time.Hour).Before(start) {
				continue
			}
			out = append(out, AirEvent{
				Show: r.show, Start: stamp(begin),
				EndEarliest: stamp(nextClock(day, r.lo, r.start)),
				EndLatest:   stamp(nextClock(day, r.hi, r.start)),
			})
		}
	}
	if out == nil {
		out = []AirEvent{}
	}
	return out, nil
}

func nextClock(day time.Time, hhmm, start string) time.Time {
	t := clockOn(day, hhmm)
	if !t.After(clockOn(day, start)) {
		t = t.Add(24 * time.Hour)
	}
	return t
}

func (s *Service) slotLocks(ctx context.Context, channelID string, from, to time.Time) ([]SlotLock, error) {
	rows, err := s.query(ctx, `
		SELECT id::text, channel_id::text, start_at, end_at, COALESCE(kind,''), reason, created_by
		FROM slot_locks
		WHERE channel_id = $1::uuid
		AND ($2::timestamptz IS NULL OR end_at > $2)
		AND ($3::timestamptz IS NULL OR start_at < $3)
		ORDER BY start_at`, channelID, nilTime(from), nilTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SlotLock{}
	for rows.Next() {
		var lock SlotLock
		if err = rows.Scan(&lock.ID, &lock.ChannelID, &lock.start, &lock.end, &lock.Kind, &lock.Reason, &lock.CreatedBy); err != nil {
			return nil, err
		}
		lock.Start, lock.End = stamp(lock.start), stamp(lock.end)
		out = append(out, lock)
	}
	return out, rows.Err()
}

// FindOpenSlots lists cadence times and open series occurrences.
func (s *Service) FindOpenSlots(ctx context.Context, channelID, kind string, from time.Time, count int, show string) ([]OpenSlot, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if count <= 0 {
		count = 10
	}
	if from.IsZero() {
		from = time.Now()
	}
	to := from.Add(14 * 24 * time.Hour)
	if err = s.Materialize(ctx, channelID, time.Now()); err != nil {
		return nil, err
	}
	return s.openSlots(ctx, channelID, kind, from, to, count, show)
}

func (s *Service) openSlots(ctx context.Context, channelID, kind string, from, to time.Time, count int, show string) ([]OpenSlot, error) {
	locks, err := s.slotLocks(ctx, channelID, from, to)
	if err != nil {
		return nil, err
	}
	occs, err := s.loadOccurrences(ctx, channelID, "", from, to, true)
	if err != nil {
		return nil, err
	}
	return s.openSlotsForWindow(ctx, channelID, kind, from, to, count, show, locks, occs)
}

func (s *Service) openSlotsForWindow(ctx context.Context, channelID, kind string, from, to time.Time, count int, show string, locks []SlotLock, occs []Occurrence) ([]OpenSlot, error) {
	rules, err := s.Cadence(ctx, channelID)
	if err != nil {
		return nil, err
	}
	taken, err := s.takenMinutes(ctx, channelID, from, to)
	if err != nil {
		return nil, err
	}
	clipDays, err := s.clipDays(ctx)
	if err != nil {
		return nil, err
	}
	var seriesAt []time.Time
	var out []OpenSlot
	for _, occ := range occs {
		if occ.State != "open" {
			continue
		}
		seriesAt = append(seriesAt, occ.scheduledAt)
		if kind != "" && kind != "series" && !s.occurrenceKind(ctx, occ.SeriesID, kind) {
			continue
		}
		if len(out) >= count {
			break
		}
		out = append(out, OpenSlot{
			Kind: "series", Start: occ.ScheduledAt, SeriesID: occ.SeriesID, OccurrenceID: occ.ID, at: occ.scheduledAt,
		})
	}
	for _, rule := range rules {
		if rule.Enabled != nil && !*rule.Enabled {
			continue
		}
		if kind != "" && rule.Kind != kind {
			continue
		}
		filter := map[string]any{}
		if rule.Kind == "short" && rule.IntervalMin > 0 {
			filter["window_start"] = rule.StartTime
			filter["window_end"] = rule.EndTime
			filter["interval_min"] = rule.IntervalMin
		}
		rr := "FREQ=DAILY"
		if len(rule.DaysOfWeek) > 0 {
			rr = "FREQ=WEEKLY;BYDAY=" + byDay(rule.DaysOfWeek)
		}
		if rule.Kind == "long" && len(rule.FixedTimes) > 0 {
			hours, mins := fixedParts(rule.FixedTimes)
			rr += ";BYHOUR=" + hours + ";BYMINUTE=" + mins
		}
		for _, at := range Expand(rr, filter, from, to) {
			if lockedAt(locks, at, rule.Kind) || minuteTaken(taken, at) {
				continue
			}
			slot := OpenSlot{Kind: rule.Kind, Start: stamp(at), at: at}
			if rule.Kind == "short" && containsInt(clipDays, isoWeekday(at)) {
				slot.PriorityHint = "kino_priority"
			}
			out = append(out, slot)
			if len(out) >= count {
				break
			}
		}
		if len(out) >= count {
			break
		}
	}
	out = SuppressCadence(out, seriesAt)
	if show != "" {
		out = s.filterShowSlots(ctx, out, show)
	}
	if len(out) > count {
		out = out[:count]
	}
	if out == nil {
		out = []OpenSlot{}
	}
	return out, nil
}

func (s *Service) occurrenceKind(ctx context.Context, seriesID, kind string) bool {
	var format string
	err := s.row(ctx, `SELECT format FROM series WHERE id=$1::uuid`, seriesID).Scan(&format)
	return err == nil && format == kind
}

func (s *Service) takenMinutes(ctx context.Context, channelID string, from, to time.Time) ([]time.Time, error) {
	rows, err := s.query(ctx, `
		SELECT publish_at FROM calendar_items
		WHERE channel_id=$1::uuid AND publish_at IS NOT NULL AND status <> 'failed'
		AND ($2::timestamptz IS NULL OR publish_at >= $2) AND ($3::timestamptz IS NULL OR publish_at < $3)`,
		channelID, nilTime(from), nilTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var t time.Time
		if err = rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) clipDays(ctx context.Context) ([]int, error) {
	rows, err := s.query(ctx, `SELECT clip_days FROM show_air_rules`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var days []int32
		if err = rows.Scan(&days); err != nil {
			return nil, err
		}
		for _, d := range days {
			out = append(out, int(d))
		}
	}
	return out, rows.Err()
}

func lockedAt(locks []SlotLock, at time.Time, kind string) bool {
	for _, lock := range locks {
		if lock.Kind != "" && lock.Kind != kind {
			continue
		}
		if !at.Before(lock.start) && at.Before(lock.end) {
			return true
		}
	}
	return false
}

func minuteTaken(taken []time.Time, at time.Time) bool {
	for _, t := range taken {
		if sameMinute(t, at) {
			return true
		}
	}
	return false
}

func (s *Service) filterShowSlots(ctx context.Context, slots []OpenSlot, show string) []OpenSlot {
	show = strings.ToLower(strings.TrimSpace(show))
	if show == "" {
		return slots
	}
	shows := map[string]string{}
	out := []OpenSlot{}
	for _, slot := range slots {
		if slot.Kind != "series" {
			out = append(out, slot)
			continue
		}
		name, ok := shows[slot.SeriesID]
		if !ok {
			name = strings.ToLower(s.seriesShow(ctx, slot.SeriesID))
			shows[slot.SeriesID] = name
		}
		if name != "" && (strings.Contains(name, show) || strings.Contains(show, name)) {
			out = append(out, slot)
		}
	}
	return out
}

func (s *Service) seriesShow(ctx context.Context, seriesID string) string {
	var raw []byte
	if err := s.row(ctx, `SELECT filter FROM series WHERE id = $1::uuid`, seriesID).Scan(&raw); err != nil {
		return ""
	}
	filter := map[string]any{}
	_ = json.Unmarshal(raw, &filter)
	return showName(filter)
}

// ListUnscheduled returns projects with current cut and cover approvals and no publish time.
func (s *Service) ListUnscheduled(ctx context.Context, channelID, kind, show string, limit int) ([]Unscheduled, error) {
	return s.listUnscheduled(ctx, channelID, kind, show, limit, false)
}

// ListUnscheduledAwaitingCover lists cut-approved candidates whose selected cover is not ready.
func (s *Service) ListUnscheduledAwaitingCover(ctx context.Context, channelID, kind, show string, limit int) ([]Unscheduled, error) {
	return s.listUnscheduled(ctx, channelID, kind, show, limit, true)
}

func (s *Service) listUnscheduled(ctx context.Context, channelID, kind, show string, limit int, awaitingCover bool) ([]Unscheduled, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	show = strings.ToLower(strings.TrimSpace(show))
	candidateLimit := 200
	if kind == "" && show == "" {
		candidateLimit = min(limit, candidateLimit)
	}
	q := s.db.Queries(ctx)
	projects, err := q.CalendarQueueProjects(ctx, &db.CalendarQueueProjectsParams{
		CandidateLimit: int32(candidateLimit),
		AwaitingCover:  awaitingCover,
	})
	if err != nil {
		return nil, err
	}
	candidates := make([]Unscheduled, 0, len(projects))
	ids := make([]string, 0, len(projects))
	for _, project := range projects {
		format := projectKind(project.Document)
		if kind != "" && kind != format {
			continue
		}
		spans := collectSpans(project.Document, nil)
		if len(spans) == 0 {
			spans = parseSpans(project.Segments)
		}
		candidates = append(candidates, Unscheduled{
			ProjectID: project.ID, Kind: format, Title: project.Title, DurationS: spanSeconds(spans),
		})
		ids = append(ids, project.ID)
		if show == "" && len(candidates) >= limit {
			break
		}
	}
	shows, err := s.primaryShows(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Unscheduled, 0, min(len(candidates), limit))
	for _, row := range candidates {
		label := shows[strings.ToLower(row.ProjectID)]
		if show != "" && !strings.Contains(strings.ToLower(label.name), show) && !strings.EqualFold(label.id, show) {
			continue
		}
		row.Show = label.name
		out = append(out, row)
		if len(out) >= limit {
			break
		}
	}
	if !awaitingCover {
		s.markQueueDuplicates(ctx, out)
		s.attachQueueParents(ctx, channelID, out)
	}
	return out, nil
}

func (s *Service) attachQueueParents(ctx context.Context, channelID string, queue []Unscheduled) {
	ids := make([]string, 0, len(queue))
	for _, item := range queue {
		ids = append(ids, item.ProjectID)
	}
	links, err := s.parentLinks(ctx, channelID, ids)
	if err != nil {
		return
	}
	for i := range queue {
		link, ok := links[strings.ToLower(queue[i].ProjectID)]
		if !ok || link.title == "" {
			continue
		}
		queue[i].ParentTitle = link.title
	}
}

func (s *Service) markQueueDuplicates(ctx context.Context, queue []Unscheduled) {
	if len(queue) == 0 {
		return
	}
	ids := make([]string, 0, len(queue))
	for _, item := range queue {
		ids = append(ids, item.ProjectID)
	}
	hits, err := s.FootageOverlaps(ctx, ids)
	if err != nil {
		return
	}
	for i := range queue {
		hit, ok := hits[strings.ToLower(queue[i].ProjectID)]
		if !ok {
			continue
		}
		copied := hit
		queue[i].FootageOverlap = &copied
		if hit.Blocks {
			queue[i].DuplicateOf = hit.ProjectID
		}
	}
}

// Cadence returns the channel rules.
func (s *Service) Cadence(ctx context.Context, channelID string) ([]CadenceRule, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	rows, err := s.query(ctx, `
		SELECT id::text, kind, days_of_week, start_time::text, end_time::text, interval_min, interval_max_min,
			COALESCE(fixed_times::text[], '{}'), enabled
		FROM cadence_rules WHERE channel_id=$1::uuid ORDER BY kind, start_time`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CadenceRule{}
	for rows.Next() {
		var rule CadenceRule
		var days []int32
		var enabled bool
		if err = rows.Scan(&rule.ID, &rule.Kind, &days, &rule.StartTime, &rule.EndTime, &rule.IntervalMin, &rule.IntervalMaxMin, &rule.FixedTimes, &enabled); err != nil {
			return nil, err
		}
		rule.Enabled = &enabled
		for _, d := range days {
			rule.DaysOfWeek = append(rule.DaysOfWeek, int(d))
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

// DuplicateOf is the posted project that already contains more than half of
// this project's source footage, or empty. Coverage is stored as an
// int8multirange per source video. A shared end card or bumper is not enough,
// and a share below half does not block even when it is long enough to warn.
// A portrait short cut from a posted landscape upload is not a duplicate.
func (s *Service) DuplicateOf(ctx context.Context, projectID string) (string, error) {
	hit, blocked, err := s.blockingOverlap(ctx, projectID)
	if err != nil || !blocked {
		return "", err
	}
	return hit.ProjectID, nil
}

// FootageOverlap is the largest posted share for one project. The second
// result is false when that share is below both the block line and the warning.
func (s *Service) FootageOverlap(ctx context.Context, projectID string) (FootageOverlap, bool, error) {
	hits, err := s.FootageOverlaps(ctx, []string{projectID})
	if err != nil {
		return FootageOverlap{}, false, err
	}
	hit, ok := hits[strings.ToLower(strings.TrimSpace(projectID))]
	return hit, ok, nil
}

// FootageOverlaps returns the warning or blocking share for each project that
// has one. The map key is the lowercase id of the project being checked.
func (s *Service) FootageOverlaps(ctx context.Context, projectIDs []string) (map[string]FootageOverlap, error) {
	ids := make([]pgtype.UUID, 0, len(projectIDs))
	seen := make(map[string]struct{}, len(projectIDs))
	for _, raw := range projectIDs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		key := strings.ToLower(raw)
		if _, ok := seen[key]; ok {
			continue
		}
		var id pgtype.UUID
		if err := id.Scan(raw); err != nil || !id.Valid {
			if len(projectIDs) == 1 {
				return nil, err
			}
			continue
		}
		seen[key] = struct{}{}
		ids = append(ids, id)
	}
	out := map[string]FootageOverlap{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.Queries(ctx).CalendarQueueDuplicates(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		hit := footageHit(row.DuplicateID, row.VideoID, row.VideoTitle, row.OverlapUs, row.Fraction)
		if hit.ProjectID == "" || overlapClass(hit.Fraction, hit.OverlapUS) == "none" {
			continue
		}
		out[strings.ToLower(row.ProjectID)] = hit
	}
	return out, nil
}

func (s *Service) blockingOverlap(ctx context.Context, projectID string) (FootageOverlap, bool, error) {
	hit, ok, err := s.FootageOverlap(ctx, projectID)
	if err != nil || !ok || !hit.Blocks {
		return FootageOverlap{}, false, err
	}
	return hit, true, nil
}

func duplicateDetail(hit FootageOverlap) map[string]any {
	return map[string]any{
		"duplicate_of":    hit.ProjectID,
		"overlap_seconds": hit.OverlapS,
		"fraction":        hit.Fraction,
		"video_id":        hit.VideoID,
		"video_title":     hit.VideoTitle,
	}
}

func footageHit(projectID, videoID, videoTitle string, overlapUs int64, fraction float64) FootageOverlap {
	class := overlapClass(fraction, overlapUs)
	return FootageOverlap{
		ProjectID:  projectID,
		VideoID:    videoID,
		VideoTitle: videoTitle,
		OverlapUS:  overlapUs,
		OverlapS:   float64(overlapUs) / 1e6,
		Fraction:   fraction,
		Blocks:     class == "block",
	}
}

type span struct {
	video string
	a, b  float64
}

func collectSpans(doc, segs []byte) []span {
	out := append(parseSpans(segs), parseSpans(doc)...)
	if len(doc) > 0 {
		var wrap struct {
			Segments json.RawMessage `json:"segments"`
		}
		if json.Unmarshal(doc, &wrap) == nil {
			out = append(out, parseSpans(wrap.Segments)...)
		}
	}
	return out
}

func parseSpans(raw []byte) []span {
	var segs []struct {
		Type     string `json:"type"`
		VideoID  string `json:"video_id"`
		SourceIn int64  `json:"source_in_us"`
		Dur      int64  `json:"duration_us"`
	}
	if json.Unmarshal(raw, &segs) != nil {
		return nil
	}
	var out []span
	for _, seg := range segs {
		sp, ok := spanFromFields(seg.VideoID, seg.Type, seg.SourceIn, seg.Dur)
		if !ok {
			continue
		}
		out = append(out, sp)
	}
	return out
}

// duplicateOverlapMin is how much of the project being checked must already
// sit inside one posted upload before the two count as the same footage.
// duplicateWarnUS matches stitch_footage_overlap: a shorter share of at least
// 90 seconds is reported and does not block. Bumpers are excluded in SQL.
const (
	duplicateOverlapMin = 0.5
	duplicateWarnUS     = 90_000_000
)

// overlapClass reports block when the checked project is more than half
// covered, warn at the 90 second share, and none otherwise. Exactly half
// does not block.
func overlapClass(fraction float64, overlapUs int64) string {
	if fraction > duplicateOverlapMin {
		return "block"
	}
	if overlapUs >= duplicateWarnUS {
		return "warn"
	}
	return "none"
}

func rangesOverlap(mine, posted []span) bool {
	return overlapFraction(mine, posted) > duplicateOverlapMin
}

// overlapFraction is the shared source time divided by mine's source time.
// mine is the project being checked. stitch_posted_overlap uses this same
// half-project rule on the stored multiranges.
func overlapFraction(mine, posted []span) float64 {
	base := spanDuration(mine)
	if base <= 0 {
		return 0
	}
	inter := sharedDuration(mine, posted)
	if inter > base {
		inter = base
	}
	return inter / base
}

// SharedDurationLabel renders a shared source duration. Under 90 seconds it
// is whole seconds. At 90 seconds and above it is minutes and leftover seconds.
func SharedDurationLabel(overlapUs int64) string {
	if overlapUs < 0 {
		overlapUs = 0
	}
	rounded := int((overlapUs + 500_000) / 1_000_000)
	if rounded < 90 {
		return strconv.Itoa(rounded) + "s"
	}
	mins := rounded / 60
	rem := rounded % 60
	if rem == 0 {
		return strconv.Itoa(mins) + "m"
	}
	return strconv.Itoa(mins) + "m " + strconv.Itoa(rem) + "s"
}

// OverlapLink is the calendar sentence for one share. postedTitle is the
// matched project's calendar title when that project is on the calendar.
// An empty title falls through to the source video title, then a posted upload.
func OverlapLink(hit FootageOverlap, postedTitle string) (label, kind string) {
	title := strings.TrimSpace(postedTitle)
	if title == "" {
		title = strings.TrimSpace(hit.VideoTitle)
	}
	if title == "" {
		title = "a posted upload"
	}
	dur := SharedDurationLabel(hit.OverlapUS)
	if hit.Blocks {
		return "Duplicate of " + title + " (" + dur + " shared)", "block"
	}
	return "Shares " + dur + " with " + title, "warn"
}

// DuplicateLabelWithoutDuration is the hard-duplicate sentence when the share length
// could not be loaded.
func DuplicateLabelWithoutDuration(postedTitle string) string {
	title := strings.TrimSpace(postedTitle)
	if title == "" {
		title = "a posted upload"
	}
	return "Duplicate of " + title
}

func spanFromFields(video, typ string, sourceUs, durUs int64) (span, bool) {
	video = strings.TrimSpace(video)
	if video == "" || durUs <= 0 {
		return span{}, false
	}
	if typ != "" && typ != "video" && typ != "clip" {
		return span{}, false
	}
	return span{video: video, a: float64(sourceUs), b: float64(sourceUs + durUs)}, true
}

func groupSpans(in []span) map[string][]span {
	out := map[string][]span{}
	for _, sp := range in {
		out[sp.video] = append(out[sp.video], sp)
	}
	return out
}

func spanDuration(in []span) float64 {
	var n float64
	for _, group := range groupSpans(in) {
		for _, sp := range mergeSpans(group) {
			n += sp.b - sp.a
		}
	}
	return n
}

func sharedDuration(a, b []span) float64 {
	left, right := groupSpans(a), groupSpans(b)
	var inter float64
	for vid, ra := range left {
		rb, ok := right[vid]
		if !ok {
			continue
		}
		ua, ub := mergeSpans(ra), mergeSpans(rb)
		i, j := 0, 0
		for i < len(ua) && j < len(ub) {
			x, y := ua[i], ub[j]
			lo := x.a
			if y.a > lo {
				lo = y.a
			}
			hi := x.b
			if y.b < hi {
				hi = y.b
			}
			if hi > lo {
				inter += hi - lo
			}
			if x.b < y.b {
				i++
			} else {
				j++
			}
		}
	}
	return inter
}

func mergeSpans(in []span) []span {
	if len(in) == 0 {
		return nil
	}
	sorted := append([]span(nil), in...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].a == sorted[j].a {
			return sorted[i].b < sorted[j].b
		}
		return sorted[i].a < sorted[j].a
	})
	out := []span{sorted[0]}
	for _, sp := range sorted[1:] {
		last := &out[len(out)-1]
		if sp.a <= last.b {
			if sp.b > last.b {
				last.b = sp.b
			}
			continue
		}
		out = append(out, sp)
	}
	return out
}

func spanSeconds(in []span) float64 {
	var n float64
	for _, sp := range in {
		n += (sp.b - sp.a) / 1_000_000
	}
	return n
}

type showLabel struct{ id, name string }

type parentLink struct {
	id, title, youtube string
	placed             bool
}

func (s *Service) primaryShows(ctx context.Context, projectIDs []string) (map[string]showLabel, error) {
	out := map[string]showLabel{}
	ids, err := uuidList(projectIDs)
	if err != nil || len(ids) == 0 {
		return out, err
	}
	rows, err := s.query(ctx, `
		SELECT prim.project_id::text, c.id::text, c.name
		FROM stitch_primary_videos($1::uuid[]) prim
		JOIN effective_video_shows e ON e.video_id = prim.video_id
		JOIN creators c ON c.id = e.show_creator_id
		ORDER BY prim.project_id, e.created_at NULLS LAST, c.id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var projectID, showID, name string
		if err = rows.Scan(&projectID, &showID, &name); err != nil {
			return nil, err
		}
		key := strings.ToLower(projectID)
		if _, seen := out[key]; seen {
			continue
		}
		out[key] = showLabel{id: showID, name: name}
	}
	return out, rows.Err()
}

func (s *Service) parentLinks(ctx context.Context, channelID string, projectIDs []string) (map[string]parentLink, error) {
	out := map[string]parentLink{}
	ids, err := uuidList(projectIDs)
	if err != nil || len(ids) == 0 {
		return out, err
	}
	rows, err := s.query(ctx, `
		SELECT child.id::text, parent.id::text, COALESCE(parent.title, ''), COALESCE(parent.youtube_video_id, ''),
		       (
		           COALESCE(parent.youtube_video_id, '') <> ''
		           OR EXISTS (
		               SELECT 1 FROM youtube_uploads yu
		               WHERE yu.project_id = parent.id AND yu.status = 'uploaded'
		           )
		           OR EXISTS (
		               SELECT 1 FROM calendar_items c
		               WHERE c.project_id = parent.id AND c.channel_id = $2::uuid AND c.status <> 'failed'
		           )
		       )
		FROM stitch_projects child
		JOIN stitch_projects parent ON parent.id = child.parent_project_id
		WHERE child.id = ANY($1::uuid[])`, ids, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var projectID string
		var link parentLink
		if err = rows.Scan(&projectID, &link.id, &link.title, &link.youtube, &link.placed); err != nil {
			return nil, err
		}
		out[strings.ToLower(projectID)] = link
	}
	return out, rows.Err()
}

func (s *Service) attachParents(ctx context.Context, channelID string, items []Item) {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.ProjectID != "" {
			ids = append(ids, item.ProjectID)
		}
	}
	links, err := s.parentLinks(ctx, channelID, ids)
	if err != nil {
		return
	}
	for i := range items {
		link, ok := links[strings.ToLower(items[i].ProjectID)]
		if !ok {
			continue
		}
		items[i].ParentTitle = link.title
		items[i].ParentYouTubeID = link.youtube
		if items[i].YouTubeVideoID != "" && link.youtube != "" {
			items[i].RelatedStudioHref = "/admin/youtube/studio?video_id=" + items[i].YouTubeVideoID
		}
	}
}

func uuidList(raw []string) ([]pgtype.UUID, error) {
	out := make([]pgtype.UUID, 0, len(raw))
	for _, item := range raw {
		var id pgtype.UUID
		if err := id.Scan(strings.TrimSpace(item)); err != nil || !id.Valid {
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

func firstVideo(in []span) string {
	for _, sp := range in {
		if sp.video != "" {
			return sp.video
		}
	}
	return ""
}

func nilTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func textArr(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func contains32(xs []int32, n int32) bool {
	for _, x := range xs {
		if x == n {
			return true
		}
	}
	return false
}

func byDay(days []int) string {
	names := []string{"", "MO", "TU", "WE", "TH", "FR", "SA", "SU"}
	var parts []string
	for _, d := range days {
		if d >= 1 && d <= 7 {
			parts = append(parts, names[d])
		}
	}
	return strings.Join(parts, ",")
}

func fixedParts(times []string) (string, string) {
	var hours, mins []string
	seenH, seenM := map[string]bool{}, map[string]bool{}
	for _, raw := range times {
		h, m, _ := parseClock(raw)
		hs, ms := itoa(h), itoa(m)
		if !seenH[hs] {
			hours = append(hours, hs)
			seenH[hs] = true
		}
		if !seenM[ms] {
			mins = append(mins, ms)
			seenM[ms] = true
		}
	}
	return strings.Join(hours, ","), strings.Join(mins, ",")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func denyAgent(actor Actor) error {
	if actor.IsAgent() {
		return toolerr.New("FORBIDDEN", "only a person can do that")
	}
	return nil
}

func versionErr(actor Actor, current int32, expected *int32, currentRow any) error {
	if !actor.IsAgent() {
		return nil
	}
	if expected == nil || *expected != current {
		return toolerr.WithCurrent(toolerr.New("CONFLICT", "version mismatch"), currentRow)
	}
	return nil
}
