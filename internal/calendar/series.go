package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/toolerr"
)

// Materialize writes the next 14 days of active series occurrences.
func (s *Service) Materialize(ctx context.Context, channelID string, now time.Time) error {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return err
	}
	rows, err := s.query(ctx, `
		SELECT id::text FROM series WHERE channel_id=$1::uuid AND status='active'`, channelID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if now.IsZero() {
		now = time.Now()
	}
	from := now.In(chicagoLoc())
	to := from.Add(14 * 24 * time.Hour)
	for _, id := range ids {
		if _, err = s.regenerate(ctx, id, from, to, time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) regenerate(ctx context.Context, seriesID string, from, to, notBefore time.Time) (int, error) {
	rule, err := s.db.Queries(ctx).CalendarSeriesRule(ctx, seriesID)
	if err != nil {
		return 0, err
	}
	if rule.Status != "active" {
		return 0, nil
	}
	parsed := map[string]any{}
	_ = json.Unmarshal(rule.Filter, &parsed)
	if from.IsZero() {
		from = time.Now()
	}
	if to.IsZero() {
		to = from.Add(14 * 24 * time.Hour)
	}
	instants := Expand(rule.Rrule, parsed, from, to)
	var keep []time.Time
	for _, at := range instants {
		if !notBefore.IsZero() && at.Before(notBefore) {
			continue
		}
		keep = append(keep, at)
	}
	if keep == nil {
		keep = []time.Time{}
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		DELETE FROM series_occurrences
		WHERE series_id=$1::uuid AND state='open' AND NOT overridden AND NOT human_pinned AND NOT human_locked
		AND original_at >= $2 AND original_at < $3
		AND ($4::timestamptz IS NULL OR original_at >= $4)
		AND NOT (original_at = ANY($5::timestamptz[]))`, seriesID, from, to, nilTime(notBefore), keep); err != nil {
		return 0, err
	}
	var inserted int64
	if len(keep) > 0 {
		instants := make([]pgtype.Timestamptz, len(keep))
		for i, at := range keep {
			instants[i] = pgtype.Timestamptz{Time: at, Valid: true}
		}
		inserted, err = db.New(tx).CalendarInsertOccurrences(ctx, &db.CalendarInsertOccurrencesParams{
			SeriesID: seriesID, Instants: instants,
		})
		if err != nil {
			return 0, err
		}
	}
	needRows, err := txQuery(ctx, tx, `
		UPDATE series_occurrences SET need_emitted=true
		WHERE series_id=$1::uuid AND state='open' AND NOT need_emitted
		AND scheduled_at <= now() + make_interval(hours => $2)
		RETURNING id::text`, seriesID, rule.LeadTimeH)
	if err != nil {
		return 0, err
	}
	var needs []string
	for needRows.Next() {
		var id string
		if err = needRows.Scan(&id); err != nil {
			needRows.Close()
			return 0, err
		}
		needs = append(needs, id)
	}
	needRows.Close()
	if err = needRows.Err(); err != nil {
		return 0, err
	}
	for _, id := range needs {
		if err = s.logCh(ctx, tx, Human("henry"), "occurrence.need_due", "occurrence", id, "", rule.ChannelID, nil, map[string]any{"series_id": seriesID}); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return int(inserted), nil
}

// ListSeries returns series. An empty status list is active, proposed, and paused.
func (s *Service) ListSeries(ctx context.Context, channelID string, status []string) ([]Series, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if len(status) == 0 {
		status = []string{"active", "proposed", "paused"}
	}
	rows, err := s.db.Queries(ctx).CalendarSeriesRows(ctx, &db.CalendarSeriesRowsParams{
		ChannelFilter: channelID, Statuses: status,
	})
	if err != nil {
		return nil, err
	}
	out := make([]Series, 0, len(rows))
	for _, row := range rows {
		out = append(out, calendarSeries(row))
	}
	return out, nil
}

// GetSeries returns one series and the occurrences in the window.
func (s *Service) GetSeries(ctx context.Context, seriesID string, from, to time.Time) (SeriesDetail, error) {
	row, err := s.loadSeries(ctx, seriesID)
	if err != nil {
		return SeriesDetail{}, err
	}
	occs, err := s.loadOccurrences(ctx, "", seriesID, from, to, false)
	if err != nil {
		return SeriesDetail{}, err
	}
	return SeriesDetail{Series: row, Occurrences: occs}, nil
}

func (s *Service) loadSeries(ctx context.Context, id string) (Series, error) {
	if id == "" {
		return Series{}, pgx.ErrNoRows
	}
	rows, err := s.db.Queries(ctx).CalendarSeriesRows(ctx, &db.CalendarSeriesRowsParams{
		SeriesFilter: id, Statuses: []string{},
	})
	if err != nil {
		return Series{}, err
	}
	if len(rows) == 0 {
		return Series{}, pgx.ErrNoRows
	}
	return calendarSeries(rows[0]), nil
}

func calendarSeries(r *db.CalendarSeriesRowsRow) Series {
	row := Series{
		ID: r.ID, ChannelID: r.ChannelID, Name: r.Name, Status: r.Status, HumanLocked: r.HumanLocked,
		RRULE: r.Rrule, Format: r.Format, Source: r.Source, ThumbnailStyle: r.ThumbnailStyle,
		LeadTimeH: int(r.LeadTimeH), Censor: r.Censor, Version: r.Version, OpenCount7d: int(r.OpenCount7d),
	}
	row.Templates.Title = r.TitleTemplate
	row.Templates.Description = r.DescriptionTemplate
	row.Templates.PlaylistID = r.PlaylistID
	row.Templates.Tags = r.Tags
	row.Filter = map[string]any{}
	_ = json.Unmarshal(r.Filter, &row.Filter)
	if len(r.EndScreen) > 0 && string(r.EndScreen) != "{}" {
		row.EndScreen = map[string]any{}
		_ = json.Unmarshal(r.EndScreen, &row.EndScreen)
	}
	if r.NextAt.Valid {
		row.NextOccurrenceAt = stamp(r.NextAt.Time)
	}
	return row
}

func (s *Service) loadOccurrences(ctx context.Context, channelID, seriesID string, from, to time.Time, hidePaused bool) ([]Occurrence, error) {
	rows, err := s.query(ctx, `
		SELECT o.id::text, o.series_id::text, o.scheduled_at, o.state, COALESCE(o.project_id::text,''), COALESCE(o.calendar_item_id::text,''),
			o.overridden, o.human_pinned, o.human_locked, o.version,
			COALESCE((SELECT f.id::text FROM calendar_flags f WHERE f.occurrence_id = o.id AND f.status IN ('open','claimed') LIMIT 1), '')
		FROM series_occurrences o
		JOIN series s ON s.id = o.series_id
		WHERE ($1 = '' OR s.channel_id = NULLIF($1,'')::uuid)
		AND ($2 = '' OR o.series_id = NULLIF($2,'')::uuid)
		AND ($3::timestamptz IS NULL OR o.scheduled_at >= $3)
		AND ($4::timestamptz IS NULL OR o.scheduled_at < $4)
		AND (NOT $5 OR s.status NOT IN ('paused', 'ended') OR o.state <> 'open')
		ORDER BY o.scheduled_at`, channelID, seriesID, nilTime(from), nilTime(to), hidePaused)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Occurrence{}
	for rows.Next() {
		var row Occurrence
		if err = rows.Scan(&row.ID, &row.SeriesID, &row.scheduledAt, &row.State, &row.ProjectID, &row.CalendarItemID, &row.Overridden, &row.HumanPinned, &row.HumanLocked, &row.Version, &row.OpenFlagID); err != nil {
			return nil, err
		}
		row.ScheduledAt = stamp(row.scheduledAt)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Service) occurrenceByID(ctx context.Context, id string) (Occurrence, error) {
	var row Occurrence
	err := s.row(ctx, `
		SELECT o.id::text, o.series_id::text, o.scheduled_at, o.state, COALESCE(o.project_id::text,''), COALESCE(o.calendar_item_id::text,''),
			o.overridden, o.human_pinned, o.human_locked, o.version,
			COALESCE((SELECT f.id::text FROM calendar_flags f WHERE f.occurrence_id = o.id AND f.status IN ('open','claimed') LIMIT 1), '')
		FROM series_occurrences o WHERE o.id=$1::uuid`, id).Scan(
		&row.ID, &row.SeriesID, &row.scheduledAt, &row.State, &row.ProjectID, &row.CalendarItemID, &row.Overridden, &row.HumanPinned, &row.HumanLocked, &row.Version, &row.OpenFlagID)
	if err != nil {
		return Occurrence{}, err
	}
	row.ScheduledAt = stamp(row.scheduledAt)
	return row, nil
}

// SeriesNeeds groups open slots inside the lead window.
func (s *Service) SeriesNeeds(ctx context.Context, channelID, seriesID string, withinDays int) ([]Need, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if err = s.Materialize(ctx, channelID, time.Now()); err != nil {
		return nil, err
	}
	return s.ReadSeriesNeeds(ctx, channelID, seriesID, withinDays)
}

// ReadSeriesNeeds groups open slots already materialized for the channel.
func (s *Service) ReadSeriesNeeds(ctx context.Context, channelID, seriesID string, withinDays int) ([]Need, error) {
	if withinDays <= 0 {
		withinDays = 7
	}
	rows, err := s.db.Queries(ctx).CalendarSeriesNeeds(ctx, &db.CalendarSeriesNeedsParams{
		ChannelID: channelID, SeriesID: seriesID, WithinDays: int32(withinDays),
	})
	if err != nil {
		return nil, err
	}
	type acc struct {
		need Need
		when time.Time
	}
	order := []string{}
	by := map[string]*acc{}
	for _, slot := range rows {
		at := slot.ScheduledAt.Time
		row := by[slot.SeriesID]
		if row == nil {
			parsed := map[string]any{}
			_ = json.Unmarshal(slot.Filter, &parsed)
			row = &acc{need: Need{SeriesID: slot.SeriesID, Name: slot.Name, Format: slot.Format, Filter: parsed, NextDeadline: stamp(at)}, when: at}
			by[slot.SeriesID] = row
			order = append(order, slot.SeriesID)
		}
		row.need.OccurrenceIDs = append(row.need.OccurrenceIDs, slot.OccurrenceID)
		row.need.OpenCount++
		if at.Before(row.when) {
			row.when = at
			row.need.NextDeadline = stamp(at)
		}
	}
	out := []Need{}
	for _, id := range order {
		row := by[id]
		row.need.Summary = needSummary(row.need.OpenCount, row.when)
		out = append(out, row.need)
	}
	return out, nil
}

func needSummary(n int, at time.Time) string {
	ct := at.In(chicagoLoc())
	label := ct.Format("Mon 3 PM")
	if ct.Minute() != 0 {
		label = ct.Format("Mon 3:04 PM")
	}
	unit := "more"
	return "needs " + itoa(n) + " " + unit + " by " + label
}

// ListCandidates scores approved projects against one occurrence.
func (s *Service) ListCandidates(ctx context.Context, occurrenceID string, limit int) ([]Candidate, error) {
	if limit <= 0 {
		limit = 10
	}
	seriesRow, err := s.seriesForOccurrence(ctx, occurrenceID)
	if err != nil {
		return nil, err
	}
	projects, err := s.ListUnscheduled(ctx, seriesRow.ChannelID, seriesRow.Format, "", 100)
	if err != nil {
		return nil, err
	}
	matched := make([]Unscheduled, 0, len(projects))
	ids := make([]string, 0, len(projects))
	for _, project := range projects {
		if !filterMatch(seriesRow.Filter, project.Show, project.DurationS) {
			continue
		}
		matched = append(matched, project)
		ids = append(ids, project.ProjectID)
	}
	links, err := s.parentLinks(ctx, seriesRow.ChannelID, ids)
	if err != nil {
		return nil, err
	}
	clipDay := false
	if seriesRow.Format == "short" {
		clip, _ := s.clipDays(ctx)
		clipDay = containsInt(clip, isoWeekday(time.Now()))
	}
	filterShow := showName(seriesRow.Filter)
	out := make([]Candidate, 0, len(matched))
	for _, project := range matched {
		link := links[strings.ToLower(project.ProjectID)]
		score := candidateScore(seriesRow.Format, filterShow, project.Show, clipDay, link.placed)
		out = append(out, candidateFrom(project, link, score))
	}
	return rankCandidates(out, limit), nil
}

func candidateScore(format, filterShow, projectShow string, clipDay, parentPlaced bool) int {
	score := 40
	if filterShow != "" && strings.Contains(strings.ToLower(projectShow), strings.ToLower(filterShow)) {
		score += 50
	}
	if format == "short" && clipDay {
		score += 10
	}
	if format == "short" && parentPlaced {
		score += 80
	}
	return score
}

func candidateFrom(project Unscheduled, link parentLink, score int) Candidate {
	item := Candidate{
		ProjectID: project.ProjectID, Title: project.Title, Show: project.Show,
		DurationS: project.DurationS, Score: score, DuplicateOf: project.DuplicateOf,
		ParentProjectID: link.id, ParentTitle: link.title, ParentYouTubeID: link.youtube,
	}
	if project.FootageOverlap != nil {
		copied := *project.FootageOverlap
		item.FootageOverlap = &copied
	}
	return item
}

func rankCandidates(in []Candidate, limit int) []Candidate {
	if limit <= 0 {
		limit = 10
	}
	sort.Slice(in, func(i, j int) bool {
		if in[i].Score != in[j].Score {
			return in[i].Score > in[j].Score
		}
		return in[i].ProjectID < in[j].ProjectID
	})
	if len(in) > limit {
		in = in[:limit]
	}
	return in
}

// CreateSeries proposes a series. A person confirms it immediately and materializes it.
func (s *Service) CreateSeries(ctx context.Context, actor Actor, channelID, name, rrule, format, source string, filter map[string]any, titleTpl, descTpl, playlistID string, tags []string, thumbStyle string, endScreen map[string]any, leadTimeH *int) (Series, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return Series{}, err
	}
	if strings.TrimSpace(name) == "" || strings.TrimSpace(rrule) == "" {
		return Series{}, toolerr.New("CONFLICT", "name and rrule are required")
	}
	if format == "" {
		format = "long"
	}
	if source == "" {
		source = "approved_projects"
	}
	lead := 24
	if leadTimeH != nil && *leadTimeH > 0 {
		lead = *leadTimeH
	}
	if filter == nil {
		filter = map[string]any{}
	}
	if endScreen == nil {
		endScreen = map[string]any{}
	}
	if tags == nil {
		tags = []string{}
	}
	filterJSON, _ := json.Marshal(filter)
	endJSON, _ := json.Marshal(endScreen)
	status := "active"
	action := "series.confirmed"
	confirmed := actor.String()
	if actor.IsAgent() {
		status = "proposed"
		action = "series.proposed"
		confirmed = ""
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Series{}, err
	}
	defer tx.Rollback(ctx)
	var id string
	err = txRow(ctx, tx, `
		INSERT INTO series (channel_id, name, status, proposed_by, confirmed_by, rrule, format, source, filter,
			title_template, description_template, playlist_id, tags, thumbnail_style, end_screen, lead_time_h)
		VALUES ($1::uuid,$2,$3,$4,NULLIF($5,''),$6,$7,$8,$9::jsonb,$10,$11,$12,$13,$14,$15::jsonb,$16)
		RETURNING id::text`,
		channelID, name, status, actor.String(), confirmed, rrule, format, source, filterJSON, titleTpl, descTpl, playlistID, tags, thumbStyle, endJSON, lead).Scan(&id)
	if err != nil {
		return Series{}, err
	}
	if err = s.logCh(ctx, tx, actor, action, "series", id, name, channelID, nil, map[string]any{"name": name, "status": status}); err != nil {
		return Series{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Series{}, err
	}
	if status == "active" {
		_, _ = s.regenerate(ctx, id, time.Now(), time.Now().Add(14*24*time.Hour), time.Time{})
	}
	return s.loadSeries(ctx, id)
}

// UpdateSeries applies a person's edit, or stores an agent's proposal.
func (s *Service) UpdateSeries(ctx context.Context, actor Actor, seriesID string, expected *int32, patch map[string]any, scope, fromOccurrenceID string) (SeriesUpdate, error) {
	row, err := s.loadSeries(ctx, seriesID)
	if err != nil {
		return SeriesUpdate{}, err
	}
	if err = versionErr(actor, row.Version, expected, row); err != nil {
		return SeriesUpdate{}, err
	}
	if actor.IsAgent() && row.HumanLocked {
		return SeriesUpdate{}, toolerr.WithCurrent(toolerr.New("SERIES_LOCKED", "a person locked this series"), row)
	}
	raw, _ := json.Marshal(patch)
	tx, err := s.begin(ctx)
	if err != nil {
		return SeriesUpdate{}, err
	}
	defer tx.Rollback(ctx)
	if actor.IsAgent() {
		if err = txExec(ctx, tx, `
			UPDATE series SET pending_patch=$2::jsonb, pending_scope=$3, pending_from=NULLIF($4,'')::uuid, version=version+1, updated_at=now()
			WHERE id=$1::uuid`, seriesID, raw, scope, fromOccurrenceID); err != nil {
			return SeriesUpdate{}, err
		}
		if err = s.logCh(ctx, tx, actor, "series.proposed", "series", seriesID, "", row.ChannelID, nil, patch); err != nil {
			return SeriesUpdate{}, err
		}
		if err = tx.Commit(ctx); err != nil {
			return SeriesUpdate{}, err
		}
		row, err = s.loadSeries(ctx, seriesID)
		return SeriesUpdate{Series: row}, err
	}
	if err = applyPatch(ctx, tx, seriesID, patch); err != nil {
		return SeriesUpdate{}, err
	}
	if err = s.logCh(ctx, tx, actor, "series.updated", "series", seriesID, scope, row.ChannelID, nil, patch); err != nil {
		return SeriesUpdate{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return SeriesUpdate{}, err
	}
	var notBefore time.Time
	if scope == "following" && fromOccurrenceID != "" {
		occ, occErr := s.occurrenceByID(ctx, fromOccurrenceID)
		if occErr == nil {
			notBefore = occ.scheduledAt
		}
	}
	n, err := s.regenerate(ctx, seriesID, time.Now(), time.Now().Add(14*24*time.Hour), notBefore)
	if err != nil {
		return SeriesUpdate{}, err
	}
	row, err = s.loadSeries(ctx, seriesID)
	return SeriesUpdate{Series: row, RegeneratedCount: n}, err
}

func applyPatch(ctx context.Context, tx pgx.Tx, seriesID string, patch map[string]any) error {
	if patch == nil {
		patch = map[string]any{}
	}
	filter, _ := json.Marshal(patch["filter"])
	if patch["filter"] == nil {
		filter = nil
	}
	end, _ := json.Marshal(patch["end_screen"])
	if patch["end_screen"] == nil {
		end = nil
	}
	var tags any
	if raw, ok := patch["tags"]; ok {
		b, _ := json.Marshal(raw)
		var list []string
		_ = json.Unmarshal(b, &list)
		tags = list
	}
	return txExec(ctx, tx, `
		UPDATE series SET
			name = COALESCE(NULLIF($2,''), name),
			rrule = COALESCE(NULLIF($3,''), rrule),
			format = COALESCE(NULLIF($4,''), format),
			source = COALESCE(NULLIF($5,''), source),
			filter = COALESCE($6::jsonb, filter),
			title_template = COALESCE($7, title_template),
			description_template = COALESCE($8, description_template),
			playlist_id = COALESCE($9, playlist_id),
			tags = COALESCE($10::text[], tags),
			thumbnail_style = COALESCE($11, thumbnail_style),
			end_screen = COALESCE($12::jsonb, end_screen),
			lead_time_h = COALESCE($13, lead_time_h),
			censor = COALESCE($14, censor),
			version = version + 1,
			updated_at = now()
		WHERE id = $1::uuid`,
		seriesID, str(patch, "name"), str(patch, "rrule"), str(patch, "format"), str(patch, "source"),
		nullJSON(filter), strPtr(patch, "title_template"), strPtr(patch, "description_template"), strPtr(patch, "playlist_id"),
		tags, strPtr(patch, "thumbnail_style"), nullJSON(end), intPtr(patch, "lead_time_h"), boolPtr(patch, "censor"))
}

// ConfirmSeries approves or rejects a proposal. People only.
func (s *Service) ConfirmSeries(ctx context.Context, actor Actor, seriesID string, approve bool, note string) (Series, error) {
	if err := denyAgent(actor); err != nil {
		return Series{}, err
	}
	row, err := s.loadSeries(ctx, seriesID)
	if err != nil {
		return Series{}, err
	}
	var patch map[string]any
	var raw []byte
	var scope, fromID string
	_ = s.row(ctx, `SELECT pending_patch, pending_scope, COALESCE(pending_from::text,'') FROM series WHERE id=$1::uuid`, seriesID).Scan(&raw, &scope, &fromID)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &patch)
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Series{}, err
	}
	defer tx.Rollback(ctx)
	if approve {
		if patch != nil {
			if err = applyPatch(ctx, tx, seriesID, patch); err != nil {
				return Series{}, err
			}
		}
		if err = txExec(ctx, tx, `
			UPDATE series SET status='active', confirmed_by=$2, pending_patch=NULL, pending_scope='', pending_from=NULL, updated_at=now()
			WHERE id=$1::uuid`, seriesID, actor.String()); err != nil {
			return Series{}, err
		}
		if err = s.logCh(ctx, tx, actor, "series.confirmed", "series", seriesID, note, row.ChannelID, nil, map[string]any{"status": "active"}); err != nil {
			return Series{}, err
		}
	} else {
		next := row.Status
		if row.Status == "proposed" {
			next = "ended"
		}
		if err = txExec(ctx, tx, `
			UPDATE series SET status=$2, pending_patch=NULL, pending_scope='', pending_from=NULL, updated_at=now()
			WHERE id=$1::uuid`, seriesID, next); err != nil {
			return Series{}, err
		}
		if err = s.logCh(ctx, tx, actor, "series.updated", "series", seriesID, note, row.ChannelID, nil, map[string]any{"rejected": true}); err != nil {
			return Series{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return Series{}, err
	}
	if approve {
		var notBefore time.Time
		if scope == "following" && fromID != "" {
			if occ, occErr := s.occurrenceByID(ctx, fromID); occErr == nil {
				notBefore = occ.scheduledAt
			}
		}
		_, _ = s.regenerate(ctx, seriesID, time.Now(), time.Now().Add(14*24*time.Hour), notBefore)
	}
	return s.loadSeries(ctx, seriesID)
}

// SetSeriesState pauses, resumes, or ends a series. People only.
func (s *Service) SetSeriesState(ctx context.Context, actor Actor, seriesID, state string) (Series, error) {
	if err := denyAgent(actor); err != nil {
		return Series{}, err
	}
	switch state {
	case "active", "paused", "ended":
	default:
		return Series{}, toolerr.New("CONFLICT", "state must be active, paused, or ended")
	}
	row, err := s.loadSeries(ctx, seriesID)
	if err != nil {
		return Series{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Series{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `UPDATE series SET status=$2, version=version+1, updated_at=now() WHERE id=$1::uuid`, seriesID, state); err != nil {
		return Series{}, err
	}
	action := "series.updated"
	if state == "paused" {
		action = "series.paused"
	}
	if err = s.logCh(ctx, tx, actor, action, "series", seriesID, state, row.ChannelID, map[string]any{"status": row.Status}, map[string]any{"status": state}); err != nil {
		return Series{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Series{}, err
	}
	if state == "active" {
		_, _ = s.regenerate(ctx, seriesID, time.Now(), time.Now().Add(14*24*time.Hour), time.Time{})
	}
	return s.loadSeries(ctx, seriesID)
}

// SetSeriesLock locks or unlocks a series. People only.
func (s *Service) SetSeriesLock(ctx context.Context, actor Actor, seriesID string, locked bool, reason string) (Series, error) {
	if err := denyAgent(actor); err != nil {
		return Series{}, err
	}
	row, err := s.loadSeries(ctx, seriesID)
	if err != nil {
		return Series{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Series{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `UPDATE series SET human_locked=$2, lock_reason=$3, version=version+1, updated_at=now() WHERE id=$1::uuid`, seriesID, locked, reason); err != nil {
		return Series{}, err
	}
	if err = s.logCh(ctx, tx, actor, "series.locked", "series", seriesID, reason, row.ChannelID, nil, map[string]any{"human_locked": locked}); err != nil {
		return Series{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Series{}, err
	}
	return s.loadSeries(ctx, seriesID)
}

// SkipOccurrence marks a slot skipped.
func (s *Service) SkipOccurrence(ctx context.Context, actor Actor, occurrenceID, reason string, expected *int32) (Occurrence, error) {
	occ, seriesRow, err := s.guardOccurrence(ctx, actor, occurrenceID, expected)
	if err != nil {
		return Occurrence{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Occurrence{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `UPDATE series_occurrences SET state='skipped', version=version+1 WHERE id=$1::uuid`, occurrenceID); err != nil {
		return Occurrence{}, err
	}
	if err = s.logCh(ctx, tx, actor, "occurrence.skipped", "occurrence", occurrenceID, reason, seriesRow.ChannelID, nil, map[string]any{"reason": reason}); err != nil {
		return Occurrence{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Occurrence{}, err
	}
	_ = occ
	return s.occurrenceByID(ctx, occurrenceID)
}

// EditOccurrence moves one date or stores override fields.
func (s *Service) EditOccurrence(ctx context.Context, actor Actor, occurrenceID string, expected *int32, when *time.Time, override map[string]any) (Occurrence, error) {
	_, seriesRow, err := s.guardOccurrence(ctx, actor, occurrenceID, expected)
	if err != nil {
		return Occurrence{}, err
	}
	raw, _ := json.Marshal(override)
	if override == nil {
		raw = []byte(`{}`)
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Occurrence{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		UPDATE series_occurrences SET
			scheduled_at = COALESCE($2, scheduled_at),
			override_fields = CASE WHEN $3::jsonb = '{}'::jsonb THEN override_fields ELSE $3::jsonb END,
			overridden = true,
			human_pinned = human_pinned OR $4,
			version = version + 1
		WHERE id = $1::uuid`, occurrenceID, when, raw, !actor.IsAgent()); err != nil {
		return Occurrence{}, err
	}
	if err = s.logCh(ctx, tx, actor, "occurrence.edited", "occurrence", occurrenceID, "", seriesRow.ChannelID, nil, override); err != nil {
		return Occurrence{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Occurrence{}, err
	}
	return s.occurrenceByID(ctx, occurrenceID)
}

// FillOccurrence assigns a project and copies templates onto empty fields.
func (s *Service) FillOccurrence(ctx context.Context, actor Actor, occurrenceID, projectID string, expected *int32) (FillResult, error) {
	occ, seriesRow, err := s.guardOccurrence(ctx, actor, occurrenceID, expected)
	if err != nil {
		return FillResult{}, err
	}
	if occ.State != "open" {
		return FillResult{}, toolerr.New("CONFLICT", "occurrence is not open")
	}
	meta, err := s.projectMeta(ctx, projectID)
	if err != nil || meta.review != "upload" {
		return FillResult{}, toolerr.New("NOT_APPROVED", "project is not marked upload")
	}
	if !filterMatch(seriesRow.Filter, meta.showName, meta.duration) && showName(seriesRow.Filter) != "" {
		if !strings.Contains(strings.ToLower(meta.showName), strings.ToLower(showName(seriesRow.Filter))) {
			return FillResult{}, toolerr.New("FILTER_MISMATCH", "project does not match the series filter")
		}
	}
	if !durationOK(seriesRow.Filter, meta.duration) {
		return FillResult{}, toolerr.New("OUTSIDE_TARGET_WINDOW", "duration is outside the series window")
	}
	hit, blocked, err := s.blockingOverlap(ctx, projectID)
	if err != nil {
		return FillResult{}, err
	}
	if blocked {
		return FillResult{}, toolerr.WithCurrent(toolerr.New("DUPLICATE", "overlaps a posted upload"), duplicateDetail(hit))
	}
	if err = s.applyTemplates(ctx, seriesRow, occ, projectID, meta); err != nil {
		return FillResult{}, err
	}
	var itemVersion *int32
	if existing, lookErr := s.itemByProject(ctx, projectID); lookErr == nil && existing.ID != "" {
		v := existing.Version
		itemVersion = &v
	}
	item, err := s.AssignProject(ctx, actor, projectID, occ.scheduledAt, false, itemVersion)
	if err != nil {
		return FillResult{}, err
	}
	if item.AllowedAction == "reschedule_item" {
		return FillResult{}, toolerr.New("CONFLICT", "project already has a calendar time; reschedule that item")
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return FillResult{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		UPDATE series_occurrences SET state='filled', project_id=$2::uuid, calendar_item_id=$3::uuid, version=version+1
		WHERE id=$1::uuid`, occurrenceID, projectID, item.ID); err != nil {
		return FillResult{}, err
	}
	if err = s.logCh(ctx, tx, actor, "occurrence.filled", "occurrence", occurrenceID, "", seriesRow.ChannelID, nil, map[string]any{"project_id": projectID}); err != nil {
		return FillResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return FillResult{}, err
	}
	occ, err = s.occurrenceByID(ctx, occurrenceID)
	return FillResult{Occurrence: occ, CalendarItem: item}, err
}

// UnfillOccurrence returns a filled slot to open and drops the planned item.
func (s *Service) UnfillOccurrence(ctx context.Context, actor Actor, occurrenceID, reason string, expected *int32) (Occurrence, error) {
	occ, seriesRow, err := s.guardOccurrence(ctx, actor, occurrenceID, expected)
	if err != nil {
		return Occurrence{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Occurrence{}, err
	}
	defer tx.Rollback(ctx)
	if occ.CalendarItemID != "" {
		if err = txExec(ctx, tx, `DELETE FROM calendar_items WHERE id=$1::uuid AND status='planned'`, occ.CalendarItemID); err != nil {
			return Occurrence{}, err
		}
	}
	if err = txExec(ctx, tx, `
		UPDATE series_occurrences SET state='open', project_id=NULL, calendar_item_id=NULL, version=version+1
		WHERE id=$1::uuid AND state='filled'`, occurrenceID); err != nil {
		return Occurrence{}, err
	}
	if err = s.logCh(ctx, tx, actor, "occurrence.edited", "occurrence", occurrenceID, reason, seriesRow.ChannelID, nil, map[string]any{"unfilled": true}); err != nil {
		return Occurrence{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Occurrence{}, err
	}
	return s.occurrenceByID(ctx, occurrenceID)
}

// AttachOccurrenceBuild records the review stitch for a timeline-source slot.
func (s *Service) AttachOccurrenceBuild(ctx context.Context, occurrenceID, projectID string) error {
	return s.exec(ctx, `UPDATE series_occurrences SET build_project_id=$2::uuid WHERE id=$1::uuid`, occurrenceID, projectID)
}

// TimelineBuildsDue lists open timeline occurrences inside their lead time.
func (s *Service) TimelineBuildsDue(ctx context.Context, now time.Time) ([]TimelineBuild, error) {
	if now.IsZero() {
		now = time.Now()
	}
	rows, err := s.query(ctx, `
		SELECT o.id::text, s.name, s.filter, s.format
		FROM series_occurrences o
		JOIN series s ON s.id = o.series_id
		WHERE s.status = 'active' AND s.source = 'timeline' AND o.state = 'open' AND o.build_project_id IS NULL
		AND o.scheduled_at <= $1::timestamptz + make_interval(hours => s.lead_time_h)
		AND o.scheduled_at >= $1::timestamptz - interval '2 days'`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TimelineBuild
	for rows.Next() {
		var row TimelineBuild
		var filter []byte
		if err = rows.Scan(&row.OccurrenceID, &row.SeriesName, &filter, &row.Format); err != nil {
			return nil, err
		}
		row.Filter = map[string]any{}
		_ = json.Unmarshal(filter, &row.Filter)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Service) guardOccurrence(ctx context.Context, actor Actor, occurrenceID string, expected *int32) (Occurrence, Series, error) {
	occ, err := s.occurrenceByID(ctx, occurrenceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Occurrence{}, Series{}, toolerr.New("CONFLICT", "occurrence not found")
	}
	if err != nil {
		return Occurrence{}, Series{}, err
	}
	seriesRow, err := s.loadSeries(ctx, occ.SeriesID)
	if err != nil {
		return Occurrence{}, Series{}, err
	}
	if actor.IsAgent() && (seriesRow.HumanLocked || occ.HumanLocked) {
		code := "SERIES_LOCKED"
		if occ.HumanLocked && !seriesRow.HumanLocked {
			code = "HUMAN_LOCKED"
		}
		return Occurrence{}, Series{}, toolerr.WithCurrent(toolerr.New(code, "a person locked this slot"), occ)
	}
	if err = versionErr(actor, occ.Version, expected, occ); err != nil {
		return Occurrence{}, Series{}, err
	}
	return occ, seriesRow, nil
}

func (s *Service) seriesForOccurrence(ctx context.Context, occurrenceID string) (Series, error) {
	var id string
	if err := s.row(ctx, `SELECT series_id::text FROM series_occurrences WHERE id=$1::uuid`, occurrenceID).Scan(&id); err != nil {
		return Series{}, err
	}
	return s.loadSeries(ctx, id)
}

func (s *Service) applyTemplates(ctx context.Context, seriesRow Series, occ Occurrence, projectID string, meta projectMeta) error {
	date := occ.scheduledAt.In(chicagoLoc()).Format("Jan 2")
	replacer := strings.NewReplacer(
		"{show}", meta.showName,
		"{date}", date,
		"{people}", "",
		"{topic}", strMap(seriesRow.Filter, "topic"),
		"{episode}", "",
		"{n}", itoa(seriesRow.OpenCount7d),
	)
	title := strings.TrimSpace(replacer.Replace(seriesRow.Templates.Title))
	desc := strings.TrimSpace(replacer.Replace(seriesRow.Templates.Description))
	return s.exec(ctx, `
		UPDATE stitch_projects SET
			title = CASE WHEN title = '' OR title = 'Untitled' THEN COALESCE(NULLIF($2,''), title) ELSE title END,
			description = CASE WHEN description = '' THEN COALESCE(NULLIF($3,''), description) ELSE description END,
			youtube_playlist = CASE WHEN youtube_playlist = '' THEN COALESCE(NULLIF($4,''), youtube_playlist) ELSE youtube_playlist END,
			tags = CASE WHEN tags = '{}' THEN $5::text[] ELSE tags END
		WHERE id = $1::uuid`, projectID, title, desc, seriesRow.Templates.PlaylistID, textArr(seriesRow.Templates.Tags))
}

func filterMatch(filter map[string]any, show string, duration float64) bool {
	if !durationOK(filter, duration) {
		return false
	}
	want := showName(filter)
	if want == "" {
		return true
	}
	return strings.Contains(strings.ToLower(show), strings.ToLower(want))
}

func durationOK(filter map[string]any, duration float64) bool {
	if filter == nil || duration <= 0 {
		return true
	}
	if min := num(filter["min_duration_s"]); min > 0 && duration < min {
		return false
	}
	if max := num(filter["max_duration_s"]); max > 0 && duration > max {
		return false
	}
	return true
}

func showName(filter map[string]any) string {
	if filter == nil {
		return ""
	}
	s, _ := filter["show"].(string)
	return s
}

func strMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func strPtr(m map[string]any, key string) any {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return s
}

func intPtr(m map[string]any, key string) any {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return nil
	}
}

func boolPtr(m map[string]any, key string) any {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	b, ok := v.(bool)
	if !ok {
		return nil
	}
	return b
}

func nullJSON(raw []byte) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	default:
		return 0
	}
}
