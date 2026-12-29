package content

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// streamsManifest mirrors the ingest service's StreamsManifest type.
type streamsManifest struct {
	Streams []struct {
		Filename string `json:"filename"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		Codec    string `json:"codec"`
	} `json:"streams"`
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// readStreamsManifest reads the streams/manifest.json next to the video and
// returns stream heights (for quality chips) and stream qualities (for the
// player quality picker).
func readStreamsManifest(videoPath *string) ([]int, []templates.StreamQuality) {
	if videoPath == nil {
		return nil, nil
	}
	p := strings.TrimSpace(*videoPath)
	if p == "" {
		return nil, nil
	}
	manifestPath := filepath.Join(filepath.Dir(p), "streams", "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, nil
	}
	var m streamsManifest
	if err := json.Unmarshal(data, &m); err != nil {
		slog.Warn("failed to parse streams manifest", "path", manifestPath, "error", err)
		return nil, nil
	}
	var heights []int
	var qualities []templates.StreamQuality
	for _, s := range m.Streams {
		if s.Height > 0 {
			heights = append(heights, s.Height)
			qualities = append(qualities, templates.StreamQuality{
				Label:    fmt.Sprintf("%dp", s.Height),
				Filename: s.Filename,
				Height:   s.Height,
			})
		}
	}
	// Sort qualities by height descending (highest first)
	sort.Slice(qualities, func(i, j int) bool {
		return qualities[i].Height > qualities[j].Height
	})
	return heights, qualities
}

// HandleVideoDetailPage serves GET /videos/:id, rendering the video player and metadata page.
func HandleVideoDetailPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		videoRow, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoRead)
		if err != nil || videoRow == nil {
			return c.String(404, "video not found")
		}

		videoData, err := dbc.Queries(c.Request().Context()).GetVideoWithDownloadJob(c.Request().Context(), videoUUID)
		if err != nil {
			slog.Error("failed to fetch video", "error", err)
			return c.String(404, "video not found")
		}

		var savedPosition float64
		positionRow, err := dbc.Queries(c.Request().Context()).GetPlaybackPosition(c.Request().Context(), &db.GetPlaybackPositionParams{
			UserID:  userUUID,
			VideoID: videoUUID,
		})
		if err == nil && positionRow != nil {
			savedPosition = positionRow.PositionSeconds
		}

		// Check for active (queued/processing) asset regeneration or ingest jobs
		activeRegenScopes := map[string]bool{}
		activeJobs, err := dbc.Queries(c.Request().Context()).GetActiveAssetJobsForVideo(c.Request().Context(), videoUUID)
		if err != nil {
			slog.Warn("failed to fetch active asset jobs", "error", err, "video_id", videoUUID)
		} else {
			for _, job := range activeJobs {
				if job.AssetScope == nil {
					activeRegenScopes[""] = true // all assets
				} else {
					scope := strings.TrimSpace(*job.AssetScope)
					if scope == "all" {
						scope = ""
					}
					activeRegenScopes[scope] = true
				}
			}
		}
		assetQueueNote := assetRegenQueueNote(c.Request().Context(), dbc, videoUUID, videoRow.Src)

		streamHeights, streamQualities := readStreamsManifest(videoRow.VideoPath)
		videoPath := common.DerefString(videoRow.VideoPath)

		video := templates.VideoDetail{
			ID:                videoData.VideoID.String(),
			AutomationHold:    videoRow.AutomationHold,
			Src:               videoData.Src,
			Title:             videoData.Title,
			Description:       videoRow.Description,
			Info:              videoData.Info,
			ProbeInfo:         videoRow.ProbeData,
			SpoolDir:          "",
			CreatedAt:         videoData.VideoCreatedAt.Time.Format("January 2, 2006 at 3:04 PM"),
			SavedPosition:     savedPosition,
			FileSize:          videoRow.FileSize,
			ActiveRegenScopes: activeRegenScopes,
			AssetQueueNote:    assetQueueNote,
			AssetStates:       common.MediaAssetStates(videoPath, videoUUID.String(), videoRow.AssetsStatus),
			VideoPath:         videoPath,
			Media:             videoRow.Media,
			HasMedia:          strings.TrimSpace(videoPath) != "",
			StreamHeights:     streamHeights,
			StreamQualities:   streamQualities,
		}
		_, videoWriteErr := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoWrite)
		video.CanWrite = videoWriteErr == nil
		ctx := c.Request().Context()
		faceState, statusErr := vision.ReadFaceScanState(ctx, dbc.Queries(ctx), videoUUID)
		if statusErr != nil {
			slog.Warn("read face scan state", "video_id", videoUUID, "error", statusErr)
		}
		video.FaceIndexEnabled = faceState.Enabled
		video.FaceIndexStatus = faceState.Status
		video.FaceIndexError = faceState.Message
		video.FaceIndexProgress = faceState.Progress
		if notice := strings.TrimSpace(c.QueryParam("face_scan_message")); notice != "" {
			video.FaceIndexNotice = notice
		} else if scanStatus := c.QueryParam("face_scan_status"); scanStatus == "queued" {
			video.FaceIndexNotice = "Face scan queued."
		} else if scanStatus == "current" {
			video.FaceIndexNotice = "This video already has a current face scan."
		}
		if video.FaceIndexStatus == "succeeded" && videoPath != "" {
			fingerprint := frames.MediaFingerprint(frames.Asset{ID: videoUUID.String(), File: videoPath})
			rows, peopleErr := dbc.Pool.Query(c.Request().Context(), `
				SELECT id, name, face_id FROM (
					SELECT DISTINCT ON (p.id) p.id, p.name, f.id AS face_id
					FROM face_observations f
					JOIN face_index_sets s ON s.id=f.set_id
					JOIN people p ON p.id=f.person_id
					WHERE s.video_id=$1 AND s.asset_fingerprint=$2 AND s.active AND s.status='succeeded'
					AND f.eligible AND NOT f.dismissed AND p.merged_into IS NULL
					ORDER BY p.id, f.score DESC NULLS LAST, f.sample_ts, f.id
				) found
				ORDER BY name, id`, videoUUID, fingerprint)
			if peopleErr == nil {
				for rows.Next() {
					var person templates.FacePersonLink
					if rows.Scan(&person.ID, &person.Name, &person.FaceID) == nil {
						if strings.TrimSpace(person.Name) == "" {
							person.Name = "Unnamed person"
						}
						video.FacePeople = append(video.FacePeople, person)
					}
				}
				rows.Close()
			}
		}
		// An open ingest has no duration_seconds on purpose. The watch page
		// length is the playable prefix until the file is closed.
		if videoRow.IngestOpen {
			video.IngestOpen = true
			if videoRow.PlayableThrough != nil && *videoRow.PlayableThrough > 0 {
				video.PlayableSeconds = *videoRow.PlayableThrough
			}
		} else if videoRow.DurationSeconds != nil && *videoRow.DurationSeconds > 0 {
			video.DurationSeconds = int(*videoRow.DurationSeconds)
		}

		// Count comments for this video
		commentCount, err := dbc.Queries(c.Request().Context()).CountVideoComments(c.Request().Context(), videoUUID)
		if err == nil {
			video.CommentCount = commentCount
		}

		if videoData.SpoolDir != nil {
			video.SpoolDir = *videoData.SpoolDir
		}
		if prot, protErr := dbc.Queries(c.Request().Context()).GetVideoProtection(c.Request().Context(), videoUUID); protErr != nil {
			slog.Warn("failed to load video protection", "error", protErr, "video_id", videoUUID)
		} else if prot != nil {
			video.Protected = prot.VideoProtected
			video.ChannelProtected = prot.ChannelProtected
		}

		clips, err := dbc.Queries(c.Request().Context()).ListClipsByVideo(c.Request().Context(), videoUUID)
		if err != nil {
			slog.Warn("failed to fetch clips for video detail", "error", err, "video_id", videoUUID)
			clips = []*db.Clip{}
		}

		keybindings := map[string]string{}
		if rows, err := dbc.Queries(c.Request().Context()).GetUserKeybindings(c.Request().Context(), userUUID); err == nil {
			keybindings = common.KeybindingsRowsToMap(rows)
		}

		video.Show = loadVideoShow(c.Request().Context(), dbc, videoUUID, video.Title)

		return templates.VideoDetailPage(video, clips, username, keybindings).Render(components.WithClipViewer(c.Request().Context(), userUUID, sm.GetAccessLevel(c.Request()) == auth.AccessAdmin || common.LiveWorkspaceWrite()), c.Response())
	}
}

func assetRegenQueueNote(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, src string) string {
	if dbc == nil {
		return ""
	}
	downloads, err := dbc.Queries(ctx).ListDownloadJobsByVideoID(ctx, &db.ListDownloadJobsByVideoIDParams{VideoID: videoID, VideoSrc: src})
	if err != nil {
		slog.Warn("failed to list download jobs for asset note", "error", err, "video_id", videoID)
		return ""
	}
	ids := make([]pgtype.UUID, 0, len(downloads))
	for _, job := range downloads {
		if job != nil {
			ids = append(ids, job.ID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	ingests, err := dbc.Queries(ctx).ListIngestJobsByDownloadJobIDs(ctx, ids)
	if err != nil {
		slog.Warn("failed to list ingest jobs for asset note", "error", err, "video_id", videoID)
		return ""
	}
	return templates.AllAssetsQueueNote(ingests)
}
