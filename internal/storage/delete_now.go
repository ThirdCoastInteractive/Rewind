package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

// DeleteOptions chooses which parts of a video a confirm removes.
type DeleteOptions struct {
	IDs             []uuid.UUID
	DeleteGenerated bool
	DeleteMetadata  bool
	ArchiveProjects bool
	Explicit        bool
	Actor           string
	Root            string
}

// DeletePreview is one video in the dialog before anything is written.
type DeletePreview struct {
	ID               string
	Title            string
	SourceBytes      int64
	GeneratedBytes   int64
	SourceExists     bool
	GeneratedExists  bool
	MarkedEarlier    bool
	CleanupKind      string
	ClipCount        int64
	MarkerCount      int64
	Protected        bool
	Refusals         []Blocker
	CheckGenerated   bool
	CheckMetadata    bool
	Orphan           bool
	Deleting         bool
	ArchivedBy       string
}

// DeleteResult is what one confirm did to one video.
type DeleteResult struct {
	ID                     string
	Title                  string
	Status                 string
	SourceBytesDeleted     int64
	GeneratedBytesDeleted  int64
	MetadataDeleted        bool
	Refused                bool
}

// PreviewDelete classifies files and refusals and writes nothing.
func PreviewDelete(ctx context.Context, dbc *db.DatabaseConnection, ids []uuid.UUID, root string) ([]DeletePreview, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database is required")
	}
	if root == "" {
		root = MediaRoot()
	}
	out := make([]DeletePreview, 0, len(ids))
	for _, id := range ids {
		item, err := previewOne(ctx, dbc, id, root)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func previewOne(ctx context.Context, dbc *db.DatabaseConnection, id uuid.UUID, root string) (DeletePreview, error) {
	facts, err := db.New(dbc.Pool).GetVideoDeleteFacts(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return previewOrphan(root, id)
		}
		return DeletePreview{}, err
	}
	split, err := ClassifyVideoFiles(root, id.String(), facts.VideoPath)
	if err != nil {
		return DeletePreview{}, err
	}
	blockers, err := blockersForVideo(ctx, dbc.Pool, id.String())
	if err != nil {
		return DeletePreview{}, err
	}
	item := DeletePreview{
		ID:              id.String(),
		Title:           facts.Title,
		SourceBytes:     split.SourceBytes,
		GeneratedBytes:  split.GeneratedBytes,
		SourceExists:    len(split.Source) > 0,
		GeneratedExists: len(split.Generated) > 0,
		MarkedEarlier:   facts.DeletedAt.Valid,
		CleanupKind:     facts.CleanupKind,
		ClipCount:       facts.ClipCount,
		MarkerCount:     facts.MarkerCount,
		Protected:       facts.Protected || facts.ChannelProtected,
		Refusals:        withoutClipBlockers(blockers),
		Deleting:        facts.StoragePurgeClaimedAt.Valid,
		ArchivedBy:      facts.ArchivedBy.String(),
	}
	if item.MarkedEarlier {
		item.CheckGenerated = true
		item.CheckMetadata = facts.CleanupKind == "" || facts.CleanupKind == "delete"
	}
	return item, nil
}

func previewOrphan(root string, id uuid.UUID) (DeletePreview, error) {
	dir := filepath.Join(root, id.String())
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return DeletePreview{}, pgx.ErrNoRows
	}
	split, err := ClassifyVideoFiles(root, id.String(), "")
	if err != nil {
		return DeletePreview{}, err
	}
	split.Generated = append(split.Generated, split.Source...)
	split.GeneratedBytes += split.SourceBytes
	return DeletePreview{
		ID:              id.String(),
		Title:           "Generated files, no video",
		GeneratedBytes:  split.GeneratedBytes,
		GeneratedExists: split.GeneratedBytes > 0 || len(split.Generated) > 0,
		Orphan:          true,
		CheckGenerated:  false,
	}, nil
}

// DeleteNow removes the chosen files before it returns. Generated files and
// the library row are removed only when those options are set.
func DeleteNow(ctx context.Context, dbc *db.DatabaseConnection, opts DeleteOptions) ([]DeleteResult, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database is required")
	}
	if opts.Root == "" {
		opts.Root = MediaRoot()
	}
	out := make([]DeleteResult, 0, len(opts.IDs))
	for _, id := range opts.IDs {
		result, err := deleteOne(ctx, dbc, id, opts)
		if err != nil {
			return out, err
		}
		out = append(out, result)
	}
	return out, nil
}

func deleteOne(ctx context.Context, dbc *db.DatabaseConnection, id uuid.UUID, opts DeleteOptions) (DeleteResult, error) {
	preview, err := previewOne(ctx, dbc, id, opts.Root)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return DeleteResult{ID: id.String(), Status: "The file is already gone."}, nil
		}
		return DeleteResult{}, err
	}
	result := DeleteResult{ID: preview.ID, Title: preview.Title}
	if preview.Orphan {
		return deleteOrphan(opts.Root, id, opts.DeleteGenerated, preview.GeneratedBytes)
	}
	if preview.Deleting {
		result.Status = "Deleting files"
		return result, nil
	}
	if !opts.Explicit && preview.Protected {
		result.Refused = true
		result.Status = "Kept. " + preview.Title + " is protected."
		return result, nil
	}
	stitch, other := splitRefusals(preview.Refusals)
	if len(other) > 0 || (len(stitch) > 0 && !opts.ArchiveProjects) {
		result.Refused = true
		result.Status = "Kept. " + RefusalText(preview.Title, append(other, stitch...))
		return result, nil
	}
	if preview.MarkedEarlier {
		if err := Restore(ctx, dbc, Video, id); err != nil {
			result.Refused = true
			result.Status = "Kept. " + err.Error()
			return result, nil
		}
	}
	facts, err := db.New(dbc.Pool).GetVideoDeleteFacts(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		return DeleteResult{}, err
	}
	split, err := ClassifyVideoFiles(opts.Root, id.String(), facts.VideoPath)
	if err != nil {
		return DeleteResult{}, err
	}
	chosen := append([]string{}, split.Source...)
	sourceDeleted := split.SourceBytes
	generatedDeleted := int64(0)
	generatedStayed := split.GeneratedBytes
	if opts.DeleteGenerated {
		chosen = append(chosen, split.Generated...)
		generatedDeleted = split.GeneratedBytes
		generatedStayed = 0
	}
	if len(chosen) == 0 {
		if opts.DeleteMetadata {
			if err := deleteMetadataNow(ctx, dbc, id); err != nil {
				result.Refused = true
				result.Status = "Kept. " + err.Error()
				return result, nil
			}
			result.MetadataDeleted = true
			result.Status = "Deleted the video, its clips, and its markers."
			return result, nil
		}
		result.Status = "The file is already gone."
		return result, nil
	}
	plan := &PlanResult{
		Kind:         Video,
		ID:           id.String(),
		Files:        chosen,
		FileCount:    len(chosen),
		Bytes:        sourceDeleted + generatedDeleted,
		Rows:         map[string]int64{},
		Blockers:     stitch,
		Protected:    facts.Protected || facts.ChannelProtected,
		Root:         opts.Root,
		AllowPartial: true,
		Confirmed:    opts.Explicit,
	}
	if err := execute(ctx, dbc, plan, opts.Actor, false, time.Nanosecond, !opts.DeleteMetadata, opts.ArchiveProjects); err != nil {
		result.Refused = true
		result.Status = "Kept. " + err.Error()
		return result, nil
	}
	deletionID, err := uuid.Parse(plan.DeletionID)
	if err != nil {
		return DeleteResult{}, err
	}
	if err := waitDeletion(ctx, dbc, pgtype.UUID{Bytes: deletionID, Valid: true}, opts.Root); err != nil {
		result.Refused = true
		result.Status = "Kept. " + err.Error()
		return result, nil
	}
	if !opts.DeleteGenerated {
		generatedStayed = split.GeneratedBytes
	}
	result.SourceBytesDeleted = sourceDeleted
	result.GeneratedBytesDeleted = generatedDeleted
	result.MetadataDeleted = opts.DeleteMetadata
	result.Status = deletedSentence(sourceDeleted, generatedDeleted, opts.DeleteMetadata, generatedStayed)
	return result, nil
}

func deleteOrphan(root string, id uuid.UUID, deleteGenerated bool, generatedBytes int64) (DeleteResult, error) {
	result := DeleteResult{ID: id.String(), Title: "Generated files, no video"}
	if !deleteGenerated || generatedBytes == 0 {
		result.Status = "The file is already gone."
		return result, nil
	}
	split, err := ClassifyVideoFiles(root, id.String(), "")
	if err != nil {
		return result, err
	}
	files := append(split.Generated, split.Source...)
	for _, file := range files {
		if err := safeRemove(root, file); err != nil {
			return result, err
		}
	}
	if err := removeEmptyDirs(filepath.Join(root, id.String())); err != nil {
		return result, err
	}
	result.GeneratedBytesDeleted = generatedBytes
	result.Status = fmt.Sprintf("Deleted %s of generated files.", format.Bytes(generatedBytes))
	return result, nil
}

func deleteMetadataNow(ctx context.Context, dbc *db.DatabaseConnection, id uuid.UUID) error {
	return withTx(ctx, dbc.Pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.StorageCleanupAuthorizeFinalize(ctx); err != nil {
			return err
		}
		if err := q.DeleteClipsByVideo(ctx, pgtype.UUID{Bytes: id, Valid: true}); err != nil {
			return err
		}
		return deleteVideoRow(ctx, tx, id)
	})
}

func waitDeletion(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, root string) error {
	q := db.New(dbc.Pool)
	var last error
	for i := 0; i < 40; i++ {
		state, err := q.StorageCleanupDeletionState(ctx, id)
		if err != nil {
			return err
		}
		if state.Status == "released" || state.Status == "purged" {
			return nil
		}
		if state.Status == "preparation_failed" || state.Status == "preparation_failed_cleaned" || state.Status == "blocked" {
			if state.LastError != "" {
				return errors.New(state.LastError)
			}
			return fmt.Errorf("cleanup %s", state.Status)
		}
		if state.LastError != "" {
			return errors.New(state.LastError)
		}
		if _, err := PurgeDue(ctx, dbc, time.Now().UTC().Add(time.Second), root); err != nil {
			last = err
			state, stateErr := q.StorageCleanupDeletionState(ctx, id)
			if stateErr == nil && (state.Status == "released" || state.Status == "purged") {
				return nil
			}
			if stateErr == nil && state.LastError != "" {
				return errors.New(state.LastError)
			}
			continue
		}
		last = nil
	}
	if last != nil {
		return last
	}
	return errors.New("cleanup did not finish")
}

func splitRefusals(blockers []Blocker) (stitch, other []Blocker) {
	for _, b := range blockers {
		if b.Kind == "stitch_project" {
			stitch = append(stitch, b)
			continue
		}
		other = append(other, b)
	}
	return stitch, other
}

// RefusalText names the stitch projects, export files, and other work that keep a video's files.
func RefusalText(title string, blockers []Blocker) string {
	parts := make([]string, 0, len(blockers))
	for _, b := range blockers {
		switch b.Kind {
		case "stitch_project":
			name := b.Title
			if name == "" {
				name = b.ID
			}
			parts = append(parts, title+" is used by stitch project "+name+".")
		case "export_job":
			parts = append(parts, "Export file still on disk for "+title+".")
		case "voice_campaign_target":
			parts = append(parts, title+" is a voice campaign target.")
		default:
			label := strings.ReplaceAll(b.Kind, "_", " ")
			if b.Title != "" {
				parts = append(parts, title+" has "+label+" "+b.Title+".")
			} else {
				parts = append(parts, title+" has "+label+" in progress.")
			}
		}
	}
	return strings.Join(parts, " ")
}

func deletedSentence(source, generated int64, metadata bool, generatedStayed int64) string {
	if metadata {
		switch {
		case source > 0 && generated > 0:
			return fmt.Sprintf("Deleted the video, its clips, its markers, and %s and %s of generated files.", format.Bytes(source), format.Bytes(generated))
		case source > 0 && generatedStayed > 0:
			return fmt.Sprintf("Deleted the video, its clips, its markers, and %s from disk. %s of generated files stayed.", format.Bytes(source), format.Bytes(generatedStayed))
		case source > 0:
			return fmt.Sprintf("Deleted the video, its clips, its markers, and %s from disk.", format.Bytes(source))
		case generated > 0:
			return fmt.Sprintf("Deleted the video, its clips, its markers, and %s of generated files.", format.Bytes(generated))
		default:
			return "Deleted the video, its clips, and its markers."
		}
	}
	switch {
	case source > 0 && generated > 0:
		return fmt.Sprintf("Deleted %s and %s of generated files. The video is still in the library.", format.Bytes(source), format.Bytes(generated))
	case source > 0 && generatedStayed > 0:
		return fmt.Sprintf("Deleted %s from disk. The video is still in the library. %s of generated files stayed.", format.Bytes(source), format.Bytes(generatedStayed))
	case source > 0:
		return fmt.Sprintf("Deleted %s from disk. The video is still in the library.", format.Bytes(source))
	case generated > 0:
		return fmt.Sprintf("Deleted %s of generated files. The video is still in the library.", format.Bytes(generated))
	default:
		return "The file is already gone."
	}
}

// ChosenBytes reports the bytes a confirm will delete for one preview.
func ChosenBytes(item DeletePreview, deleteGenerated bool) (source, generated int64, files bool) {
	if item.SourceExists {
		source = item.SourceBytes
		files = true
	}
	if deleteGenerated && item.GeneratedExists {
		generated = item.GeneratedBytes
		files = true
	}
	return source, generated, files
}

// DirExists reports whether a video directory is present under root.
func DirExists(root, id string) bool {
	info, err := os.Lstat(filepath.Join(root, id))
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}