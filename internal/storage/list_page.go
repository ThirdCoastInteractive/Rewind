package storage

import (
	"context"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

const storagePageSize = 50

// StorageListFilter selects the storage page.
type StorageListFilter struct {
	ChannelID         uuid.UUID
	IdleDays          int
	MinSourceBytes    int64
	MinGeneratedBytes int64
	AgeN              int
	AgeUnit           string
	AgeBasis          string
	Page              int
}

// StorageChannelOption is one channel in the storage filter.
type StorageChannelOption struct {
	ID   string
	Name string
}

// StorageListRow is one video, or a directory left behind after the row was deleted.
type StorageListRow struct {
	ID             string
	Title          string
	Channel        string
	SourceBytes    int64
	GeneratedBytes int64
	LastPlayed     string
	Clips          int64
	Note           string
	Protected      bool
	Orphan         bool
}

// StorageList is one page of the storage table.
type StorageList struct {
	Rows     []StorageListRow
	Channels []StorageChannelOption
	Page     int
	HasNext  bool
}

// ListStoragePage returns videos with files on disk, largest source first.
func ListStoragePage(ctx context.Context, dbc *db.DatabaseConnection, root string, filter StorageListFilter) (StorageList, error) {
	if root == "" {
		root = MediaRoot()
	}
	if filter.Page < 1 {
		filter.Page = 1
	}
	q := db.New(dbc.Pool)
	channels, err := q.ListStorageChannelOptions(ctx)
	if err != nil {
		return StorageList{}, err
	}
	out := StorageList{Page: filter.Page, Channels: make([]StorageChannelOption, 0, len(channels))}
	for _, channel := range channels {
		if channel == nil {
			continue
		}
		out.Channels = append(out.Channels, StorageChannelOption{ID: channel.ID.String(), Name: channel.Name})
	}
	args := &db.ListStorageCandidatesParams{AgeBasis: "created_at", LimitN: storagePageSize, OffsetN: int32((filter.Page - 1) * storagePageSize)}
	if filter.AgeBasis == "upload_date" {
		args.AgeBasis = "upload_date"
	}
	if filter.ChannelID != uuid.Nil {
		args.ChannelID = pgtype.UUID{Bytes: filter.ChannelID, Valid: true}
	}
	if filter.IdleDays > 0 {
		args.IdleBefore = pgtype.Timestamptz{Time: time.Now().UTC().AddDate(0, 0, -filter.IdleDays), Valid: true}
	}
	if filter.MinSourceBytes > 0 {
		args.MinSourceBytes = &filter.MinSourceBytes
	}
	if filter.AgeN > 0 {
		when := time.Now().UTC()
		if filter.AgeUnit == "months" {
			when = when.AddDate(0, -filter.AgeN, 0)
		} else {
			when = when.AddDate(0, 0, -filter.AgeN)
		}
		args.CreatedBefore = pgtype.Timestamptz{Time: when, Valid: true}
	}
	if filter.MinGeneratedBytes > 0 {
		args.LimitN = 2000
		args.OffsetN = 0
	}
	rows, err := q.ListStorageCandidates(ctx, args)
	if err != nil {
		return StorageList{}, err
	}
	videos := make([]StorageListRow, 0, len(rows))
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return StorageList{}, err
		}
		if row == nil {
			continue
		}
		id := uuid.UUID(row.ID.Bytes).String()
		split, err := ClassifyVideoFiles(root, id, row.VideoPath)
		if err != nil {
			return StorageList{}, err
		}
		if filter.MinGeneratedBytes > 0 && split.GeneratedBytes < filter.MinGeneratedBytes {
			continue
		}
		item := StorageListRow{
			ID:             id,
			Title:          row.Title,
			Channel:        row.Uploader,
			SourceBytes:    row.FileSize,
			GeneratedBytes: split.GeneratedBytes,
			LastPlayed:     lastPlayedLabel(row.LastPlayed),
			Clips:          row.ClipCount,
			Protected:      row.Protected || row.ChannelProtected,
			Note:           storageNote(ctx, dbc, id, row.Title, row.DeletedAt.Valid, row.CleanupStatus),
		}
		if split.SourceBytes > 0 {
			item.SourceBytes = split.SourceBytes
		}
		videos = append(videos, item)
	}
	start := 0
	if filter.MinGeneratedBytes > 0 {
		start = (filter.Page - 1) * storagePageSize
	}
	if start > len(videos) {
		start = len(videos)
	}
	end := start + storagePageSize
	if end > len(videos) {
		end = len(videos)
	}
	out.Rows = videos[start:end]
	out.HasNext = end < len(videos) || (filter.MinGeneratedBytes == 0 && len(rows) == storagePageSize)
	if len(out.Rows) < storagePageSize && !storageFilterHidesOrphans(filter) {
		orphans, err := listOrphanDirs(ctx, dbc, root, filter.MinGeneratedBytes)
		if err != nil {
			return StorageList{}, err
		}
		room := storagePageSize - len(out.Rows)
		if len(orphans) > room {
			out.Rows = append(out.Rows, orphans[:room]...)
			out.HasNext = true
		} else {
			out.Rows = append(out.Rows, orphans...)
		}
	}
	return out, nil
}

func storageFilterHidesOrphans(filter StorageListFilter) bool {
	return filter.ChannelID != uuid.Nil || filter.IdleDays > 0 || filter.MinSourceBytes > 0 || filter.AgeN > 0
}

func storageNote(ctx context.Context, dbc *db.DatabaseConnection, id, title string, marked bool, status string) string {
	note := ""
	if marked {
		if status == "purging" {
			note = "Deleting files"
		} else {
			note = "Marked earlier. File is still on disk."
		}
	}
	blockers, err := blockersForVideo(ctx, dbc.Pool, id)
	if err != nil {
		return note
	}
	blockers = withoutClipBlockers(blockers)
	if len(blockers) == 0 {
		return note
	}
	text := RefusalText(title, blockers)
	if note == "" {
		return text
	}
	return note + " " + text
}

func lastPlayedLabel(ts pgtype.Timestamptz) string {
	if !ts.Valid {
		return "Never"
	}
	return ts.Time.UTC().Format("2006-01-02")
}

func listOrphanDirs(ctx context.Context, dbc *db.DatabaseConnection, root string, minGenerated int64) ([]StorageListRow, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	ids := make([]pgtype.UUID, 0)
	order := make([]uuid.UUID, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id, err := uuid.Parse(entry.Name())
		if err != nil {
			continue
		}
		ids = append(ids, pgtype.UUID{Bytes: id, Valid: true})
		order = append(order, id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	existing, err := db.New(dbc.Pool).StorageExistingVideos(ctx, ids)
	if err != nil {
		return nil, err
	}
	have := map[uuid.UUID]bool{}
	for _, id := range existing {
		if id.Valid {
			have[uuid.UUID(id.Bytes)] = true
		}
	}
	out := []StorageListRow{}
	for _, id := range order {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if have[id] {
			continue
		}
		split, err := ClassifyVideoFiles(root, id.String(), "")
		if err != nil {
			return nil, err
		}
		bytes := split.GeneratedBytes + split.SourceBytes
		if bytes == 0 || bytes < minGenerated {
			continue
		}
		out = append(out, StorageListRow{
			ID:             id.String(),
			Title:          "Generated files, no video",
			GeneratedBytes: bytes,
			LastPlayed:     "Never",
			Note:           "Generated files, no video",
			Orphan:         true,
		})
	}
	return out, nil
}

// MatchingIDs returns every video id the storage filter would list, omitting protected rows.
func MatchingIDs(ctx context.Context, dbc *db.DatabaseConnection, root string, filter StorageListFilter) (ids []uuid.UUID, protectedOmitted int, err error) {
	filter.Page = 1
	filter.MinGeneratedBytes = filter.MinGeneratedBytes
	page, err := ListStoragePage(ctx, dbc, root, filter)
	if err != nil {
		return nil, 0, err
	}
	// ListStoragePage pages. Walk by raising the page until it stops.
	for {
		for _, row := range page.Rows {
			if row.Protected && !row.Orphan {
				protectedOmitted++
				continue
			}
			id, parseErr := uuid.Parse(row.ID)
			if parseErr != nil {
				continue
			}
			ids = append(ids, id)
		}
		if !page.HasNext {
			break
		}
		filter.Page++
		page, err = ListStoragePage(ctx, dbc, root, filter)
		if err != nil {
			return nil, 0, err
		}
	}
	return ids, protectedOmitted, nil
}
