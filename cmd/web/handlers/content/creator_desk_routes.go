package content

import (
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/videoshows"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

// RegisterCreatorDesk registers the creator analysis policy and title-link fragments.
// The creator page and the videos grid are already registered. apiGroup is the
// existing /api group; ready-to-clip stays on GET /api/videos/index.
func RegisterCreatorDesk(pages *echo.Group, apiGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if pages == nil {
		return
	}
	_ = apiGroup
	pages.GET("/creators/:id/analysis", handleCreatorAnalysis(sm, dbc))
	pages.POST("/creators/:id/analysis", handleCreatorAnalysisSave(sm, dbc))
	pages.POST("/creators/:id/episodes/link/preview", handleCreatorEpisodeLink(sm, dbc, true))
	pages.POST("/creators/:id/episodes/link", handleCreatorEpisodeLink(sm, dbc, false))
}

type creatorAnalysisSignals struct {
	AutoAnalyze         bool    `json:"autoAnalyze"`
	AnalysisTranscribe  bool    `json:"analysisTranscribe"`
	AnalysisAudioEvents bool    `json:"analysisAudioEvents"`
	AnalysisDiarize     bool    `json:"analysisDiarize"`
	AnalyzePriority     float64 `json:"analyzePriority"`
}

type episodeLinkSignals struct {
	ChannelID    string  `json:"episodeChannelId"`
	TitleRegex   string  `json:"episodeTitleRegex"`
	EpisodeRegex string  `json:"episodeEpisodeRegex"`
	Page         float64 `json:"episodesPage"`
}

type showTitleRow struct {
	ID       pgtype.UUID
	Title    string
	TenantID pgtype.UUID
}

type showTitleMatch struct {
	ID      pgtype.UUID
	Title   string
	Episode *int32
}

func handleCreatorAnalysis(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, err := requireCreatorAdmin(c, sm, dbc); err != nil {
			return err
		}
		creator, err := loadDeskCreator(c, dbc)
		if err != nil {
			return err
		}
		return patchCreatorAnalysis(c, creator.ID.String(), analysisPolicy(creator))
	}
}

func handleCreatorAnalysisSave(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, err := requireCreatorAdmin(c, sm, dbc); err != nil {
			return err
		}
		creator, err := loadDeskCreator(c, dbc)
		if err != nil {
			return err
		}
		var sig creatorAnalysisSignals
		if err = datastar.ReadSignals(c.Request(), &sig); err != nil {
			policy := analysisPolicy(creator)
			policy.Notice = "Could not read the form."
			policy.Error = true
			return patchCreatorAnalysis(c, creator.ID.String(), policy)
		}
		policy := postedAnalysisPolicy(creator, sig)
		analyses, err := clipready.NormalizeAnalyses(selectedAnalyses(sig))
		if err != nil {
			policy.Notice = err.Error()
			policy.Error = true
			return patchCreatorAnalysis(c, creator.ID.String(), policy)
		}
		priority, err := wholePriority(sig.AnalyzePriority)
		if err != nil {
			policy.Notice = err.Error()
			policy.Error = true
			return patchCreatorAnalysis(c, creator.ID.String(), policy)
		}
		policy.Priority = priority
		ctx := c.Request().Context()
		row, err := dbc.Queries(ctx).UpdateCreatorAnalysis(ctx, &db.UpdateCreatorAnalysisParams{
			AutoAnalyze:     sig.AutoAnalyze,
			AnalyzePriority: priority,
			Analyses:        analyses,
			ID:              creator.ID,
		})
		if err != nil || row == nil {
			slog.Error("update creator analysis", "error", err, "creator_id", creator.ID)
			policy.Notice = "Could not save this policy."
			policy.Error = true
			return patchCreatorAnalysis(c, creator.ID.String(), policy)
		}
		saved := analysisPolicy(&db.Creator{AutoAnalyze: row.AutoAnalyze, AnalyzePriority: row.AnalyzePriority, Analyses: row.Analyses})
		saved.Notice = "Saved. The next archived file uses this policy."
		return patchCreatorAnalysis(c, creator.ID.String(), saved)
	}
}

func handleCreatorEpisodeLink(sm *auth.SessionManager, dbc *db.DatabaseConnection, preview bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		if dbc == nil || dbc.Pool == nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not link videos")
		}
		creator, err := loadDeskCreator(c, dbc)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		tenant := creatorRequestTenant(c)
		channels, channelErr := showTitleSourceChannels(c, q, tenant)
		if channelErr != nil {
			slog.Error("list creator channels for title link", "error", channelErr, "creator_id", creator.ID)
		}
		link := templates.CreatorEpisodeLink{Page: 1}
		var sig episodeLinkSignals
		if err = datastar.ReadSignals(c.Request(), &sig); err != nil {
			link.Notice = "Could not read the form."
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		if channelErr != nil {
			link.Notice = "Could not load channels."
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		link.ChannelID = strings.TrimSpace(sig.ChannelID)
		link.TitleRegex = sig.TitleRegex
		link.EpisodeRegex = sig.EpisodeRegex
		link.Page = signalPage(sig.Page)
		channelID, err := common.ParseUUID(link.ChannelID)
		if err != nil || !containsChannel(channels, channelID) {
			link.Notice = "Choose a channel."
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		if strings.TrimSpace(link.TitleRegex) == "" {
			link.Notice = "Enter a title pattern."
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		rows, err := channelVideosForLink(c, q, channelID, tenant)
		if err != nil {
			slog.Error("list channel videos for title link", "error", err, "creator_id", creator.ID)
			link.Notice = publicLinkErr(err)
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		workspace, err := oneWorkspaceTenant(tenant, rows)
		if err != nil {
			link.Notice = publicLinkErr(err)
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		matches, err := matchShowTitles(rows, link.TitleRegex, link.EpisodeRegex)
		if err != nil {
			link.Notice = publicLinkErr(err)
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		if len(matches) == 0 {
			link.Notice = "No titles matched."
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		inputs := make([]videoshows.LinkInput, 0, len(matches))
		for _, match := range matches {
			inputs = append(inputs, videoshows.LinkInput{
				VideoID:       match.ID,
				ShowCreatorID: creator.ID,
				Source:        "manual",
				EpisodeNumber: match.Episode,
				CreatedBy:     userID.String(),
			})
		}
		results, err := videoshows.New(dbc.Pool).LinkTitleMatches(ctx, workspace, inputs, preview)
		if err != nil {
			slog.Error("link show videos by title", "error", err, "creator_id", creator.ID, "preview", preview)
			link.Notice = "Could not link these videos."
			link.Error = true
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		link.Preview, link.NewLinks = episodePreview(matches, results)
		if preview {
			link.Notice = fmt.Sprintf("%d new links, %d existing assignments preserved.", link.NewLinks, len(matches)-link.NewLinks)
			return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
		}
		link.Preview = nil
		link.Notice = fmt.Sprintf("Linked %d videos. Preserved %d existing assignments.", link.NewLinks, len(matches)-link.NewLinks)
		return patchCreatorEpisodes(c, dbc, creator.ID, channels, link)
	}
}

func requireCreatorAdmin(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (pgtype.UUID, error) {
	userID, _, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if dbc == nil || dbc.Pool == nil {
		return pgtype.UUID{}, echo.NewHTTPError(http.StatusInternalServerError, "could not load analysis policy")
	}
	if err = runtimecfg.RequireAdmin(c.Request().Context(), dbc, userID); err != nil {
		return pgtype.UUID{}, echo.NewHTTPError(http.StatusForbidden, "administrator access required")
	}
	return userID, nil
}

func loadDeskCreator(c echo.Context, dbc *db.DatabaseConnection) (*db.Creator, error) {
	id, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return nil, err
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError, "creator not found")
	}
	creator, err := dbc.Queries(c.Request().Context()).GetCreator(c.Request().Context(), id)
	if err != nil || creator == nil {
		return nil, echo.NewHTTPError(http.StatusNotFound, "creator not found")
	}
	return creator, nil
}

func patchCreatorAnalysis(c echo.Context, creatorID string, policy templates.CreatorAnalysisPolicy) error {
	common.SetSSEHeaders(c)
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.CreatorAnalysisForm(creatorID, policy), datastar.WithSelectorID("creator-analysis"))
}

func patchCreatorEpisodes(c echo.Context, dbc *db.DatabaseConnection, creatorID pgtype.UUID, channels []*db.Channel, link templates.CreatorEpisodeLink) error {
	if link.Page < 1 {
		link.Page = 1
	}
	episodes, more, err := loadCreatorEpisodes(c.Request().Context(), dbc.Queries(c.Request().Context()), creatorID, creatorRequestTenant(c), link.Page)
	if err != nil {
		slog.Warn("list creator episodes after title link", "error", err, "creator_id", creatorID)
		episodes, more = nil, false
	}
	common.SetSSEHeaders(c)
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.CreatorEpisodes(creatorID.String(), episodes, link.Page, more, channels, link), datastar.WithSelectorID("creator-episodes"))
}

func analysisPolicy(creator *db.Creator) templates.CreatorAnalysisPolicy {
	policy := templates.CreatorAnalysisPolicy{Priority: plugin.PriorityFresh}
	if creator == nil {
		return policy
	}
	policy.AutoAnalyze = creator.AutoAnalyze
	policy.Priority = creator.AnalyzePriority
	if clipready.ValidatePriority(policy.Priority) != nil {
		policy.Priority = plugin.PriorityFresh
	}
	for _, kind := range creator.Analyses {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case clipready.KindTranscribe:
			policy.Transcribe = true
		case clipready.KindAudioEvents:
			policy.AudioEvents = true
		case clipready.KindDiarize:
			policy.Diarize = true
		}
	}
	return policy
}

func postedAnalysisPolicy(creator *db.Creator, sig creatorAnalysisSignals) templates.CreatorAnalysisPolicy {
	policy := analysisPolicy(creator)
	policy.AutoAnalyze = sig.AutoAnalyze
	policy.Transcribe = sig.AnalysisTranscribe
	policy.AudioEvents = sig.AnalysisAudioEvents
	policy.Diarize = sig.AnalysisDiarize
	if priority, err := wholePriority(sig.AnalyzePriority); err == nil {
		policy.Priority = priority
	}
	return policy
}

func selectedAnalyses(sig creatorAnalysisSignals) []string {
	var out []string
	if sig.AnalysisTranscribe {
		out = append(out, clipready.KindTranscribe)
	}
	if sig.AnalysisAudioEvents {
		out = append(out, clipready.KindAudioEvents)
	}
	if sig.AnalysisDiarize {
		out = append(out, clipready.KindDiarize)
	}
	return out
}

func wholePriority(v float64) (int32, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < math.MinInt32 || v > math.MaxInt32 {
		return 0, clipready.ValidatePriority(0)
	}
	priority := int32(v)
	return priority, clipready.ValidatePriority(priority)
}

func signalPage(v float64) int {
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < 1 {
		return 1
	}
	if v > 100000 {
		return 100000
	}
	return int(v)
}

func containsChannel(channels []*db.Channel, id pgtype.UUID) bool {
	if !id.Valid {
		return false
	}
	for _, ch := range channels {
		if ch != nil && ch.ID == id {
			return true
		}
	}
	return false
}

func showTitleSourceChannels(c echo.Context, q *db.Queries, tenant pgtype.UUID) ([]*db.Channel, error) {
	ctx := c.Request().Context()
	perVideo := !builtin.OSSGuards()
	rows, err := q.ListShowTitleSourceChannels(ctx, &db.ListShowTitleSourceChannelsParams{TenantID: tenant, CheckVideoAccess: perVideo})
	if err != nil {
		return nil, err
	}
	// Custom authorization can restrict individual videos within a workspace.
	// Offer a source only when the user can edit an archived video on it.
	available := make([]*db.Channel, 0, len(rows))
	for _, row := range rows {
		allowed := !perVideo
		for _, videoID := range row.VideoIds {
			if common.AllowVideo(c, plugin.ActionVideoWrite, videoID.String()) {
				allowed = true
				break
			}
		}
		if allowed {
			available = append(available, &db.Channel{ID: row.ID, Platform: row.Platform, Uploader: row.Uploader, IdentityKey: row.IdentityKey, CanonicalURL: row.CanonicalURL})
		}
	}
	return available, nil
}

func channelVideosForLink(c echo.Context, q *db.Queries, channelID, tenant pgtype.UUID) ([]showTitleRow, error) {
	rows, err := q.ListChannelVideosForShowLink(c.Request().Context(), &db.ListChannelVideosForShowLinkParams{
		ChannelID: channelID,
		TenantID:  tenant,
		RowLimit:  10001,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) > 10000 {
		return nil, fmt.Errorf("channel has more than 10000 videos; narrow the channel scope")
	}
	out := make([]showTitleRow, 0, len(rows))
	for _, row := range rows {
		if row == nil || !common.AllowVideo(c, plugin.ActionVideoWrite, row.ID.String()) {
			continue
		}
		out = append(out, showTitleRow{ID: row.ID, Title: row.Title, TenantID: row.TenantID})
	}
	return out, nil
}

func oneWorkspaceTenant(scoped pgtype.UUID, rows []showTitleRow) (pgtype.UUID, error) {
	if scoped.Valid {
		return scoped, nil
	}
	if len(rows) == 0 {
		return pgtype.UUID{}, nil
	}
	tenant := rows[0].TenantID
	for _, row := range rows[1:] {
		if row.TenantID != tenant {
			return pgtype.UUID{}, fmt.Errorf("channel spans multiple workspaces; specify a workspace")
		}
	}
	return tenant, nil
}

// matchShowTitles applies the link_show_videos_by_title rule.
// titleRegex selects rows. The first capture group on episodeRegex, or else
// titleRegex, must be a positive episode number when that group is present.
func matchShowTitles(rows []showTitleRow, titleRegex, episodeRegex string) ([]showTitleMatch, error) {
	titleRE, err := regexp.Compile(titleRegex)
	if err != nil {
		return nil, fmt.Errorf("invalid title_regex: %w", err)
	}
	var episodeRE *regexp.Regexp
	if strings.TrimSpace(episodeRegex) != "" {
		episodeRE, err = regexp.Compile(episodeRegex)
		if err != nil {
			return nil, fmt.Errorf("invalid episode_regex: %w", err)
		}
		if episodeRE.NumSubexp() == 0 {
			return nil, fmt.Errorf("episode_regex must provide a capture group")
		}
	}
	matches := make([]showTitleMatch, 0)
	for _, row := range rows {
		if !titleRE.MatchString(row.Title) {
			continue
		}
		episodePattern := titleRE
		if episodeRE != nil {
			episodePattern = episodeRE
		}
		found := episodePattern.FindStringSubmatch(row.Title)
		var number *int32
		if episodeRE != nil && len(found) < 2 {
			return nil, fmt.Errorf("episode_regex did not match a capture for %q", row.Title)
		}
		if len(found) > 1 && strings.TrimSpace(found[1]) != "" {
			n, convErr := strconv.ParseInt(found[1], 10, 32)
			if convErr != nil || n <= 0 {
				return nil, fmt.Errorf("episode capture for %q must be a positive integer", row.Title)
			}
			v := int32(n)
			number = &v
		} else if episodeRE != nil {
			return nil, fmt.Errorf("episode_regex capture for %q must be a positive integer", row.Title)
		}
		matches = append(matches, showTitleMatch{ID: row.ID, Title: row.Title, Episode: number})
	}
	return matches, nil
}

func episodePreview(matches []showTitleMatch, results []videoshows.MutationResult) ([]templates.CreatorEpisodeMatch, int) {
	out := make([]templates.CreatorEpisodeMatch, 0, len(matches))
	changes := 0
	for i, match := range matches {
		result := results[i]
		item := templates.CreatorEpisodeMatch{VideoID: match.ID.String(), Title: match.Title}
		switch result.Action {
		case "already_linked":
			item.Status = "Already linked"
		case "other_show":
			item.Status = "Assigned to another show"
		case "upsert":
			item.Status = "New link"
		}
		if result.Changed {
			changes++
		}
		if result.EpisodeNumber != nil {
			item.Status += fmt.Sprintf(" · #%d", *result.EpisodeNumber)
		}
		out = append(out, item)
	}
	return out, changes
}

func publicLinkErr(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "invalid title_regex"),
		strings.HasPrefix(msg, "invalid episode_regex"),
		strings.HasPrefix(msg, "episode_regex"),
		strings.HasPrefix(msg, "episode capture"),
		msg == "channel has more than 10000 videos; narrow the channel scope",
		msg == "channel spans multiple workspaces; specify a workspace":
		return msg
	default:
		return "Could not link these videos."
	}
}
