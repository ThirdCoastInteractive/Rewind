package archive

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// VideoBlobKey is videos.video_path for videoID.
func VideoBlobKey(ctx context.Context, videoID string) (string, error) {
	dbc, err := boundDB()
	if err != nil {
		return "", err
	}
	id, err := parsePGUUID(videoID)
	if err != nil {
		return "", err
	}
	var path *string
	err = func() error {
		v, err := sqlcQueries(dbc).BlobkeyVideoBlobKeyArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&path, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("archive: video not found")
	}
	if err != nil {
		return "", err
	}
	if path == nil || strings.TrimSpace(*path) == "" {
		return "", fmt.Errorf("archive: video has no blob")
	}
	return strings.TrimSpace(*path), nil
}
