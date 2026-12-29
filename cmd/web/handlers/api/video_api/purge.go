package video_api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// PurgeGeneratedMedia removes clip-export files, blob objects, and the local
// download directory for one library row. The database row is left in place.
func PurgeGeneratedMedia(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video) {
	if video == nil || dbc == nil {
		return
	}
	cleanup, err := prepareMediaPurge(ctx, dbc, video, true)
	if err == nil {
		err = cleanup()
	}
	if err != nil {
		slog.Warn("purge media failed", "video_id", video.ID, "error", err)
	}
}

// CommitMediaPurge captures export paths before cascading database changes and
// removes files only after commit succeeds. committed remains true if cleanup
// fails; retained files can be removed by retrying cleanup rather than claiming
// that a failed database operation removed their media.
func CommitMediaPurge(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, removeSource bool, commit func() error) (committed bool, err error) {
	cleanup, err := prepareMediaPurge(ctx, dbc, video, removeSource)
	if err != nil {
		return false, err
	}
	return commitPreparedMediaPurge(commit, cleanup)
}

func commitPreparedMediaPurge(commit, cleanup func() error) (bool, error) {
	if err := commit(); err != nil {
		return false, err
	}
	return true, cleanup()
}

func prepareMediaPurge(ctx context.Context, dbc *db.DatabaseConnection, video *db.Video, removeSource bool) (func() error, error) {
	if video == nil || dbc == nil {
		return nil, fmt.Errorf("video and database are required")
	}
	paths, err := clipExportPathsForVideo(ctx, dbc, video.ID)
	if err != nil {
		return nil, err
	}
	var dirs []string
	if removeSource {
		if dir, ok := safeVideoDirForDeletion(video.ID); ok {
			dirs = append(dirs, dir)
		}
	}
	videoPath := ""
	if video.VideoPath != nil {
		videoPath = *video.VideoPath
	}
	return func() error {
		if removeSource {
			plugin.RemoveVideoBlobs(ctx, video.ID.String(), videoPath)
		}
		return removeMediaPaths(paths, dirs)
	}, nil
}

func removeMediaPaths(files, dirs []string) error {
	var errs []error
	for _, path := range files {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("remove export %s: %w", path, err))
		}
	}
	for _, dir := range dirs {
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, fmt.Errorf("remove video directory %s: %w", dir, err))
		}
	}
	return errors.Join(errs...)
}

func clipExportPathsForVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]string, error) {
	rows, err := sqlcQueries(dbc).PurgeClipExportPathsForVideoArgs(ctx, videoID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, sqlcRow := range rows {
		var p string
		if err := sqlcAssign(&p, sqlcRow); err != nil {
			return nil, err
		}
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out, err
}
