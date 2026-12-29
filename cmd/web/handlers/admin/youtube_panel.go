package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	golanguage "golang.org/x/text/language"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/utils/language"
)

const youtubeDeskPageSize = 20

// RegisterYouTubePanel mounts the YouTube desk fragments on the admin group.
// GET /youtube/panel swaps #youtube-panel. Analytics and live video edits run
// only from their posts.
func RegisterYouTubePanel(adminGroup *echo.Group, _ *auth.SessionManager, dbc *db.DatabaseConnection) {
	if adminGroup == nil || dbc == nil {
		return
	}
	adminGroup.GET("/youtube/panel", handleYouTubePanel(dbc))
	adminGroup.POST("/youtube/panel/analytics", handleYouTubeAnalytics(dbc))
	adminGroup.POST("/youtube/panel/video", handleYouTubeVideo(dbc))
}

func handleYouTubePanel(dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		panel := youtubePanelName(c.QueryParam("panel"))
		page := youtubeDeskPage(c.QueryParam("page"))
		selected := strings.TrimSpace(c.QueryParam("export"))
		if !strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
			q := url.Values{}
			q.Set("panel", panel)
			if page > 1 {
				q.Set("page", strconv.Itoa(page))
			}
			if selected != "" {
				q.Set("export", selected)
			}
			return c.Redirect(http.StatusFound, "/admin/youtube?"+q.Encode())
		}
		ctx := c.Request().Context()
		accounts, exports, hasMore, err := loadYouTubeDeskData(ctx, dbc, panel, page)
		if err != nil {
			slog.Error("load youtube panel", "error", err)
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			return sse.PatchElementTempl(templates.AdminYouTubeAlert("error", "Could not load YouTube."), datastar.WithSelectorID("youtube-alerts"))
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		// Replace the panel. A morph kept the previous page's cards and added the next page beside them.
		return sse.PatchElementTempl(
			templates.YouTubePanel(panel, accounts, exports, page, hasMore, selected, youtubeRedirectURI(c)),
			datastar.WithSelectorID("youtube-panel"),
			datastar.WithModeReplace(),
		)
	}
}

func handleYouTubeAnalytics(dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		from := strings.TrimSpace(c.FormValue("from"))
		to := strings.TrimSpace(c.FormValue("to"))
		message := ""
		var headers []string
		var rows []templates.AdminYouTubeAnalyticsRow
		managed, err := loadYouTubeManagementAccount(ctx, dbc.Queries(ctx), c.FormValue("account_id"))
		if err != nil {
			message = err.Error()
		} else if _, parseErr := time.Parse("2006-01-02", from); parseErr != nil {
			message = "Enter analytics dates as YYYY-MM-DD"
		} else if _, parseErr = time.Parse("2006-01-02", to); parseErr != nil || from > to {
			message = "End date must be on or after the start date"
		} else {
			report, reportErr := (youtube.Client{}).Analytics(ctx, managed.account, youtube.AnalyticsQuery{
				StartDate: from,
				EndDate:   to,
				Metrics:   []string{"views", "estimatedMinutesWatched", "likes", "subscribersGained"},
				Dimension: "day",
				Limit:     200,
			})
			if reportErr != nil {
				message = reportErr.Error()
			} else {
				for _, col := range report.ColumnHeader {
					headers = append(headers, youtubeAnalyticsLabel(col.Name))
				}
				for _, row := range report.Rows {
					values := make([]string, 0, len(row))
					for _, raw := range row {
						var value any
						if json.Unmarshal(raw, &value) == nil {
							values = append(values, fmt.Sprint(value))
						} else {
							values = append(values, strings.Trim(string(raw), `"`))
						}
					}
					rows = append(rows, templates.AdminYouTubeAnalyticsRow{Values: values})
				}
				if len(rows) == 0 {
					message = "No analytics rows were returned for this date range."
				}
			}
		}
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.YouTubeAnalyticsResult(message, headers, rows), datastar.WithSelectorID("youtube-analytics-result"))
	}
}

func handleYouTubeVideo(dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		action := strings.TrimSpace(c.FormValue("action"))
		videoID := strings.TrimSpace(c.FormValue("video_id"))
		accountID := strings.TrimSpace(c.FormValue("account_id"))
		if videoID == "" {
			return patchYouTubeUploaded(c, "Enter a YouTube video id.", "", "", false)
		}
		if action == "delete" && c.FormValue("confirm") != "1" {
			return patchYouTubeUploaded(c, "Delete "+videoID+" from YouTube? Rewind keeps the archive.", accountID, videoID, true)
		}
		managed, err := loadYouTubeManagementAccount(ctx, dbc.Queries(ctx), accountID)
		if err != nil {
			return patchYouTubeUploaded(c, err.Error(), accountID, videoID, false)
		}
		client := youtube.Client{}
		switch action {
		case "delete":
			if err = client.DeleteVideo(ctx, managed.account, videoID); err != nil {
				return patchYouTubeUploaded(c, err.Error(), accountID, videoID, false)
			}
			message := "Deleted " + videoID + " from YouTube."
			if trackErr := youtube.UpdateTrackedVideoDeleted(ctx, dbc.Queries(ctx), videoID); trackErr != nil {
				message += " Rewind's upload record was not updated: " + trackErr.Error()
			}
			return patchYouTubeUploaded(c, message, accountID, videoID, false)
		case "captions":
			body, trackLang, captionErr := youtubeCaptionBody(ctx, dbc, c.FormValue("rewind_video_id"), c.FormValue("language"))
			if captionErr != nil {
				return patchYouTubeUploaded(c, captionErr.Error(), accountID, videoID, false)
			}
			track, captionErr := client.UploadCaptions(ctx, managed.account, videoID, trackLang, "Rewind", body)
			if captionErr != nil {
				return patchYouTubeUploaded(c, captionErr.Error(), accountID, videoID, false)
			}
			return patchYouTubeUploaded(c, "Uploaded captions "+track.Language+" for "+videoID+".", accountID, videoID, false)
		case "save":
			message, saveErr := saveYouTubeVideo(ctx, dbc, client, managed, videoID, c)
			if saveErr != nil {
				return patchYouTubeUploaded(c, saveErr.Error(), accountID, videoID, false)
			}
			return patchYouTubeUploaded(c, message, accountID, videoID, false)
		default:
			return patchYouTubeUploaded(c, "Choose save, captions, or delete.", accountID, videoID, false)
		}
	}
}

func saveYouTubeVideo(ctx context.Context, dbc *db.DatabaseConnection, client youtube.Client, managed youtubeManagementAccount, videoID string, c echo.Context) (string, error) {
	var notes []string
	update := youtube.VideoSnippetUpdate{}
	if title := strings.TrimSpace(c.FormValue("title")); title != "" {
		update.Title = &title
	}
	if description := strings.TrimSpace(c.FormValue("description")); description != "" {
		update.Description = &description
	}
	if raw := strings.TrimSpace(c.FormValue("tags")); raw != "" {
		tags := splitYouTubeTags(raw)
		update.Tags = &tags
	}
	if update.Title != nil || update.Description != nil || update.Tags != nil {
		if _, err := client.UpdateVideoSnippet(ctx, managed.account, videoID, update); err != nil {
			return "", err
		}
		notes = append(notes, "details")
	}
	if privacy := strings.TrimSpace(c.FormValue("privacy")); privacy != "" {
		if err := client.UpdateVideoVisibility(ctx, managed.account, managed.channelID, videoID, privacy, ""); err != nil {
			return "", err
		}
		normalized, publishAt, err := youtube.NormalizePrivacy(privacy, "", time.Now().UTC())
		if err != nil {
			return "", err
		}
		if err = youtube.UpdateTrackedVideoVisibility(ctx, dbc.Queries(ctx), videoID, normalized, publishAt); err != nil {
			return "", err
		}
		notes = append(notes, "visibility")
	}
	if playlistID := strings.TrimSpace(c.FormValue("playlist_id")); playlistID != "" {
		if _, err := client.AddVideoToPlaylist(ctx, managed.account, playlistID, videoID); err != nil {
			return "", err
		}
		notes = append(notes, "playlist")
	}
	if path := strings.TrimSpace(c.FormValue("thumbnail")); path != "" {
		if err := client.UpdateThumbnail(ctx, managed.account, videoID, path); err != nil {
			return "", err
		}
		notes = append(notes, "thumbnail")
	}
	if text := strings.TrimSpace(c.FormValue("comment")); text != "" {
		if _, err := client.PostComment(ctx, managed.account, videoID, text); err != nil {
			return "", err
		}
		notes = append(notes, "comment")
	}
	if len(notes) == 0 {
		return "", fmt.Errorf("enter a title, description, tags, visibility, playlist, thumbnail path, or comment")
	}
	return "Updated " + strings.Join(notes, ", ") + " for " + videoID + ".", nil
}

func splitYouTubeTags(raw string) []string {
	var tags []string
	for _, tag := range strings.Split(raw, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

func patchYouTubeUploaded(c echo.Context, message, accountID, videoID string, confirm bool) error {
	if !strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
		kind := "msg"
		if !confirm && (strings.Contains(strings.ToLower(message), "error") || strings.HasPrefix(message, "Enter ") || strings.HasPrefix(message, "Choose ")) {
			kind = "err"
		}
		return youtubeRedirect(c, kind, message)
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.YouTubeUploadedResult(message, accountID, videoID, confirm), datastar.WithSelectorID("youtube-uploaded-result"))
}

func youtubePanelName(raw string) string {
	switch strings.TrimSpace(raw) {
	case "account", "uploaded":
		return strings.TrimSpace(raw)
	default:
		return "uploads"
	}
}

func youtubeDeskPage(raw string) int {
	page, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || page < 1 {
		return 1
	}
	if page > 500 {
		return 500
	}
	return page
}

func loadYouTubeDeskData(ctx context.Context, dbc *db.DatabaseConnection, panel string, page int) ([]templates.AdminYouTubeRow, []templates.AdminYouTubeExportOption, bool, error) {
	if dbc == nil {
		return nil, nil, false, fmt.Errorf("database is required")
	}
	q := dbc.Queries(ctx)
	var accounts []templates.AdminYouTubeRow
	var err error
	if panel == "account" {
		accounts, err = loadAdminYouTube(ctx, q)
	} else {
		accounts, err = loadLocalYouTubeAccounts(ctx, q)
	}
	if err != nil {
		return nil, nil, false, err
	}
	if panel != "uploads" {
		return accounts, nil, false, nil
	}
	exports, hasMore, err := loadReadyYouTubeExportsPage(ctx, dbc, page)
	if err != nil {
		return accounts, nil, false, err
	}
	return accounts, exports, hasMore, nil
}

func loadLocalYouTubeAccounts(ctx context.Context, q *db.Queries) ([]templates.AdminYouTubeRow, error) {
	saved, err := youtube.ListAccounts(ctx, q)
	if err != nil {
		return nil, err
	}
	accounts := make([]templates.AdminYouTubeRow, 0, len(saved))
	for _, account := range saved {
		accounts = append(accounts, templates.AdminYouTubeRow{
			ID:              account.ID,
			Label:           account.Label,
			RewindChannelID: account.ChannelID,
			Active:          account.Active,
			Connected:       account.Connected,
		})
	}
	return accounts, nil
}

func loadReadyYouTubeExportsPage(ctx context.Context, dbc *db.DatabaseConnection, page int) ([]templates.AdminYouTubeExportOption, bool, error) {
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * youtubeDeskPageSize
	rows, err := dbc.Queries(ctx).ListNotUploaded(ctx, &db.ListNotUploadedParams{
		RowOffset:    int32(offset),
		RowLimit:     int32(youtubeDeskPageSize + 1),
		IsAdmin:      true,
		HideInflight: true,
	})
	if err != nil {
		return nil, false, err
	}
	hasMore := len(rows) > youtubeDeskPageSize
	if hasMore {
		rows = rows[:youtubeDeskPageSize]
	}
	var result []templates.AdminYouTubeExportOption
	for _, row := range rows {
		if row == nil {
			continue
		}
		result = append(result, youtubeExportOption(ctx, dbc.Queries(ctx), row))
	}
	return result, hasMore, nil
}

func youtubeExportOption(ctx context.Context, q *db.Queries, row *db.ListNotUploadedRow) templates.AdminYouTubeExportOption {
	opt := templates.AdminYouTubeExportOption{Kind: row.ExportKind, ID: row.ExportID.String(), Title: row.Title, Portrait: row.Portrait}
	if q == nil || !row.ProjectID.Valid {
		return opt
	}
	thumbID, err := q.GetProjectSelectedThumbnail(ctx, row.ProjectID)
	if err != nil || !thumbID.Valid {
		return opt
	}
	thumb, err := q.GetStitchThumbnail(ctx, thumbID)
	if err != nil || thumb == nil || thumb.Status != "rendered" {
		return opt
	}
	opt.Thumb = "/stitch/thumbnails/" + thumbID.String() + "/preview.jpg"
	return opt
}

func youtubeCaptionBody(ctx context.Context, dbc *db.DatabaseConnection, rewindVideoID, lang string) ([]byte, string, error) {
	var id pgtype.UUID
	if err := id.Scan(strings.TrimSpace(rewindVideoID)); err != nil || !id.Valid {
		return nil, "", fmt.Errorf("enter the Rewind video id for the stored transcript")
	}
	q := dbc.Queries(ctx)
	var row *db.VideoTranscript
	var err error
	trackLang := "en"
	if strings.TrimSpace(lang) == "" {
		row, err = q.GetVideoTranscript(ctx, id)
	} else {
		parsed, parseErr := golanguage.Parse(lang)
		if parseErr != nil {
			return nil, "", fmt.Errorf("language must be a BCP-47 tag")
		}
		trackLang = parsed.String()
		row, err = q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: id, Lang: language.Tag(parsed)})
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", fmt.Errorf("stored transcript was not found")
		}
		return nil, "", err
	}
	if row == nil {
		return nil, "", fmt.Errorf("stored transcript was not found")
	}
	if strings.TrimSpace(lang) == "" && golanguage.Tag(row.Lang) != golanguage.Und {
		trackLang = golanguage.Tag(row.Lang).String()
	}
	cues, err := captions.CuesFromStoredTranscript(row.Cues, row.Raw)
	if err != nil {
		return nil, "", err
	}
	body, err := youtube.CaptionFile(cues, "srt")
	if err != nil {
		return nil, "", err
	}
	return body, trackLang, nil
}
