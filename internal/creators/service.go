package creators

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/channelid"
	"thirdcoast.systems/rewind/internal/db"
)

const resetOperationKey = "creator-groupings-reset-v1"

var (
	// ErrStaleSelection indicates a saved channel or group snapshot no longer matches current state.
	ErrStaleSelection = errors.New("stale selection; refresh and try again")
	// ErrValidation indicates invalid grouping input.
	ErrValidation = errors.New("invalid creator grouping request")
)

// Service owns creator grouping reads and atomic mutations.
type Service struct{ database *db.DatabaseConnection }

// New returns a grouping service backed by the application database.
func New(dbc *db.DatabaseConnection) *Service { return &Service{database: dbc} }

func parseUUID(value, label string) (pgtype.UUID, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(value))
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("%w: %s must be a UUID", ErrValidation, label)
	}
	return pgtype.UUID{Bytes: [16]byte(parsed), Valid: true}, nil
}

func uuidString(value pgtype.UUID) string {
	if !value.Valid {
		return ""
	}
	return uuid.UUID(value.Bytes).String()
}

func timestamp(value pgtype.Timestamptz) string {
	if !value.Valid {
		return ""
	}
	return value.Time.UTC().Format(time.RFC3339Nano)
}

func expectedTimestamp(value string, label string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %s timestamp is required", ErrValidation, label)
	}
	return parsed.UTC(), nil
}

func sameTimestamp(actual, expected string) bool {
	a, errA := time.Parse(time.RFC3339Nano, actual)
	e, errE := time.Parse(time.RFC3339Nano, expected)
	return errA == nil && errE == nil && a.Equal(e)
}

func channelFromSnapshot(id pgtype.UUID, creatorID, name, storedName, metadataChannelName, metadataUploaderName, platform, handle, url string, updated pgtype.Timestamptz, videos, duration, size int64) Channel {
	presentation := channelid.Present(platform, name, handle, url)
	if presentation.Name == "" {
		for _, candidate := range []string{metadataChannelName, metadataUploaderName} {
			if recovered := channelid.Present(presentation.Platform, candidate, handle, url); recovered.Name != "" {
				presentation = channelid.Present(recovered.Platform, recovered.Name, handle, url)
				break
			}
		}
	}
	storedOwnerName := channelid.Present(presentation.Platform, storedName, handle, url).Name != ""
	groupable := presentation.Groupable
	if presentation.Platform == "other" && !storedOwnerName {
		groupable = false
		presentation.Name = ""
	}
	if presentation.Platform == "reddit" && !storedOwnerName {
		profileEvidence := channelid.Present(presentation.Platform, "", handle, url).Groupable
		if !profileEvidence {
			groupable = false
			presentation.Name = ""
		}
	}
	return Channel{ID: uuidString(id), CreatorID: creatorID, Name: presentation.Name, Platform: presentation.Platform, Handle: presentation.Handle, URL: url, UpdatedAt: timestamp(updated), Groupable: groupable, VideoCount: videos, TotalDurationSeconds: duration, TotalSizeBytes: size}
}
func channelFromList(row *db.ListCreatorChannelSnapshotsRow) Channel {
	return channelFromSnapshot(row.ID, row.CreatorID, row.Name, row.StoredName, row.MetadataChannelName, row.MetadataUploaderName, row.Platform, row.Handle, row.URL, row.UpdatedAt, row.VideoCount, row.TotalDurationSeconds, row.TotalSizeBytes)
}
func channelFromLocked(row *db.GetCreatorChannelsForUpdateRow) Channel {
	return channelFromSnapshot(row.ID, row.CreatorID, row.Name, row.StoredName, row.MetadataChannelName, row.MetadataUploaderName, row.Platform, row.Handle, row.URL, row.UpdatedAt, row.VideoCount, row.TotalDurationSeconds, row.TotalSizeBytes)
}
func channelFromSingle(row *db.GetCreatorChannelSnapshotRow) Channel {
	return channelFromSnapshot(row.ID, row.CreatorID, row.Name, row.StoredName, row.MetadataChannelName, row.MetadataUploaderName, row.Platform, row.Handle, row.URL, row.UpdatedAt, row.VideoCount, row.TotalDurationSeconds, row.TotalSizeBytes)
}
func channelFromUploader(row *db.LookupCreatorChannelsByUploaderRow) Channel {
	return channelFromSnapshot(row.ID, row.CreatorID, row.Name, row.StoredName, row.MetadataChannelName, row.MetadataUploaderName, row.Platform, row.Handle, row.URL, row.UpdatedAt, row.VideoCount, row.TotalDurationSeconds, row.TotalSizeBytes)
}

// Channels returns a snapshot of every existing channel, including channels with no videos.
func (s *Service) Channels(ctx context.Context) ([]Channel, error) {
	return s.ChannelsWithQueries(ctx, s.database.Queries(ctx))
}

// ChannelsWithQueries reads channel snapshots through a caller-supplied query handle, including one bound to a transaction.
func (s *Service) ChannelsWithQueries(ctx context.Context, q *db.Queries) ([]Channel, error) {
	rows, err := q.ListCreatorChannelSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	channels := make([]Channel, 0, len(rows))
	for _, row := range rows {
		channels = append(channels, channelFromList(row))
	}
	return channels, nil
}

// ChannelByID returns one channel snapshot with UUID-linked video statistics.
func (s *Service) ChannelByID(ctx context.Context, id string) (Channel, error) {
	parsed, err := parseUUID(id, "channel id")
	if err != nil {
		return Channel{}, err
	}
	row, err := s.database.Queries(ctx).GetCreatorChannelSnapshot(ctx, parsed)
	if err != nil {
		return Channel{}, fmt.Errorf("channel %s: %w", id, err)
	}
	return channelFromSingle(row), nil
}

// LookupChannelsByUploader returns exact case-insensitive uploader matches for legacy references.
func (s *Service) LookupChannelsByUploader(ctx context.Context, name string) ([]Channel, error) {
	rows, err := s.database.Queries(ctx).LookupCreatorChannelsByUploader(ctx, strings.TrimSpace(name))
	if err != nil {
		return nil, err
	}
	channels := make([]Channel, 0, len(rows))
	for _, row := range rows {
		channels = append(channels, channelFromUploader(row))
	}
	return channels, nil
}

// List returns the requested page, all active destination groups, and all channel snapshots.
func (s *Service) List(ctx context.Context, options ListOptions) (Page, error) {
	options.Kind = strings.ToLower(strings.TrimSpace(options.Kind))
	if options.Kind == "" {
		options.Kind = "all"
	}
	if options.Kind != "all" && options.Kind != "standalone" && options.Kind != "grouped" {
		return Page{}, fmt.Errorf("%w: kind must be all, standalone, or grouped", ErrValidation)
	}
	options.Sort = strings.ToLower(strings.TrimSpace(options.Sort))
	if options.Sort == "" {
		options.Sort = "videos"
	}
	if options.Sort != "name" && options.Sort != "videos" && options.Sort != "storage" {
		return Page{}, fmt.Errorf("%w: sort must be name, videos, or storage", ErrValidation)
	}
	if options.Page < 1 {
		options.Page = 1
	}
	tx, err := s.database.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	channels, err := s.ChannelsWithQueries(ctx, q)
	if err != nil {
		return Page{}, err
	}
	groupsDB, err := q.ListActiveCreatorGroups(ctx)
	if err != nil {
		return Page{}, err
	}
	byCreator := make(map[string][]Channel)
	for _, channel := range channels {
		if channel.CreatorID != "" {
			byCreator[channel.CreatorID] = append(byCreator[channel.CreatorID], channel)
		}
	}
	groups := make([]Entry, 0, len(groupsDB))
	activeGroupIDs := make(map[string]bool, len(groupsDB))
	for _, row := range groupsDB {
		id := uuidString(row.ID)
		members := make([]Channel, 0, len(byCreator[id]))
		var videos, duration, size int64
		for _, member := range byCreator[id] {
			members = append(members, member)
			videos += member.VideoCount
			duration += member.TotalDurationSeconds
			size += member.TotalSizeBytes
		}
		activeGroupIDs[id] = true
		groups = append(groups, Entry{Kind: "creator", ID: id, Name: row.Name, UpdatedAt: timestamp(row.UpdatedAt), Channels: members, VideoCount: videos, TotalDurationSeconds: duration, TotalSizeBytes: size})
	}
	entries := make([]Entry, 0, len(groups)+len(channels))
	matches := func(values ...string) bool {
		if strings.TrimSpace(options.Query) == "" {
			return true
		}
		for _, v := range values {
			if entryNameMatches(v, options.Query) {
				return true
			}
		}
		return false
	}
	if options.Kind != "grouped" {
		for _, ch := range channels {
			if ch.Groupable && (ch.CreatorID == "" || !activeGroupIDs[ch.CreatorID]) && matches(ch.Name, ch.Platform, ch.Handle, ch.URL) {
				entries = append(entries, Entry{Kind: "channel", ID: ch.ID, Name: ch.Name, UpdatedAt: ch.UpdatedAt, Channels: []Channel{ch}, VideoCount: ch.VideoCount, TotalDurationSeconds: ch.TotalDurationSeconds, TotalSizeBytes: ch.TotalSizeBytes})
			}
		}
	}
	if options.Kind != "standalone" {
		for _, group := range groups {
			matched := matches(group.Name)
			if !matched {
				for _, ch := range group.Channels {
					if matches(ch.Name, ch.Platform, ch.Handle, ch.URL) {
						matched = true
						break
					}
				}
			}
			if matched {
				entries = append(entries, group)
			}
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		switch options.Sort {
		case "videos":
			if a.VideoCount != b.VideoCount {
				return a.VideoCount > b.VideoCount
			}
		case "storage":
			if a.TotalSizeBytes != b.TotalSizeBytes {
				return a.TotalSizeBytes > b.TotalSizeBytes
			}
		}
		if (strings.TrimSpace(a.Name) == "") != (strings.TrimSpace(b.Name) == "") {
			return strings.TrimSpace(a.Name) != ""
		}
		if strings.ToLower(a.Name) != strings.ToLower(b.Name) {
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ID < b.ID
	})
	visible, total, outPage, pages := pageEntries(entries, options.Page, options.PageSize)
	options.Page = outPage
	options.PageSize = creatorPageSize(options.PageSize)
	if err := tx.Commit(ctx); err != nil {
		return Page{}, err
	}
	return Page{Entries: visible, Groups: groups, Channels: channels, Total: total, Page: options.Page, Pages: pages, Options: options}, nil
}

func normalizeSelections(selections []Selection, minimum int) ([]Selection, []pgtype.UUID, error) {
	unique := make(map[string]Selection)
	for _, selected := range selections {
		id := strings.TrimSpace(selected.ID)
		if id == "" {
			return nil, nil, fmt.Errorf("%w: selected channel id is required", ErrValidation)
		}
		if _, err := parseUUID(id, "channel id"); err != nil {
			return nil, nil, err
		}
		if _, err := expectedTimestamp(selected.UpdatedAt, "channel"); err != nil {
			return nil, nil, err
		}
		selected.ID = strings.ToLower(id)
		selected.CreatorID = strings.ToLower(strings.TrimSpace(selected.CreatorID))
		if selected.CreatorID != "" {
			if _, err := parseUUID(selected.CreatorID, "creator id"); err != nil {
				return nil, nil, err
			}
		}
		if prior, ok := unique[selected.ID]; ok {
			if prior.CreatorID != selected.CreatorID || !sameTimestamp(prior.UpdatedAt, selected.UpdatedAt) {
				return nil, nil, fmt.Errorf("%w: conflicting snapshots for channel %s", ErrValidation, id)
			}
			continue
		}
		unique[selected.ID] = selected
	}
	if len(unique) < minimum {
		return nil, nil, fmt.Errorf("%w: select at least %d channel(s)", ErrValidation, minimum)
	}
	result := make([]Selection, 0, len(unique))
	ids := make([]pgtype.UUID, 0, len(unique))
	for _, s := range unique {
		id, _ := parseUUID(s.ID, "channel id")
		result = append(result, s)
		ids = append(ids, id)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	sort.Slice(ids, func(i, j int) bool { return uuidString(ids[i]) < uuidString(ids[j]) })
	return result, ids, nil
}

func (s *Service) loadSelected(ctx context.Context, q *db.Queries, selections []Selection, ids []pgtype.UUID, requireGroupable bool) ([]Channel, error) {
	rows, err := q.GetCreatorChannelsForUpdate(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]Channel, len(rows))
	for _, r := range rows {
		c := channelFromLocked(r)
		byID[c.ID] = c
	}
	current := make([]Channel, 0, len(selections))
	for _, expected := range selections {
		actual, ok := byID[expected.ID]
		if !ok || actual.CreatorID != expected.CreatorID || !sameTimestamp(actual.UpdatedAt, expected.UpdatedAt) {
			return nil, fmt.Errorf("%w: channel %s changed or was removed", ErrStaleSelection, expected.ID)
		}
		if requireGroupable && !actual.Groupable {
			return nil, fmt.Errorf("%w: channel %s has no verified account identity", ErrValidation, expected.ID)
		}
		current = append(current, actual)
	}
	return current, nil
}

func validateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 200 {
		return "", fmt.Errorf("%w: name must contain 1 to 200 characters", ErrValidation)
	}
	return name, nil
}

// Preview validates snapshots and returns the resulting group membership without changing data.
func (s *Service) Preview(ctx context.Context, input CombineInput) (Preview, error) {
	existing := strings.TrimSpace(input.CreatorID) != ""
	name := strings.TrimSpace(input.Name)
	var err error
	if !existing {
		name, err = validateName(name)
		if err != nil {
			return Preview{}, err
		}
	}
	minimum := 0
	if existing {
		minimum = 1
	}
	selections, ids, err := normalizeSelections(input.Channels, minimum)
	if err != nil {
		return Preview{}, err
	}
	q, tx, err := beginLocked(ctx, s.database)
	if err != nil {
		return Preview{}, err
	}
	defer tx.Rollback(ctx)
	selected, err := s.loadSelected(ctx, q, selections, ids, true)
	if err != nil {
		return Preview{}, err
	}
	result := make([]Channel, 0, len(selected))
	creatorID := ""
	if strings.TrimSpace(input.CreatorID) != "" {
		parsed, e := parseUUID(input.CreatorID, "creator id")
		if e != nil {
			return Preview{}, e
		}
		target, e := q.GetCreatorForUpdate(ctx, parsed)
		if e != nil {
			return Preview{}, fmt.Errorf("%w: target group changed or was removed", ErrStaleSelection)
		}
		if !sameTimestamp(timestamp(target.UpdatedAt), input.TargetUpdatedAt) {
			return Preview{}, fmt.Errorf("%w: target group changed", ErrStaleSelection)
		}
		creatorID = uuidString(target.ID)
		name = target.Name
		channels, e := s.ChannelsWithQueries(ctx, q)
		if e != nil {
			return Preview{}, e
		}
		selectedIDs := map[string]bool{}
		for _, ch := range selected {
			selectedIDs[ch.ID] = true
		}
		for _, ch := range channels {
			if ch.CreatorID == creatorID && !selectedIDs[ch.ID] {
				result = append(result, ch)
			}
		}
	}
	for _, ch := range selected {
		ch.CreatorID = creatorID
		result = append(result, ch)
	}
	return Preview{Selected: selected, Result: result, TargetName: name, CreatorID: creatorID}, nil
}

func beginLocked(ctx context.Context, dbc *db.DatabaseConnection) (*db.Queries, pgx.Tx, error) {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err = q.LockCreatorGroupingMutation(ctx); err != nil {
		_ = tx.Rollback(ctx)
		return nil, nil, err
	}
	return q, tx, nil
}

func assignCreatorChannel(ctx context.Context, q *db.Queries, channelID, creatorID pgtype.UUID) error {
	return q.AssignCreatorChannel(ctx, &db.AssignCreatorChannelParams{CreatorID: creatorID, ID: channelID})
}

func normalizeSources(ctx context.Context, q *db.Queries, sourceIDs map[string]bool, targetID string) error {
	ids := make([]string, 0, len(sourceIDs))
	for id := range sourceIDs {
		if id != "" && id != targetID {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		parsed, err := parseUUID(id, "creator id")
		if err != nil {
			return err
		}
		if err = q.NormalizeCreator(ctx, parsed); err != nil {
			return err
		}
	}
	return nil
}

// Combine creates a group or moves the selected channels into an existing active group.
func (s *Service) Combine(ctx context.Context, input CombineInput) (string, error) {
	existing := strings.TrimSpace(input.CreatorID) != ""
	name := strings.TrimSpace(input.Name)
	var err error
	if !existing {
		name, err = validateName(name)
		if err != nil {
			return "", err
		}
	}
	minimum := 0
	if existing {
		minimum = 1
	}
	selections, ids, err := normalizeSelections(input.Channels, minimum)
	if err != nil {
		return "", err
	}
	q, tx, err := beginLocked(ctx, s.database)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	current, err := s.loadSelected(ctx, q, selections, ids, true)
	if err != nil {
		return "", err
	}
	sourceIDs := map[string]bool{}
	for _, ch := range current {
		if ch.CreatorID != "" {
			sourceIDs[ch.CreatorID] = true
		}
	}
	var targetID string
	var targetUUID pgtype.UUID
	if existing {
		targetUUID, err = parseUUID(input.CreatorID, "creator id")
		if err != nil {
			return "", err
		}
		target, err := q.GetCreatorForUpdate(ctx, targetUUID)
		if err != nil {
			return "", fmt.Errorf("%w: target group changed or was removed", ErrStaleSelection)
		}
		if input.TargetUpdatedAt == "" || !sameTimestamp(timestamp(target.UpdatedAt), input.TargetUpdatedAt) {
			return "", fmt.Errorf("%w: target group changed", ErrStaleSelection)
		}
		targetID = uuidString(target.ID)
	} else {
		created, e := q.CreateCreatorGroup(ctx, &db.CreateCreatorGroupParams{Name: name, Notes: input.Notes})
		if e != nil {
			return "", e
		}
		targetUUID = created.ID
		targetID = uuidString(created.ID)
	}
	for _, ch := range current {
		id, _ := parseUUID(ch.ID, "channel id")
		if err = assignCreatorChannel(ctx, q, id, targetUUID); err != nil {
			return "", err
		}
	}
	if err = q.TouchCreator(ctx, targetUUID); err != nil {
		return "", err
	}
	if err = normalizeSources(ctx, q, sourceIDs, targetID); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	return targetID, nil
}

// Separate clears selected memberships and updates the affected creator groups.
func (s *Service) Separate(ctx context.Context, selectionsInput []Selection) error {
	selections, ids, err := normalizeSelections(selectionsInput, 1)
	if err != nil {
		return err
	}
	q, tx, err := beginLocked(ctx, s.database)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	current, err := s.loadSelected(ctx, q, selections, ids, false)
	if err != nil {
		return err
	}
	sources := map[string]bool{}
	for _, ch := range current {
		if ch.CreatorID != "" {
			sources[ch.CreatorID] = true
		}
		id, _ := parseUUID(ch.ID, "channel id")
		if err = q.AssignCreatorChannel(ctx, &db.AssignCreatorChannelParams{CreatorID: pgtype.UUID{}, ID: id}); err != nil {
			return err
		}
	}
	if err = normalizeSources(ctx, q, sources, ""); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Rename updates an active group name only when its expected timestamp is current.
func (s *Service) Rename(ctx context.Context, id, name, expectedUpdatedAt string) error {
	name, err := validateName(name)
	if err != nil {
		return err
	}
	expected, err := expectedTimestamp(expectedUpdatedAt, "creator")
	if err != nil {
		return err
	}
	parsed, err := parseUUID(id, "creator id")
	if err != nil {
		return err
	}
	q, tx, err := beginLocked(ctx, s.database)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	target, err := q.GetCreatorForUpdate(ctx, parsed)
	if err != nil {
		return fmt.Errorf("%w: target group changed or was removed", ErrStaleSelection)
	}
	if !target.UpdatedAt.Time.Equal(expected) {
		return fmt.Errorf("%w: target group changed", ErrStaleSelection)
	}
	rows, err := q.RenameCreator(ctx, &db.RenameCreatorParams{Name: name, ID: parsed, ExpectedUpdatedAt: target.UpdatedAt})
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrStaleSelection
	}
	return tx.Commit(ctx)
}

// ChangeChannels moves channels into or out of an active creator and supports a read-only preview.
func (s *Service) ChangeChannels(ctx context.Context, creatorID string, channelIDs []string, add, move, dryRun bool, expectedUpdatedAt string) (map[string]any, error) {
	targetID, err := parseUUID(creatorID, "creator id")
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, 0, len(channelIDs))
	seen := map[string]bool{}
	for _, raw := range channelIDs {
		id := strings.ToLower(strings.TrimSpace(raw))
		parsed, e := parseUUID(id, "channel id")
		if e != nil {
			return nil, e
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, parsed)
	}
	q, tx, err := beginLocked(ctx, s.database)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	target, err := q.GetCreatorForUpdate(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("creator not found")
	}
	currentStamp := timestamp(target.UpdatedAt)
	if expectedUpdatedAt != "" && !sameTimestamp(currentStamp, expectedUpdatedAt) {
		return nil, fmt.Errorf("%w: creator updated_at is %s", ErrStaleSelection, currentStamp)
	}
	rows, err := q.GetCreatorChannelsForUpdate(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := map[string]Channel{}
	for _, row := range rows {
		byID[uuidString(row.ID)] = channelFromLocked(row)
	}
	if len(byID) != len(ids) {
		return nil, fmt.Errorf("one or more channels not found")
	}
	current, err := q.ListCreatorChannelSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	members := map[string]Channel{}
	for _, row := range current {
		ch := channelFromList(row)
		if ch.CreatorID == uuidString(targetID) {
			members[ch.ID] = ch
		}
	}
	moved := []string{}
	skipped := []map[string]string{}
	for _, id := range ids {
		key := uuidString(id)
		row := byID[key]
		owner := row.CreatorID
		if add {
			if owner == uuidString(targetID) {
				skipped = append(skipped, map[string]string{"id": key, "reason": "already_member"})
				continue
			}
			if owner != "" && !move {
				return nil, fmt.Errorf("channel %s already belongs to creator %s; pass move:true", key, owner)
			}
			row.CreatorID = uuidString(targetID)
			members[key] = row
		} else {
			if owner != uuidString(targetID) {
				skipped = append(skipped, map[string]string{"id": key, "reason": "not_member"})
				continue
			}
			delete(members, key)
		}
		moved = append(moved, key)
	}
	if !dryRun && len(moved) > 0 {
		sources := map[string]bool{}
		for _, key := range moved {
			id, _ := parseUUID(key, "channel id")
			if owner := byID[key].CreatorID; owner != "" && owner != uuidString(targetID) {
				sources[owner] = true
			}
			var creator pgtype.UUID
			if add {
				creator = targetID
			}
			if err := assignCreatorChannel(ctx, q, id, creator); err != nil {
				return nil, err
			}
		}
		for source := range sources {
			sourceID, _ := parseUUID(source, "creator id")
			if err := q.TouchCreator(ctx, sourceID); err != nil {
				return nil, err
			}
		}
		if err := q.TouchCreator(ctx, targetID); err != nil {
			return nil, err
		}
		fresh, err := q.GetCreatorChannelsForUpdate(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, row := range fresh {
			key := uuidString(row.ID)
			if _, ok := members[key]; ok {
				members[key] = channelFromLocked(row)
			}
		}
	}
	channels := make([]map[string]any, 0, len(members))
	memberKeys := make([]string, 0, len(members))
	for key := range members {
		memberKeys = append(memberKeys, key)
	}
	sort.Strings(memberKeys)
	for _, key := range memberKeys {
		ch := members[key]
		channels = append(channels, map[string]any{"id": ch.ID, "creator_id": ch.CreatorID, "name": ch.Name, "platform": ch.Platform, "handle": ch.Handle, "url": ch.URL, "updated_at": ch.UpdatedAt, "video_count": ch.VideoCount, "total_duration_seconds": ch.TotalDurationSeconds, "total_size_bytes": ch.TotalSizeBytes})
	}
	updatedAt := currentStamp
	if !dryRun && len(moved) > 0 {
		updated, e := q.GetCreator(ctx, targetID)
		if e != nil {
			return nil, e
		}
		updatedAt = timestamp(updated.UpdatedAt)
	}
	if dryRun {
		return map[string]any{"creator_id": uuidString(targetID), "updated_at": updatedAt, "channels": channels, "moved": moved, "skipped": skipped}, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"creator_id": uuidString(targetID), "updated_at": updatedAt, "channels": channels, "moved": moved, "skipped": skipped}, nil
}

// Dissolve archives an active group after verifying its complete current membership snapshot.
func (s *Service) Dissolve(ctx context.Context, id string, expected []Selection) error {
	creatorUUID, err := parseUUID(id, "creator id")
	if err != nil {
		return err
	}
	selections, ids, err := normalizeSelections(expected, 2)
	if err != nil {
		return err
	}
	q, tx, err := beginLocked(ctx, s.database)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.GetCreatorForUpdate(ctx, creatorUUID); err != nil {
		return fmt.Errorf("%w: target group changed or was removed", ErrStaleSelection)
	}
	current, err := s.loadSelected(ctx, q, selections, ids, false)
	if err != nil {
		return err
	}
	for _, ch := range current {
		if ch.CreatorID != uuidString(creatorUUID) {
			return fmt.Errorf("%w: channel %s no longer belongs to the group", ErrStaleSelection, ch.ID)
		}
	}
	rows, err := q.ListCreatorChannelSnapshots(ctx)
	if err != nil {
		return err
	}
	actual := map[string]bool{}
	for _, row := range rows {
		if row.CreatorID == uuidString(creatorUUID) {
			actual[uuidString(row.ID)] = true
		}
	}
	if len(actual) != len(selections) {
		return fmt.Errorf("%w: group membership changed", ErrStaleSelection)
	}
	for _, sel := range selections {
		if !actual[sel.ID] {
			return fmt.Errorf("%w: group membership changed", ErrStaleSelection)
		}
	}
	if err = q.ArchiveCreator(ctx, creatorUUID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Reset creates one durable full snapshot and clears creator grouping state exactly once.
func (s *Service) Reset(ctx context.Context) (ResetReport, error) {
	q, tx, err := beginLocked(ctx, s.database)
	if err != nil {
		return ResetReport{}, err
	}
	defer tx.Rollback(ctx)
	prior, err := q.GetCreatorGroupingReset(ctx, resetOperationKey)
	if err == nil {
		return ResetReport{BackupID: uuidString(prior.ID), Channels: prior.ChannelCount, Creators: prior.CreatorCount, Suggestions: prior.SuggestionCount, AlreadyApplied: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ResetReport{}, err
	}
	backup, err := q.CaptureCreatorGroupingReset(ctx, resetOperationKey)
	if err != nil {
		return ResetReport{}, err
	}
	for _, fn := range []func(context.Context) error{q.ResetCreatorGroupingChannels, q.ResetCreatorGroupingCreators, q.ResetCreatorGroupingSuggestions} {
		if err = fn(ctx); err != nil {
			return ResetReport{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return ResetReport{}, err
	}
	return ResetReport{BackupID: uuidString(backup.ID), Channels: backup.ChannelCount, Creators: backup.CreatorCount, Suggestions: backup.SuggestionCount}, nil
}
