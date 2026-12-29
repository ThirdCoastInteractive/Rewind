package youtube

import (
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// UpdateThumbnail changes only the cover of an existing video. Always verify
// ownership before sending image bytes; it never creates another video.
func (c Client) UpdateThumbnail(ctx context.Context, account Account, videoID, path string) error {
	if err := validateThumbnailFile(path); err != nil {
		return err
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return err
	}
	channels, err := c.authenticatedChannelIDs(ctx, client, access)
	if err != nil {
		return err
	}
	var response struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				ChannelID string `json:"channelId"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if err = c.requestJSON(ctx, client, http.MethodGet, access, c.apiBase()+"/videos?part=snippet&id="+url.QueryEscape(videoID), nil, &response, "verify thumbnail video ownership"); err != nil {
		return err
	}
	if len(response.Items) != 1 || response.Items[0].ID != videoID || !containsString(channels, response.Items[0].Snippet.ChannelID) {
		return fmt.Errorf("YouTube video is not owned by the connected account")
	}
	return c.setThumbnail(ctx, client, access, videoID, path)
}

func validateThumbnailFile(path string) error {
	if err := thumbnailPathInsideExports(path); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("custom thumbnail file is missing")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 2<<20 {
		return fmt.Errorf("custom thumbnail must be a nonempty image no larger than 2 MiB")
	}
	if _, format, err := image.DecodeConfig(f); err != nil || (format != "jpeg" && format != "png") {
		return fmt.Errorf("custom thumbnail must be a valid JPEG or PNG")
	}
	return nil
}

func projectPublishThumbnail(ctx context.Context, dbc *db.DatabaseConnection, store *stitch.Store, export Export, short bool) (string, error) {
	// Selected artwork wins. Otherwise choose a rendered cover matching the file
	// orientation, never an arbitrary newest Short for a long-form upload.
	preset := "yt"
	if short {
		preset = "short"
	}
	var assetID pgtype.UUID
	var legacy string
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).ThumbnailRepairProjectPublishThumbnailArgs(ctx, export.ProjectID, preset)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&assetID, v.AssetID); err != nil {
			return err
		}
		if err = sqlcAssign(&legacy, v.ThumbnailPath); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return "", err
	}
	if store != nil {
		if pin, ok := store.CoverPin(ctx, export.ProjectID); ok {
			assetID = pin
		}
	}
	if !assetID.Valid {
		return legacy, nil
	}
	asset, err := store.GetAsset(ctx, export.CreatedBy, export.ProjectID, assetID)
	if err != nil {
		return "", err
	}
	return asset.Path, nil
}

// RepairThumbnail uses a confirmed upload record rather than repeating an upload.
// The caller must authorize access to the project and resolve its thumbnail asset.
func RepairThumbnail(ctx context.Context, dbc *db.DatabaseConnection, client Client, export Export, path string) (map[string]any, error) {
	q := dbc.Queries(ctx)
	previous, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: export.Kind, ExportID: export.ID})
	if err != nil || previous.Status != "uploaded" || previous.DeletedAt.Valid || previous.ProjectID != export.ProjectID {
		return nil, fmt.Errorf("a confirmed, non-deleted project upload is required")
	}
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("a rendered thumbnail is required")
	}
	rows, err := q.ListActiveYouTubeCredentials(ctx)
	if err != nil {
		return nil, err
	}
	account, err := PickAccount(rows, pgtype.UUID{})
	if err != nil {
		return nil, err
	}
	result := confirmedUploadData(export, previous.YoutubeVideoID, previous.Privacy, previous.ScheduledPublishAt, previous.UploadedAt)
	result["published"] = true
	result["already_uploaded"] = true
	result["thumbnail_status"] = "failed"
	err = client.UpdateThumbnail(ctx, account, previous.YoutubeVideoID, path)
	message := ""
	if err != nil {
		message = "thumbnail was not set: " + err.Error()
		result["warning"] = message
	} else {
		result["thumbnail_status"] = "applied"
	}
	// Preserve unrelated upload warnings. A retry may clear only a thumbnail error.
	saveErr := sqlcQueries(dbc.Pool).ThumbnailRepairRepairThumbnailArgs(ctx, export.Kind, export.ID, message)
	if saveErr != nil {
		result["warning"] = appendWarning(result["warning"], "thumbnail outcome could not be saved")
	}
	return result, nil
}
