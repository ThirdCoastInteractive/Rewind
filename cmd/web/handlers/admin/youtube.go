package admin

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
)

// HandleAdminYouTubePage serves GET /admin/youtube.
// The open panel comes from the query. The first paint reads the local account
// list and one page of exports. Playlist and analytics calls stay on their posts.
func HandleAdminYouTubePage(_ *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		panel := youtubePanelName(c.QueryParam("panel"))
		page := youtubeDeskPage(c.QueryParam("page"))
		selected := strings.TrimSpace(c.QueryParam("export"))
		username, _ := c.Get("currentUsername").(string)
		_, alertMsg := webhookAlert(c)
		accounts, exports, hasMore, err := loadYouTubeDeskData(ctx, dbc, panel, page)
		if err != nil {
			slog.Error("load admin YouTube desk", "error", err)
			alertMsg = "Could not load YouTube."
		}
		return templates.YouTubeDesk(username, panel, alertMsg, accounts, exports, page, hasMore, selected, youtubeRedirectURI(c)).Render(ctx, c.Response())
	}
}

func loadReadyYouTubeExports(ctx context.Context, dbc *db.DatabaseConnection) ([]templates.AdminYouTubeExportOption, error) {
	if dbc == nil {
		return nil, fmt.Errorf("database is required")
	}
	rows, err := dbc.Queries(ctx).ListNotUploaded(ctx, &db.ListNotUploadedParams{RowOffset: 0, RowLimit: 100, IsAdmin: true, HideInflight: true})
	if err != nil {
		return nil, err
	}
	var result []templates.AdminYouTubeExportOption
	for _, row := range rows {
		if row == nil {
			continue
		}
		result = append(result, youtubeExportOption(ctx, dbc.Queries(ctx), row))
	}
	return result, nil
}

type youtubeManagementAccount struct {
	account   youtube.Account
	channelID string
}

func loadYouTubeManagementAccount(ctx context.Context, q *db.Queries, rawID string) (youtubeManagementAccount, error) {
	var id pgtype.UUID
	if err := id.Scan(rawID); err != nil || !id.Valid {
		return youtubeManagementAccount{}, fmt.Errorf("invalid YouTube account")
	}
	row, err := q.GetYouTubeAccountSecrets(ctx, id)
	if err != nil || row == nil || !row.Active || strings.TrimSpace(row.RefreshToken) == "" {
		return youtubeManagementAccount{}, fmt.Errorf("YouTube account is not connected")
	}
	status := (youtube.Client{}).CheckAccounts(ctx, []youtube.Account{{ClientID: row.ClientID, ClientSecret: row.ClientSecret, RefreshToken: row.RefreshToken}})
	if len(status) != 1 || !status[0].TokenValid || strings.TrimSpace(status[0].ChannelID) == "" {
		return youtubeManagementAccount{}, fmt.Errorf("YouTube account needs to be connected before managing videos")
	}
	return youtubeManagementAccount{account: youtube.Account{ClientID: row.ClientID, ClientSecret: row.ClientSecret, RefreshToken: row.RefreshToken}, channelID: status[0].ChannelID}, nil
}

func youtubeAnalyticsLabel(value string) string {
	switch value {
	case "day":
		return "Date"
	case "views":
		return "Views"
	case "estimatedMinutesWatched":
		return "Watch minutes"
	case "likes":
		return "Likes"
	case "subscribersGained":
		return "Subscribers gained"
	default:
		return value
	}
}

func HandleAdminYouTubeVisibility(dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		if strings.TrimSpace(c.FormValue("privacy")) == "" {
			return youtubeManagementResponse(c, "error", "Choose a visibility")
		}
		managed, err := loadYouTubeManagementAccount(ctx, dbc.Queries(ctx), c.FormValue("account_id"))
		if err == nil {
			err = (youtube.Client{}).UpdateVideoVisibility(ctx, managed.account, managed.channelID, strings.TrimSpace(c.FormValue("video_id")), strings.TrimSpace(c.FormValue("privacy")), strings.TrimSpace(c.FormValue("publish_at")))
		}
		if err != nil {
			return youtubeManagementResponse(c, "error", err.Error())
		}
		privacy, publishAt, _ := youtube.NormalizePrivacy(c.FormValue("privacy"), c.FormValue("publish_at"), time.Now().UTC())
		if err = youtube.UpdateTrackedVideoVisibility(ctx, dbc.Queries(ctx), strings.TrimSpace(c.FormValue("video_id")), privacy, publishAt); err != nil {
			return youtubeManagementResponse(c, "error", err.Error())
		}
		return youtubeManagementResponse(c, "success", "YouTube video visibility updated")
	}
}

func HandleAdminYouTubePlaylistAdd(dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		managed, err := loadYouTubeManagementAccount(ctx, dbc.Queries(ctx), c.FormValue("account_id"))
		if err == nil {
			result, addErr := (youtube.Client{}).AddVideoToPlaylist(ctx, managed.account, strings.TrimSpace(c.FormValue("playlist_id")), strings.TrimSpace(c.FormValue("video_id")))
			err = addErr
			if err == nil && result.AlreadyPresent {
				return youtubeManagementResponse(c, "success", "Video is already in that playlist")
			}
		}
		if err != nil {
			return youtubeManagementResponse(c, "error", err.Error())
		}
		return youtubeManagementResponse(c, "success", "Video added to playlist")
	}
}

func HandleAdminYouTubePublish(dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx := c.Request().Context()
		if strings.EqualFold(strings.TrimSpace(c.FormValue("confirm")), "true") {
			ctx = youtube.WithReuploadConfirm(ctx)
		}
		q := dbc.Queries(ctx)
		var exportID, accountID pgtype.UUID
		if err := exportID.Scan(strings.TrimSpace(c.FormValue("export_id"))); err != nil || !exportID.Valid {
			return youtubeManagementResponse(c, "error", "Choose a valid ready export")
		}
		if err := accountID.Scan(strings.TrimSpace(c.FormValue("account_id"))); err != nil || !accountID.Valid {
			return youtubeManagementResponse(c, "error", "Choose a connected YouTube account")
		}
		row, err := q.GetYouTubeAccountSecrets(ctx, accountID)
		if err != nil || row == nil || !row.Active || strings.TrimSpace(row.RefreshToken) == "" {
			return youtubeManagementResponse(c, "error", "YouTube account is not connected")
		}
		rows, err := q.ListActiveYouTubeCredentials(ctx)
		if err != nil {
			return youtubeManagementResponse(c, "error", "Could not load YouTube accounts")
		}
		export, err := youtube.ResolveExport(ctx, q, exportID)
		if err != nil {
			return youtubeManagementResponse(c, "error", err.Error())
		}
		publishChannel := row.ChannelID
		if export.ChannelID.Valid {
			publishChannel = export.ChannelID
		}
		chosen, err := youtube.PickAccount(rows, publishChannel)
		if err != nil || chosen.ClientID != row.ClientID || chosen.ClientSecret != row.ClientSecret || chosen.RefreshToken != row.RefreshToken {
			return youtubeManagementResponse(c, "error", "Bind this YouTube account to the export's Rewind channel before publishing, so the selected channel is used")
		}
		tags := []string{}
		for _, tag := range strings.Split(c.FormValue("tags"), ",") {
			if tag = strings.TrimSpace(tag); tag != "" {
				tags = append(tags, tag)
			}
		}
		notifySubscribers := youtubeNotifySubscribersFormValue(c.FormValue("notify_subscribers"))
		result, err := youtube.Publish(ctx, dbc, youtube.Client{}, export, c.FormValue("title"), c.FormValue("description"), tags, c.FormValue("privacy"), c.FormValue("publish_at"), publishChannel, c.FormValue("playlist"), strings.TrimSpace(c.FormValue("thumbnail")), notifySubscribers, c.FormValue("shorts") == "true")
		if err != nil {
			return youtubeManagementResponse(c, "error", err.Error())
		}
		if result["published"] != true {
			message, _ := result["message"].(string)
			if strings.TrimSpace(message) == "" {
				message = "Upload did not start."
			}
			return youtubeManagementResponse(c, "error", message)
		}
		videoID, _ := result["youtube_video_id"].(string)
		message := "YouTube accepted the upload"
		if videoID == "" {
			if result["published"] == true {
				message = "YouTube upload is already recorded"
			}
		} else {
			message += ": " + videoID
		}
		if warning, ok := result["warning"].(string); ok && strings.TrimSpace(warning) != "" {
			message += ". Warning: " + warning
		}
		return youtubePublishResponse(c, dbc, "success", message, videoID)
	}
}

func youtubeNotifySubscribersFormValue(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), "true")
}

func HandleAdminYouTubeStudioEdit() echo.HandlerFunc {
	return func(c echo.Context) error {
		url := youtubeStudioEditURL(strings.TrimSpace(c.QueryParam("video_id")))
		if url == "" {
			return c.String(http.StatusBadRequest, "invalid YouTube video id")
		}
		return c.Redirect(http.StatusFound, url)
	}
}

func youtubeStudioEditURL(videoID string) string {
	if len(videoID) != 11 {
		return ""
	}
	for _, char := range videoID {
		if !(char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '_' || char == '-') {
			return ""
		}
	}
	return "https://studio.youtube.com/video/" + videoID + "/edit"
}

// HandleAdminYouTubeSave serves POST /admin/youtube.
func HandleAdminYouTubeSave(_ *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		var channel pgtype.UUID
		if raw := strings.TrimSpace(c.FormValue("channel_id")); raw != "" {
			if err := channel.Scan(raw); err != nil {
				return youtubeActionResponse(c, dbc, "error", "Rewind channel id must be a UUID")
			}
		}
		ctx := c.Request().Context()
		if _, err := youtube.SaveAccount(ctx, dbc.Queries(ctx), c.FormValue("label"), channel, c.FormValue("client_id"), c.FormValue("client_secret"), c.FormValue("refresh_token")); err != nil {
			return youtubeActionResponse(c, dbc, "error", err.Error())
		}
		return youtubeActionResponse(c, dbc, "success", "YouTube account saved")
	}
}

// HandleAdminYouTubeDeactivate serves POST /admin/youtube/:id/deactivate.
func HandleAdminYouTubeDeactivate(_ *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return youtubeRedirect(c, "err", "Invalid YouTube account id")
		}
		ctx := c.Request().Context()
		if err = dbc.Queries(ctx).DeactivateYouTubeAccount(ctx, id); err != nil {
			slog.Error("deactivate youtube account", "error", err)
			return youtubeActionResponse(c, dbc, "error", "Could not deactivate the YouTube account")
		}
		return youtubeActionResponse(c, dbc, "success", "YouTube account deactivated")
	}
}

// HandleAdminYouTubeConnect serves GET /admin/youtube/:id/connect.
func HandleAdminYouTubeConnect(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sm == nil || sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(http.StatusForbidden, "forbidden")
		}
		if youtubeRedirectURI(c) == "" {
			return c.String(http.StatusServiceUnavailable, "BASE_URL is invalid")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return youtubeRedirect(c, "err", "Invalid YouTube account id")
		}
		ctx := c.Request().Context()
		row, err := dbc.Queries(ctx).GetYouTubeAccountSecrets(ctx, id)
		if err != nil || row == nil || strings.TrimSpace(row.ClientID) == "" || strings.TrimSpace(row.ClientSecret) == "" {
			return youtubeRedirect(c, "err", "YouTube client credentials are missing")
		}
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.String(http.StatusForbidden, "forbidden")
		}
		state, err := newYouTubeState(row.ID.String(), userID, time.Now())
		if err != nil {
			return c.String(http.StatusServiceUnavailable, "OAuth configuration unavailable")
		}
		setYouTubeStateCookie(c, state, time.Now())
		return c.Redirect(http.StatusFound, youtube.AuthURL(row.ClientID, youtubeRedirectURI(c), state))
	}
}

// HandleAdminYouTubeCallback serves GET /admin/youtube/callback.
func HandleAdminYouTubeCallback(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		accountID, err := validateYouTubeState(c, sm, time.Now())
		if err != nil {
			return c.String(http.StatusForbidden, "invalid oauth state")
		}
		setYouTubeStateCookie(c, "", time.Now())
		if strings.TrimSpace(c.QueryParam("error")) != "" {
			return youtubeRedirect(c, "err", "YouTube authorization was declined")
		}
		code := strings.TrimSpace(c.QueryParam("code"))
		if code == "" {
			return youtubeRedirect(c, "err", "YouTube authorization is incomplete")
		}
		redirect := youtubeRedirectURI(c)
		if redirect == "" {
			return c.String(http.StatusServiceUnavailable, "BASE_URL is invalid")
		}
		var id pgtype.UUID
		if err = id.Scan(accountID); err != nil {
			return c.String(http.StatusForbidden, "invalid oauth account")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		row, err := q.GetYouTubeAccountSecrets(ctx, id)
		if err != nil || row == nil {
			return youtubeRedirect(c, "err", "YouTube account was not found")
		}
		refresh, err := youtube.Exchange(ctx, nil, row.ClientID, row.ClientSecret, code, redirect, "")
		if err != nil {
			return youtubeRedirect(c, "err", "YouTube did not return a refresh token")
		}
		if err = q.SetYouTubeRefreshToken(ctx, &db.SetYouTubeRefreshTokenParams{RefreshToken: refresh, ID: id}); err != nil {
			return youtubeRedirect(c, "err", "Could not save the YouTube refresh token")
		}
		return youtubeRedirect(c, "msg", "YouTube account connected")
	}
}

func loadAdminYouTube(ctx context.Context, q *db.Queries) ([]templates.AdminYouTubeRow, error) {
	saved, err := youtube.ListAccounts(ctx, q)
	if err != nil {
		return nil, err
	}
	accounts := make([]templates.AdminYouTubeRow, 0, len(saved))
	checkIndexes := make([]int, 0, len(saved))
	checkAccounts := make([]youtube.Account, 0, len(saved))
	for _, account := range saved {
		row := templates.AdminYouTubeRow{ID: account.ID, Label: account.Label, RewindChannelID: account.ChannelID, Active: account.Active, Connected: account.Connected}
		if account.Active && account.Connected {
			var id pgtype.UUID
			if err := id.Scan(account.ID); err != nil {
				return nil, err
			}
			secrets, err := q.GetYouTubeAccountSecrets(ctx, id)
			if err != nil {
				return nil, err
			}
			if secrets == nil {
				return nil, fmt.Errorf("YouTube account %s was not found", account.ID)
			}
			checkIndexes = append(checkIndexes, len(accounts))
			checkAccounts = append(checkAccounts, youtube.Account{ClientID: secrets.ClientID, ClientSecret: secrets.ClientSecret, RefreshToken: secrets.RefreshToken})
		}
		accounts = append(accounts, row)
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	statuses := (youtube.Client{HTTP: &http.Client{Timeout: 9 * time.Second}}).CheckAccounts(checkCtx, checkAccounts)
	cancel()
	for i, status := range statuses {
		row := &accounts[checkIndexes[i]]
		row.YouTubeChannelID = status.ChannelID
		row.YouTubeChannelName = status.ChannelName
		row.NeedsReconnect = status.NeedsReconnect
		row.StatusMessage = status.Message
		row.TokenValid = status.TokenValid
	}
	return accounts, nil
}

func youtubeRedirect(c echo.Context, kind, msg string) error {
	return c.Redirect(http.StatusFound, "/admin/youtube?"+kind+"="+url.QueryEscape(msg))
}

func youtubeActionResponse(c echo.Context, dbc *db.DatabaseConnection, alertType, alertMsg string) error {
	if c.Request().Header.Get("Datastar-Request") == "" {
		kind := "msg"
		if alertType == "error" {
			kind = "err"
		}
		return youtubeRedirect(c, kind, alertMsg)
	}
	ctx := c.Request().Context()
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err := sse.PatchElementTempl(templates.AdminYouTubeAlert(alertType, alertMsg), datastar.WithSelectorID("youtube-alerts")); err != nil {
		return err
	}
	if alertType != "success" {
		return nil
	}
	accounts, err := loadAdminYouTube(ctx, dbc.Queries(ctx))
	if err != nil {
		return err
	}
	if err := sse.PatchElementTempl(templates.AdminYouTubeAccounts(accounts), datastar.WithSelectorID("youtube-accounts")); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.AdminYouTubeForm(youtubeRedirectURI(c)), datastar.WithSelectorID("youtube-account-save"))
}

func youtubeManagementResponse(c echo.Context, alertType, alertMsg string) error {
	if c.Request().Header.Get("Datastar-Request") == "" {
		kind := "msg"
		if alertType == "error" {
			kind = "err"
		}
		return youtubeRedirect(c, kind, alertMsg)
	}
	if c.FormValue("patch_row") == "1" {
		exportID := strings.TrimSpace(c.FormValue("export_id"))
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.ExportUploadNotice(exportID, alertMsg), datastar.WithSelectorID("job-"+exportID+"-upload"))
	}
	if c.FormValue("patch_panel") == "1" {
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.YouTubePanelNotice(alertMsg), datastar.WithSelectorID("youtube-publish-result"))
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.AdminYouTubeAlert(alertType, alertMsg), datastar.WithSelectorID("youtube-alerts"))
}

func youtubePublishResponse(c echo.Context, dbc *db.DatabaseConnection, alertType, alertMsg, videoID string) error {
	if c.Request().Header.Get("Datastar-Request") == "" {
		kind := "msg"
		if alertType == "error" {
			kind = "err"
		}
		return youtubeRedirect(c, kind, alertMsg)
	}
	if c.FormValue("patch_row") == "1" {
		exportID := strings.TrimSpace(c.FormValue("export_id"))
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.ExportUploadNotice(exportID, alertMsg), datastar.WithSelectorID("job-"+exportID+"-upload"))
	}
	if c.FormValue("patch_panel") == "1" {
		ctx := c.Request().Context()
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		accounts, exports, hasMore, err := loadYouTubeDeskData(ctx, dbc, "uploads", 1)
		if err == nil {
			if err = sse.PatchElementTempl(templates.YouTubePanel("uploads", accounts, exports, 1, hasMore, "", youtubeRedirectURI(c)), datastar.WithSelectorID("youtube-panel"), datastar.WithModeReplace()); err != nil {
				return err
			}
		}
		return sse.PatchElementTempl(templates.YouTubePanelNotice(alertMsg), datastar.WithSelectorID("youtube-publish-result"))
	}
	ctx := c.Request().Context()
	accounts, err := loadAdminYouTube(ctx, dbc.Queries(ctx))
	if err != nil {
		return err
	}
	exports, err := loadReadyYouTubeExports(ctx, dbc)
	if err != nil {
		return err
	}
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	if err = sse.PatchElementTempl(templates.AdminYouTubeAlert(alertType, alertMsg), datastar.WithSelectorID("youtube-alerts")); err != nil {
		return err
	}
	if err = sse.PatchElementTempl(templates.AdminYouTubeManagement(accounts, exports, "", nil, "", "", "", nil, nil), datastar.WithSelectorID("youtube-management")); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.AdminYouTubePublishResult(videoID), datastar.WithSelectorID("youtube-publish-result"))
}
