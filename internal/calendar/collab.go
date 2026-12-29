package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/toolerr"
)

// CollabFeed pages activity for one channel. The cursor is an activity id.
func (s *Service) CollabFeed(ctx context.Context, _, cursor, channelID string, types []string) (Feed, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return Feed{}, err
	}
	rows, err := s.query(ctx, `
		SELECT id::text, action, actor, ts, target_type, target_ref, after
		FROM calendar_activity
		WHERE ($1 = '' OR (ts, id) > (SELECT ts, id FROM calendar_activity WHERE id = $1::uuid))
		AND (cardinality($2::text[]) = 0 OR action = ANY($2))
		AND (after->>'channel_id' = $3 OR target_ref = $3)
		ORDER BY ts, id
		LIMIT 50`, strings.TrimSpace(cursor), textArr(types), channelID)
	if err != nil {
		return Feed{}, err
	}
	defer rows.Close()
	feed := Feed{Events: []FeedEvent{}}
	for rows.Next() {
		var ev FeedEvent
		var ts time.Time
		var payload []byte
		if err = rows.Scan(&ev.ID, &ev.Type, &ev.Actor, &ts, &ev.TargetType, &ev.TargetRef, &payload); err != nil {
			return Feed{}, err
		}
		ev.TS = stamp(ts)
		if len(payload) > 0 {
			ev.Payload = json.RawMessage(payload)
		}
		feed.Events = append(feed.Events, ev)
		feed.NextCursor = ev.ID
	}
	return feed, rows.Err()
}

// ListFlags returns flags in a window.
func (s *Service) ListFlags(ctx context.Context, channelID string, status []string, from, to time.Time) ([]Flag, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	rows, err := s.query(ctx, `
		SELECT f.id::text, COALESCE(f.calendar_item_id::text,''), COALESCE(f.occurrence_id::text,''), COALESCE(f.series_id::text,''),
			COALESCE(i.title, s.name, ''), COALESCE(i.publish_at, o.scheduled_at), f.reason, f.target_from, f.target_to,
			f.status, f.created_by, f.claimed_by, f.resolution_note
		FROM calendar_flags f
		LEFT JOIN calendar_items i ON i.id = f.calendar_item_id
		LEFT JOIN series_occurrences o ON o.id = f.occurrence_id
		LEFT JOIN series s ON s.id = COALESCE(f.series_id, o.series_id)
		WHERE (i.channel_id = $1::uuid OR s.channel_id = $1::uuid OR f.calendar_item_id IS NULL)
		AND (cardinality($2::text[]) = 0 OR f.status = ANY($2))
		AND ($3::timestamptz IS NULL OR f.created_at >= $3)
		AND ($4::timestamptz IS NULL OR f.created_at < $4)
		ORDER BY f.created_at DESC`, channelID, textArr(status), nilTime(from), nilTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanFlags(rows)
}

func scanFlags(rows pgx.Rows) ([]Flag, error) {
	out := []Flag{}
	for rows.Next() {
		flag, err := scanFlag(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, flag)
	}
	return out, rows.Err()
}

func scanFlag(row pgx.Row) (Flag, error) {
	var flag Flag
	var at, from, to *time.Time
	err := row.Scan(&flag.ID, &flag.CalendarItemID, &flag.OccurrenceID, &flag.SeriesID, &flag.ItemTitle, &at,
		&flag.Reason, &from, &to, &flag.Status, &flag.CreatedBy, &flag.ClaimedBy, &flag.ResolutionNote)
	if err != nil {
		return Flag{}, err
	}
	if at != nil {
		flag.PublishAt = stamp(*at)
	}
	if from != nil {
		flag.targetFrom = *from
		flag.TargetFrom = stamp(*from)
	}
	if to != nil {
		flag.targetTo = *to
		flag.TargetTo = stamp(*to)
	}
	return flag, nil
}

func (s *Service) flagByID(ctx context.Context, id string) (Flag, error) {
	return scanFlag(s.row(ctx, `
		SELECT f.id::text, COALESCE(f.calendar_item_id::text,''), COALESCE(f.occurrence_id::text,''), COALESCE(f.series_id::text,''),
			COALESCE(i.title, s.name, ''), COALESCE(i.publish_at, o.scheduled_at), f.reason, f.target_from, f.target_to,
			f.status, f.created_by, f.claimed_by, f.resolution_note
		FROM calendar_flags f
		LEFT JOIN calendar_items i ON i.id = f.calendar_item_id
		LEFT JOIN series_occurrences o ON o.id = f.occurrence_id
		LEFT JOIN series s ON s.id = COALESCE(f.series_id, o.series_id)
		WHERE f.id = $1::uuid`, id))
}

// CreateFlag marks an item, occurrence, or series that needs to move.
func (s *Service) CreateFlag(ctx context.Context, actor Actor, itemID, occID, seriesID, reason string, from, to *time.Time) (Flag, error) {
	if itemID == "" && occID == "" && seriesID == "" {
		return Flag{}, toolerr.New("CONFLICT", "a flag needs an item, occurrence, or series")
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Flag{}, err
	}
	defer tx.Rollback(ctx)
	var id string
	err = txRow(ctx, tx, `
		INSERT INTO calendar_flags (calendar_item_id, occurrence_id, series_id, reason, target_from, target_to, created_by)
		VALUES (NULLIF($1,'')::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid, $4, $5, $6, $7)
		RETURNING id::text`, itemID, occID, seriesID, reason, from, to, actor.String()).Scan(&id)
	if err != nil {
		return Flag{}, err
	}
	channelID, _ := s.channelID(ctx, "")
	if err = s.logCh(ctx, tx, actor, "calendar.flag_created", "flag", id, reason, channelID, nil, map[string]any{"item_id": itemID, "occurrence_id": occID}); err != nil {
		return Flag{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Flag{}, err
	}
	return s.flagByID(ctx, id)
}

// ClaimFlag takes an open flag.
func (s *Service) ClaimFlag(ctx context.Context, actor Actor, flagID string) (Flag, error) {
	flag, err := s.flagByID(ctx, flagID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Flag{}, toolerr.New("CONFLICT", "flag not found")
	}
	if err != nil {
		return Flag{}, err
	}
	if flag.Status == "claimed" && flag.ClaimedBy != "" && flag.ClaimedBy != actor.String() {
		return Flag{}, toolerr.WithCurrent(toolerr.New("ALREADY_CLAIMED", "someone else claimed this flag"), flag)
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Flag{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `UPDATE calendar_flags SET status='claimed', claimed_by=$2 WHERE id=$1::uuid`, flagID, actor.String()); err != nil {
		return Flag{}, err
	}
	channelID, _ := s.channelID(ctx, "")
	if err = s.logCh(ctx, tx, actor, "calendar.flag_claimed", "flag", flagID, "", channelID, nil, map[string]any{"claimed_by": actor.String()}); err != nil {
		return Flag{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Flag{}, err
	}
	return s.flagByID(ctx, flagID)
}

// ResolveFlag closes a flag and optionally moves its item.
func (s *Service) ResolveFlag(ctx context.Context, actor Actor, flagID string, publishAt *time.Time, note string, expected *int32) (FlagResult, error) {
	flag, err := s.flagByID(ctx, flagID)
	if err != nil {
		return FlagResult{}, err
	}
	var item *Item
	if publishAt != nil && flag.CalendarItemID != "" {
		moved, err := s.Reschedule(ctx, actor, flag.CalendarItemID, *publishAt, expected)
		if err != nil {
			return FlagResult{}, err
		}
		item = &moved
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return FlagResult{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		UPDATE calendar_flags SET status='resolved', resolution_note=$2, resolved_at=now() WHERE id=$1::uuid`, flagID, note); err != nil {
		return FlagResult{}, err
	}
	channelID, _ := s.channelID(ctx, "")
	if err = s.logCh(ctx, tx, actor, "calendar.flag_resolved", "flag", flagID, note, channelID, nil, map[string]any{"note": note}); err != nil {
		return FlagResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return FlagResult{}, err
	}
	flag, err = s.flagByID(ctx, flagID)
	if err != nil {
		return FlagResult{}, err
	}
	return FlagResult{Flag: flag, CalendarItem: item}, nil
}

// DismissFlag closes a flag without moving anything.
func (s *Service) DismissFlag(ctx context.Context, actor Actor, flagID, reason string) (Flag, error) {
	tx, err := s.begin(ctx)
	if err != nil {
		return Flag{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		UPDATE calendar_flags SET status='dismissed', resolution_note=$2, resolved_at=now() WHERE id=$1::uuid`, flagID, reason); err != nil {
		return Flag{}, err
	}
	channelID, _ := s.channelID(ctx, "")
	if err = s.logCh(ctx, tx, actor, "calendar.flag_dismissed", "flag", flagID, reason, channelID, nil, nil); err != nil {
		return Flag{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Flag{}, err
	}
	return s.flagByID(ctx, flagID)
}

// ListFeedback returns threads, newest first, with replies nested.
func (s *Service) ListFeedback(ctx context.Context, channelID, targetType, targetRef string, status []string, since time.Time) ([]Feedback, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	rows, err := s.query(ctx, `
		SELECT id::text, target_type, target_ref, author, body, status, created_at, COALESCE(parent_id::text,'')
		FROM calendar_feedback
		WHERE channel_id = $1::uuid
		AND ($2 = '' OR target_type = $2)
		AND ($3 = '' OR target_ref = $3)
		AND (cardinality($4::text[]) = 0 OR status = ANY($4))
		AND ($5::timestamptz IS NULL OR created_at >= $5)
		ORDER BY created_at`, channelID, targetType, targetRef, textArr(status), nilTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []Feedback
	for rows.Next() {
		var row Feedback
		var at time.Time
		if err = rows.Scan(&row.ID, &row.TargetType, &row.TargetRef, &row.Author, &row.Body, &row.Status, &at, &row.ParentID); err != nil {
			return nil, err
		}
		row.CreatedAt = stamp(at)
		all = append(all, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	byParent := map[string][]Feedback{}
	var roots []Feedback
	for _, row := range all {
		if row.ParentID == "" {
			roots = append(roots, row)
			continue
		}
		byParent[row.ParentID] = append(byParent[row.ParentID], row)
	}
	for i := range roots {
		roots[i].Replies = byParent[roots[i].ID]
	}
	if roots == nil {
		roots = []Feedback{}
	}
	return roots, nil
}

// CreateFeedback starts a thread or, with parent_id, replies.
func (s *Service) CreateFeedback(ctx context.Context, actor Actor, channelID, targetType, targetRef, body, parentID string) (Feedback, error) {
	if parentID != "" {
		return s.ReplyFeedback(ctx, actor, parentID, body)
	}
	return s.insertFeedback(ctx, actor, channelID, targetType, targetRef, body, "", "feedback.created")
}

// ReplyFeedback adds a note under a thread.
func (s *Service) ReplyFeedback(ctx context.Context, actor Actor, feedbackID, body string) (Feedback, error) {
	parent, err := s.feedbackByID(ctx, feedbackID)
	if err != nil {
		return Feedback{}, err
	}
	channelID, _ := s.channelID(ctx, "")
	return s.insertFeedback(ctx, actor, channelID, parent.TargetType, parent.TargetRef, body, parent.ID, "feedback.replied")
}

func (s *Service) insertFeedback(ctx context.Context, actor Actor, channelID, targetType, targetRef, body, parentID, action string) (Feedback, error) {
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return Feedback{}, err
	}
	if strings.TrimSpace(body) == "" {
		return Feedback{}, toolerr.New("CONFLICT", "feedback needs a body")
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Feedback{}, err
	}
	defer tx.Rollback(ctx)
	var id string
	err = txRow(ctx, tx, `
		INSERT INTO calendar_feedback (target_type, target_ref, channel_id, author, body, parent_id)
		VALUES ($1,$2,$3::uuid,$4,$5,NULLIF($6,'')::uuid) RETURNING id::text`,
		targetType, targetRef, channelID, actor.String(), body, parentID).Scan(&id)
	if err != nil {
		return Feedback{}, err
	}
	if err = s.logCh(ctx, tx, actor, action, targetType, targetRef, body, channelID, nil, map[string]any{"feedback_id": id}); err != nil {
		return Feedback{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Feedback{}, err
	}
	return s.feedbackByID(ctx, id)
}

// AckFeedback marks a thread seen.
func (s *Service) AckFeedback(ctx context.Context, actor Actor, feedbackID string) (Feedback, error) {
	tx, err := s.begin(ctx)
	if err != nil {
		return Feedback{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		UPDATE calendar_feedback SET status='acked', acked_by = acked_by || ARRAY[$2]::text[]
		WHERE id=$1::uuid AND NOT ($2 = ANY(acked_by))`, feedbackID, actor.String()); err != nil {
		return Feedback{}, err
	}
	channelID, _ := s.channelID(ctx, "")
	if err = s.logCh(ctx, tx, actor, "feedback.acked", "feedback", feedbackID, "", channelID, nil, nil); err != nil {
		return Feedback{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Feedback{}, err
	}
	return s.feedbackByID(ctx, feedbackID)
}

// ResolveFeedback closes a thread. Agents can close only threads they opened.
func (s *Service) ResolveFeedback(ctx context.Context, actor Actor, feedbackID, note string) (Feedback, error) {
	row, err := s.feedbackByID(ctx, feedbackID)
	if err != nil {
		return Feedback{}, err
	}
	root := row
	if row.ParentID != "" {
		root, err = s.feedbackByID(ctx, row.ParentID)
		if err != nil {
			return Feedback{}, err
		}
	}
	if actor.IsAgent() && root.Author != actor.String() {
		return Feedback{}, toolerr.New("FORBIDDEN", "an agent can resolve only a thread it opened")
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Feedback{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `UPDATE calendar_feedback SET status='resolved' WHERE id=$1::uuid OR parent_id=$1::uuid`, root.ID); err != nil {
		return Feedback{}, err
	}
	channelID, _ := s.channelID(ctx, "")
	if err = s.logCh(ctx, tx, actor, "feedback.resolved", "feedback", root.ID, note, channelID, nil, map[string]any{"note": note}); err != nil {
		return Feedback{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Feedback{}, err
	}
	return s.feedbackByID(ctx, feedbackID)
}

func (s *Service) feedbackByID(ctx context.Context, id string) (Feedback, error) {
	var row Feedback
	var at time.Time
	err := s.row(ctx, `
		SELECT id::text, target_type, target_ref, author, body, status, created_at, COALESCE(parent_id::text,'')
		FROM calendar_feedback WHERE id=$1::uuid`, id).Scan(&row.ID, &row.TargetType, &row.TargetRef, &row.Author, &row.Body, &row.Status, &at, &row.ParentID)
	if err != nil {
		return Feedback{}, err
	}
	row.CreatedAt = stamp(at)
	return row, nil
}

// Activity lists the append-only log.
func (s *Service) Activity(ctx context.Context, channelID, actor, targetRef string, from, to time.Time, limit int) ([]ActivityEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	rows, err := s.query(ctx, `
		SELECT ts, actor, action, target_type, target_ref, before, after, note
		FROM calendar_activity
		WHERE (after->>'channel_id' = $1 OR target_ref = $1 OR $1 = '')
		AND ($2 = '' OR actor = $2)
		AND ($3 = '' OR target_ref = $3)
		AND ($4::timestamptz IS NULL OR ts >= $4)
		AND ($5::timestamptz IS NULL OR ts < $5)
		ORDER BY ts DESC LIMIT $6`, channelID, actor, targetRef, nilTime(from), nilTime(to), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActivityEntry{}
	for rows.Next() {
		var row ActivityEntry
		var ts time.Time
		var before, after []byte
		if err = rows.Scan(&ts, &row.Actor, &row.Action, &row.TargetType, &row.TargetRef, &before, &after, &row.Note); err != nil {
			return nil, err
		}
		row.TS = stamp(ts)
		if len(before) > 0 {
			row.Before = json.RawMessage(before)
		}
		if len(after) > 0 {
			row.After = json.RawMessage(after)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
