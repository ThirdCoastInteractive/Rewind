package calendar

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/toolerr"
)

// AssignProject plans an approved project into a slot. It does not upload.
func (s *Service) AssignProject(ctx context.Context, actor Actor, projectID string, publishAt time.Time, force bool, expected *int32) (Item, error) {
	channelID, err := s.channelID(ctx, "")
	if err != nil {
		return Item{}, err
	}
	meta, err := s.projectMeta(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, toolerr.New("NOT_APPROVED", "project is not ready to upload")
	}
	if err != nil {
		return Item{}, err
	}
	if meta.review != "upload" {
		return Item{}, toolerr.New("NOT_APPROVED", "project is not marked upload")
	}
	hit, blocked, err := s.blockingOverlap(ctx, projectID)
	if err != nil {
		return Item{}, err
	}
	dup := ""
	if blocked {
		dup = hit.ProjectID
		if !allowDuplicateForce(actor, force) {
			return Item{}, toolerr.WithCurrent(toolerr.New("DUPLICATE", "overlaps a posted upload"), duplicateDetail(hit))
		}
	}
	if err = s.refuseSlot(ctx, channelID, publishAt, meta.kind); err != nil {
		return Item{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Item{}, err
	}
	defer tx.Rollback(ctx)
	existing, err := s.itemByProject(ctx, projectID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Item{}, err
	}
	if existing.ID != "" {
		if hold, held := assignHold(existing, publishAt); held {
			return hold, nil
		}
		if err = refuseMove(actor, existing); err != nil {
			return Item{}, err
		}
		if err = versionErr(actor, existing.Version, expected, existing); err != nil {
			return Item{}, err
		}
	}
	if err = s.displace(ctx, tx, actor, channelID, "", publishAt); err != nil {
		return Item{}, err
	}
	pinned := any(nil)
	if !actor.IsAgent() {
		pinned = publishAt
	}
	var id string
	if existing.ID == "" {
		err = txRow(ctx, tx, `
			INSERT INTO calendar_items (channel_id, project_id, kind, show_id, title, thumbnail_url, status, publish_at, duplicate_of, last_moved_by, human_pinned_publish_at)
			VALUES ($1::uuid,$2::uuid,$3,NULLIF($4,'')::uuid,$5,$6,'planned',$7,NULLIF($8,'')::uuid,$9,$10)
			RETURNING id::text`,
			channelID, projectID, meta.kind, meta.showID, meta.title, meta.thumb, publishAt, dup, actor.String(), pinned).Scan(&id)
	} else {
		err = txRow(ctx, tx, `
			UPDATE calendar_items SET publish_at=$2, kind=$3, show_id=COALESCE(NULLIF($4,'')::uuid, show_id), title=$5,
				thumbnail_url=$6, duplicate_of=NULLIF($7,'')::uuid, last_moved_by=$8, status='planned',
				human_pinned_publish_at=COALESCE($9, human_pinned_publish_at), version=version+1, updated_at=now()
			WHERE id=$1::uuid RETURNING id::text`,
			existing.ID, publishAt, meta.kind, meta.showID, meta.title, meta.thumb, dup, actor.String(), pinned).Scan(&id)
	}
	if err != nil {
		return Item{}, err
	}
	if err = s.logCh(ctx, tx, actor, "calendar.item_moved", "item", id, "", channelID, nil, map[string]any{"project_id": projectID, "publish_at": stamp(publishAt)}); err != nil {
		return Item{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Item{}, err
	}
	item, err := s.itemByID(ctx, id)
	if err != nil {
		return Item{}, err
	}
	return scheduledHold(item, "stop", false), nil
}

// allowDuplicateForce reports whether this actor may assign over a blocking overlap.
// A person may pass force. An agent force flag is ignored.
func allowDuplicateForce(actor Actor, force bool) bool {
	return force && !actor.IsAgent()
}

// assignHold reports an item that already has a time. The same minute does not
// write. A different minute waits for reschedule_item.
func assignHold(existing Item, publishAt time.Time) (Item, bool) {
	if existing.ID == "" || existing.publishAt.IsZero() {
		return existing, false
	}
	if sameMinute(existing.publishAt, publishAt) {
		return scheduledHold(existing, "stop", true), true
	}
	return scheduledHold(existing, "reschedule_item", false), true
}

func scheduledHold(item Item, action string, unchanged bool) Item {
	item.State = "scheduled_in_rewind"
	item.AllowedAction = action
	item.Retryable = falsePtr()
	item.Unchanged = unchanged
	return item
}

func falsePtr() *bool {
	v := false
	return &v
}

// Reschedule moves a planned item.
func (s *Service) Reschedule(ctx context.Context, actor Actor, itemID string, publishAt time.Time, expected *int32) (Item, error) {
	item, err := s.itemByID(ctx, itemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, toolerr.New("CONFLICT", "calendar item not found")
	}
	if err != nil {
		return Item{}, err
	}
	if err = refuseMove(actor, item); err != nil {
		return Item{}, err
	}
	if err = versionErr(actor, item.Version, expected, item); err != nil {
		return Item{}, err
	}
	channelID, err := s.channelOfItem(ctx, itemID)
	if err != nil {
		return Item{}, err
	}
	if err = s.refuseSlot(ctx, channelID, publishAt, item.Kind); err != nil {
		return Item{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Item{}, err
	}
	defer tx.Rollback(ctx)
	if err = s.displace(ctx, tx, actor, channelID, itemID, publishAt); err != nil {
		return Item{}, err
	}
	pinned := any(nil)
	if !actor.IsAgent() {
		pinned = publishAt
	}
	if err = txExec(ctx, tx, `
		UPDATE calendar_items SET publish_at=$2, last_moved_by=$3,
			human_pinned_publish_at=COALESCE($4, human_pinned_publish_at), version=version+1, updated_at=now()
		WHERE id=$1::uuid`, itemID, publishAt, actor.String(), pinned); err != nil {
		return Item{}, err
	}
	if err = s.logCh(ctx, tx, actor, "calendar.item_moved", "item", itemID, "", channelID, map[string]any{"publish_at": item.PublishAt}, map[string]any{"publish_at": stamp(publishAt)}); err != nil {
		return Item{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Item{}, err
	}
	moved, err := s.itemByID(ctx, itemID)
	if err != nil {
		return Item{}, err
	}
	return scheduledHold(moved, "stop", false), nil
}

// Unassign drops a planned slot hold.
func (s *Service) Unassign(ctx context.Context, actor Actor, itemID string, expected *int32) error {
	item, err := s.itemByID(ctx, itemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return toolerr.New("CONFLICT", "calendar item not found")
	}
	if err != nil {
		return err
	}
	if item.Status != "planned" || item.Locked {
		return toolerr.WithCurrent(toolerr.New("LOCKED", "published or scheduled items stay put"), item)
	}
	if actor.IsAgent() && item.HumanLocked {
		return toolerr.WithCurrent(toolerr.New("HUMAN_LOCKED", "a person locked this item"), item)
	}
	if err = versionErr(actor, item.Version, expected, item); err != nil {
		return err
	}
	channelID, err := s.channelOfItem(ctx, itemID)
	if err != nil {
		return err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `DELETE FROM calendar_items WHERE id=$1::uuid AND status='planned'`, itemID); err != nil {
		return err
	}
	if err = s.logCh(ctx, tx, actor, "calendar.item_moved", "item", itemID, "unassign", channelID, item, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetCadence replaces the channel rules. People only.
func (s *Service) SetCadence(ctx context.Context, actor Actor, channelID string, rules []CadenceRule) ([]CadenceRule, error) {
	if err := denyAgent(actor); err != nil {
		return nil, err
	}
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return nil, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `DELETE FROM cadence_rules WHERE channel_id=$1::uuid`, channelID); err != nil {
		return nil, err
	}
	for _, rule := range rules {
		enabled := true
		if rule.Enabled != nil {
			enabled = *rule.Enabled
		}
		days := make([]int32, 0, len(rule.DaysOfWeek))
		for _, d := range rule.DaysOfWeek {
			days = append(days, int32(d))
		}
		if rule.IntervalMin == 0 {
			rule.IntervalMin = 60
		}
		if rule.IntervalMaxMin == 0 {
			rule.IntervalMaxMin = rule.IntervalMin
		}
		if err = txExec(ctx, tx, `
			INSERT INTO cadence_rules (channel_id, kind, days_of_week, start_time, end_time, interval_min, interval_max_min, fixed_times, enabled)
			VALUES ($1::uuid,$2,$3,$4::time,$5::time,$6,$7,$8::time[],$9)`,
			channelID, rule.Kind, days, clockOr(rule.StartTime, "08:00"), clockOr(rule.EndTime, "23:00"),
			rule.IntervalMin, rule.IntervalMaxMin, clockList(rule.FixedTimes), enabled); err != nil {
			return nil, err
		}
	}
	if err = s.logCh(ctx, tx, actor, "calendar.item_moved", "channel", channelID, "cadence", channelID, nil, map[string]any{"rules": len(rules)}); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.Cadence(ctx, channelID)
}

// SetItemLock sets or clears the human lock. Agents cannot.
func (s *Service) SetItemLock(ctx context.Context, actor Actor, itemID string, locked bool, reason string, expected *int32) (Item, error) {
	if err := denyAgent(actor); err != nil {
		return Item{}, err
	}
	item, err := s.itemByID(ctx, itemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, toolerr.New("CONFLICT", "calendar item not found")
	}
	if err != nil {
		return Item{}, err
	}
	if err = versionErr(actor, item.Version, expected, item); err != nil {
		return Item{}, err
	}
	channelID, err := s.channelOfItem(ctx, itemID)
	if err != nil {
		return Item{}, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return Item{}, err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		UPDATE calendar_items SET human_locked=$2, locked_by=CASE WHEN $2 THEN $3 ELSE '' END,
			lock_reason=CASE WHEN $2 THEN $4 ELSE '' END, locked_at=CASE WHEN $2 THEN now() ELSE NULL END,
			version=version+1, updated_at=now()
		WHERE id=$1::uuid`, itemID, locked, actor.String(), reason); err != nil {
		return Item{}, err
	}
	action := "calendar.item_locked"
	if !locked {
		action = "calendar.item_unlocked"
	}
	if err = s.logCh(ctx, tx, actor, action, "item", itemID, reason, channelID, map[string]any{"human_locked": item.HumanLocked}, map[string]any{"human_locked": locked}); err != nil {
		return Item{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Item{}, err
	}
	return s.itemByID(ctx, itemID)
}

// SetSlotLock reserves or releases a window. Agents cannot.
func (s *Service) SetSlotLock(ctx context.Context, actor Actor, channelID string, start, end time.Time, kind string, locked bool, reason string) (SlotLock, error) {
	if err := denyAgent(actor); err != nil {
		return SlotLock{}, err
	}
	channelID, err := s.channelID(ctx, channelID)
	if err != nil {
		return SlotLock{}, err
	}
	if !end.After(start) {
		return SlotLock{}, toolerr.New("CONFLICT", "lock end must be after start")
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return SlotLock{}, err
	}
	defer tx.Rollback(ctx)
	var lock SlotLock
	if locked {
		err = txRow(ctx, tx, `
			INSERT INTO slot_locks (channel_id, start_at, end_at, kind, reason, created_by)
			VALUES ($1::uuid,$2,$3,NULLIF($4,''),$5,$6)
			RETURNING id::text, channel_id::text, start_at, end_at, COALESCE(kind,''), reason, created_by`,
			channelID, start, end, kind, reason, actor.String()).Scan(&lock.ID, &lock.ChannelID, &lock.start, &lock.end, &lock.Kind, &lock.Reason, &lock.CreatedBy)
		if err != nil {
			return SlotLock{}, err
		}
		if err = s.logCh(ctx, tx, actor, "calendar.slot_locked", "slot", lock.ID, reason, channelID, nil, map[string]any{"start": stamp(start), "end": stamp(end), "kind": kind}); err != nil {
			return SlotLock{}, err
		}
	} else {
		err = txRow(ctx, tx, `
			DELETE FROM slot_locks WHERE channel_id=$1::uuid AND start_at=$2 AND end_at=$3 AND COALESCE(kind,'')=COALESCE($4,'')
			RETURNING id::text, channel_id::text, start_at, end_at, COALESCE(kind,''), reason, created_by`,
			channelID, start, end, kind).Scan(&lock.ID, &lock.ChannelID, &lock.start, &lock.end, &lock.Kind, &lock.Reason, &lock.CreatedBy)
		if errors.Is(err, pgx.ErrNoRows) {
			lock = SlotLock{ChannelID: channelID, start: start, end: end, Kind: kind}
			err = nil
		}
		if err != nil {
			return SlotLock{}, err
		}
		if err = s.logCh(ctx, tx, actor, "calendar.slot_unlocked", "slot", lock.ID, reason, channelID, nil, map[string]any{"start": stamp(start), "end": stamp(end)}); err != nil {
			return SlotLock{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return SlotLock{}, err
	}
	lock.Start, lock.End = stamp(lock.start), stamp(lock.end)
	return lock, nil
}

func (s *Service) logCh(ctx context.Context, tx pgx.Tx, actor Actor, action, targetType, targetRef, note, channel string, before, after any) error {
	payload := map[string]any{}
	if after != nil {
		payload["value"] = after
	}
	if channel != "" {
		payload["channel_id"] = channel
	}
	return s.log(ctx, tx, actor, action, targetType, targetRef, note, before, payload)
}

func refuseMove(actor Actor, item Item) error {
	if item.Locked || item.Status == "scheduled" || item.Status == "published" || item.YouTubeVideoID != "" {
		return toolerr.WithCurrent(toolerr.New("LOCKED", "published or scheduled items stay put"), item)
	}
	if actor.IsAgent() && item.HumanLocked {
		return toolerr.WithCurrent(toolerr.New("HUMAN_LOCKED", "a person locked this item"), item)
	}
	if actor.IsAgent() && item.HumanPinned {
		return toolerr.WithCurrent(toolerr.New("HUMAN_PINNED", "a person pinned this time"), item)
	}
	return nil
}

func (s *Service) refuseSlot(ctx context.Context, channelID string, at time.Time, kind string) error {
	locks, err := s.slotLocks(ctx, channelID, at.Add(-time.Minute), at.Add(time.Minute))
	if err != nil {
		return err
	}
	if lockedAt(locks, at, kind) {
		return toolerr.New("SLOT_LOCKED", "that window is locked")
	}
	return nil
}

func (s *Service) displace(ctx context.Context, tx pgx.Tx, actor Actor, channelID, keepID string, at time.Time) error {
	if actor.IsAgent() {
		var id string
		err := txRow(ctx, tx, `
			SELECT id::text FROM calendar_items
			WHERE channel_id=$1::uuid AND status <> 'failed' AND publish_at IS NOT NULL
			AND date_trunc('minute', publish_at AT TIME ZONE 'America/Chicago') = date_trunc('minute', $2::timestamptz AT TIME ZONE 'America/Chicago')
			AND id <> COALESCE(NULLIF($3,'')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
			LIMIT 1`, channelID, at, keepID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return toolerr.New("SLOT_TAKEN", "that minute is taken")
	}
	rows, err := txQuery(ctx, tx, `
		SELECT id::text, status, last_moved_by FROM calendar_items
		WHERE channel_id=$1::uuid AND status <> 'failed' AND publish_at IS NOT NULL
		AND date_trunc('minute', publish_at AT TIME ZONE 'America/Chicago') = date_trunc('minute', $2::timestamptz AT TIME ZONE 'America/Chicago')
		AND id <> COALESCE(NULLIF($3,'')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)`, channelID, at, keepID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type occ struct{ id, status, by string }
	var hits []occ
	for rows.Next() {
		var row occ
		if err = rows.Scan(&row.id, &row.status, &row.by); err != nil {
			return err
		}
		hits = append(hits, row)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, hit := range hits {
		if hit.status != "planned" || !strings.HasPrefix(hit.by, "agent:") {
			return toolerr.New("SLOT_TAKEN", "that minute is taken")
		}
	}
	for _, hit := range hits {
		if err = txExec(ctx, tx, `
			UPDATE calendar_items SET status='planned', publish_at=NULL, last_moved_by=$2, version=version+1, updated_at=now()
			WHERE id=$1::uuid`, hit.id, actor.String()); err != nil {
			return err
		}
		if err = s.logCh(ctx, tx, actor, "calendar.item_displaced", "item", hit.id, "", channelID, nil, map[string]any{"publish_at": nil}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) channelOfItem(ctx context.Context, itemID string) (string, error) {
	var id string
	err := s.row(ctx, `SELECT channel_id::text FROM calendar_items WHERE id=$1::uuid`, itemID).Scan(&id)
	return id, err
}

func clockOr(v, defaultClock string) string {
	if strings.TrimSpace(v) == "" {
		return defaultClock
	}
	return formatClock(v)
}

func clockList(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if strings.TrimSpace(v) == "" {
			continue
		}
		out = append(out, formatClock(v))
	}
	if len(out) == 0 {
		return []string{}
	}
	return out
}
