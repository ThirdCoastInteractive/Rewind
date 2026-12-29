package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/analyze"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/catalog"
	"thirdcoast.systems/rewind/internal/channelid"
	"thirdcoast.systems/rewind/internal/cronspec"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/osint"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

const analyzerUnavailable = "Analyzer rollup is not available yet."

const analyzerWeeksUnavailable = "Weekly counts are not available yet."

// analyzerCatalogCron is 09:00 every day. cronspec.Validate accepts it:
// five-field standard cron, and the gap is 24h, above MinInterval.
const analyzerCatalogCron = "0 9 * * *"

// analyzerSelectSQL reads one stored channel_analyzer row.
// Availability is the avail_* counters. autopsy is analyze.Report JSON.
// uploads_by_month is YYYY-MM -> count, or [{"month","count"}].
// Counts are stored; this statement does not aggregate.
const analyzerSelectSQL = `
SELECT COALESCE(file_count, 0)::bigint,
       COALESCE(catalog_count, 0)::bigint,
       COALESCE(transcript_count, 0)::bigint,
       COALESCE(chat_video_count, 0)::bigint,
       COALESCE(coverage_sum, 0)::float8,
       COALESCE(coverage_n, 0)::bigint,
       COALESCE(avail_public, 0)::bigint,
       COALESCE(avail_unlisted, 0)::bigint,
       COALESCE(avail_members_only, 0)::bigint,
       COALESCE(avail_private, 0)::bigint,
       COALESCE(avail_deleted, 0)::bigint,
       COALESCE(avail_missing, 0)::bigint,
       COALESCE(avail_unknown, 0)::bigint,
       refreshed_at,
       autopsy,
       uploads_by_month,
       dirty_at
FROM channel_analyzer
WHERE channel_id = $1`

// analyzerEnsureSQL inserts a zero row when Analyze is opened.
// refreshed_at stays NULL until a worker fills the rollup.
const analyzerEnsureSQL = `
INSERT INTO channel_analyzer (channel_id, dirty_at)
VALUES ($1, NOW())
ON CONFLICT (channel_id) DO UPDATE SET dirty_at = COALESCE(channel_analyzer.dirty_at, NOW())`

const analyzerWeeksSQL = `
SELECT week_start,
       video_count::bigint,
       view_sum::bigint,
       like_sum::bigint,
       comment_sum::bigint
FROM channel_count_weeks
WHERE channel_id = $1
ORDER BY week_start`

// analyzerReadSQL returns the statements GET /channels/analyze runs against
// the rollup tables. It must not scan videos or compute sums.
func analyzerReadSQL() []string {
	return []string{analyzerSelectSQL, analyzerEnsureSQL, analyzerWeeksSQL}
}

type analyzerRollup struct {
	FileCount        int64
	CatalogCount     int64
	TranscriptCount  int64
	ChatVideoCount   int64
	CoverageSum      float64
	CoverageN        int64
	AvailPublic      int64
	AvailUnlisted    int64
	AvailMembersOnly int64
	AvailPrivate     int64
	AvailDeleted     int64
	AvailMissing     int64
	AvailUnknown     int64
	RefreshedAt      pgtype.Timestamptz
	Autopsy          []byte
	Uploads          []byte
	DirtyAt          pgtype.Timestamptz
}

type analyzerCount struct {
	Label string
	Value int64
}

// HandleAnalyzerPage serves GET /channels/analyze?name=<uploader>.
// It reads stored rollups only. A missing channel_analyzer row is inserted
// as zeros with refreshed_at left NULL. A missing table renders an error line.
func HandleAnalyzerPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		return renderAnalyzer(c, sm, dbc, "")
	}
}

// HandleAnalyzerKeep serves POST /channels/analyze/keep.
// It upserts a watched_channels row with capture catalog and does not enqueue media.
func HandleAnalyzerKeep(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		name := strings.TrimSpace(c.FormValue("uploader"))
		if name == "" {
			return c.Redirect(302, "/channels")
		}
		if err := cronspec.Validate(analyzerCatalogCron); err != nil {
			slog.Error("catalog keep schedule is invalid", "error", err)
			return renderAnalyzer(c, sm, dbc, "Catalog schedule is not valid.")
		}
		if msg := keepAnalyzerCatalog(c, dbc, userID); msg != "" {
			return renderAnalyzer(c, sm, dbc, msg)
		}
		return c.Redirect(302, "/channels/analyze?name="+url.QueryEscape(name))
	}
}

func renderAnalyzerIndex(c echo.Context, username string, dbc *db.DatabaseConnection) error {
	ctx := c.Request().Context()
	q := strings.TrimSpace(c.QueryParam("q"))
	var channels []*db.ListChannelsRow
	loadErr := ""
	fragment := c.Request().Header.Get("X-Rewind-Fragment") == "analyzer-index"
	if !fragment {
		return templates.AnalyzerIndex(username, q, nil, "Loading channels…").Render(ctx, c.Response())
	}
	if dbc == nil {
		loadErr = analyzerUnavailable
	} else {
		var filter *string
		if q != "" {
			filter = &q
		}
		rows, err := dbc.Queries(ctx).ListChannels(ctx, &db.ListChannelsParams{Sort: "videos", Filter: filter})
		if err != nil {
			slog.Error("analyzer channel list failed", "error", err)
			loadErr = "Couldn't load channels."
		} else {
			channels = rows
		}
	}
	if c.Request().Header.Get("X-Rewind-Fragment") == "analyzer-index" {
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.AnalyzerIndexForm(q), datastar.WithSelectorID("analyzer-index-form")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.AnalyzerIndexResults(channels, loadErr), datastar.WithSelectorID("analyzer-index-results")); err != nil {
			return err
		}
		return applyAnalyzerFragment(c, sse, "analyzer-index")
	}
	return templates.AnalyzerIndex(username, q, channels, loadErr).Render(ctx, c.Response())
}

func renderAnalyzer(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, actionErr string) error {
	_, username, err := sm.GetSession(c.Request())
	if err != nil {
		return c.Redirect(302, "/login")
	}
	name := strings.TrimSpace(c.QueryParam("name"))
	if name == "" {
		name = strings.TrimSpace(c.FormValue("uploader"))
	}
	if name == "" {
		if kind := analyzerFragmentKind(c); kind != "" && kind != "analyzer-index" {
			return analyzerFragmentQueryError(c, kind, "Pick a channel before searching.")
		}
		return renderAnalyzerIndex(c, username, dbc)
	}
	ctx := c.Request().Context()
	if dbc == nil {
		if kind := analyzerFragmentKind(c); kind != "" {
			return analyzerFragmentQueryError(c, kind, analyzerUnavailable)
		}
		return templates.AnalyzerPage(templates.AnalyzerPageData{
			Username:      username,
			Uploader:      name,
			LoadError:     analyzerUnavailable,
			ActionError:   actionErr,
			CoverageLabel: formatCoverage(0, 0),
		}).Render(ctx, c.Response())
	}
	q := dbc.Queries(ctx)
	overview, err := q.GetChannelOverview(ctx, name)
	if err != nil {
		if kind := analyzerFragmentKind(c); kind != "" {
			return analyzerFragmentQueryError(c, kind, "Couldn't load this channel.")
		}
		return c.Redirect(302, "/channels")
	}
	ch := lookupAnalyzerChannel(ctx, dbc, overview)
	var channelID pgtype.UUID
	if ch != nil {
		channelID = ch.ID
	}
	scopeLabel := "Scope: channel " + overview.Uploader
	if ch != nil && strings.TrimSpace(ch.Platform) != "" {
		scopeLabel += " · " + ch.Platform
	}
	page := templates.AnalyzerPageData{
		Username:        username,
		Uploader:        overview.Uploader,
		ChannelURL:      analyzerChannelURL(overview),
		SkipCatalog:     analyzerSkipCatalog(overview, ch),
		Following:       overview.WatchID.Valid,
		ActionError:     actionErr,
		ScopeFamily:     c.QueryParam("scope") == "family",
		ScopeLabel:      scopeLabel,
		ChannelScopeURL: analyzerScopeURL(overview.Uploader, ""),
		FamilyScopeURL:  analyzerScopeURL(overview.Uploader, "family"),
		ReportTitle:     time.Now().UTC().Format("January 2006") + " monthly report",
	}
	if channelID.Valid {
		page.ChannelID = channelID.String()
	}
	page.Search = analyzerSearchView(c, page.Uploader)
	searchFailed := false
	if kind := analyzerFragmentKind(c); kind == "" || kind == "analyzer-search" || kind == "analyzer-restore" {
		searchFailed = runAnalyzerSearch(c, dbc, ch, &page.Search)
	}

	page.Subject = templates.AnalyzerSubjectView{
		Name:      page.Uploader,
		ChannelID: page.ChannelID,
		Widen:     c.QueryParam("widen") == "1",
		RawQuery:  c.Request().URL.RawQuery,
	}
	page.Ask = templates.AnalyzerAskView{
		Name:     page.Uploader,
		Question: strings.TrimSpace(c.QueryParam("ask")),
	}
	if c.Request() != nil && c.Request().URL != nil {
		page.Ask.RawQuery = c.Request().URL.RawQuery
	}
	if common.LiveWorkspaceWrite() {
		page.Subject.Note = "Creator-wide analysis is unavailable until workspace-scoped analysis is configured."
	}
	if c.Request().Header.Get("X-Rewind-Fragment") == "analyzer-search" {
		if searchFailed {
			return analyzerFragmentQueryError(c, "analyzer-search", page.Search.Err)
		}
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.AnalyzerSearchContent(page.Search), datastar.WithSelectorID("analyzer-search-content")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.AnalyzerSubjectForm(page.Subject), datastar.WithSelectorID("analyzer-subject-form")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.AnalyzerAskForm(page.Ask), datastar.WithSelectorID("analyzer-ask-form")); err != nil {
			return err
		}

		query := c.Request().URL.Query()
		query.Del("datastar")
		path := c.Request().URL.Path
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		target, _ := json.Marshal(path)
		return sse.ExecuteScript(fmt.Sprintf("window.RewindFragmentForms?.applied('analyzer-search',%s)", target))
	}
	page.Mirrors = templates.AnalyzerMirrorsView{}
	if c.Request().Header.Get("X-Rewind-Fragment") == "analyzer-restore" {
		if searchFailed {
			return analyzerFragmentQueryError(c, "analyzer-restore", page.Search.Err)
		}
		fillAnalyzerTasks(c, dbc, ch, &page)
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.AnalyzerSearchContent(page.Search), datastar.WithSelectorID("analyzer-search-content")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.AnalyzerSubject(page.Subject), datastar.WithSelectorID("analyzer-subject")); err != nil {
			return err
		}
		if err := sse.PatchElementTempl(templates.AnalyzerAsk(page.Ask), datastar.WithSelectorID("analyzer-ask")); err != nil {
			return err
		}
		return applyAnalyzerFragment(c, sse, "analyzer-search")
	}

	if c.Request().Header.Get("X-Rewind-Fragment") == "analyzer-subject" || c.Request().Header.Get("X-Rewind-Fragment") == "analyzer-ask" {
		kind := c.Request().Header.Get("X-Rewind-Fragment")
		if kind == "analyzer-subject" && runAnalyzerSearch(c, dbc, ch, &page.Search) {
			return analyzerFragmentQueryError(c, "analyzer-subject", page.Search.Err)
		}
		fillAnalyzerTasks(c, dbc, ch, &page)
		common.SetSSEHeaders(c)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if kind == "analyzer-subject" {
			if err := sse.PatchElementTempl(templates.AnalyzerSearchContent(page.Search), datastar.WithSelectorID("analyzer-search-content")); err != nil {
				return err
			}
			if err := sse.PatchElementTempl(templates.AnalyzerAskForm(page.Ask), datastar.WithSelectorID("analyzer-ask-form")); err != nil {
				return err
			}

			if err := sse.PatchElementTempl(templates.AnalyzerSubject(page.Subject), datastar.WithSelectorID(kind)); err != nil {
				return err
			}
		} else {
			if err := sse.PatchElementTempl(templates.AnalyzerAsk(page.Ask), datastar.WithSelectorID(kind)); err != nil {
				return err
			}
		}
		return applyAnalyzerFragment(c, sse, kind)
	}
	fillAnalyzerTasks(c, dbc, ch, &page)

	eng, engErr := osint.LoadChannelEngagement(ctx, dbc.Pool, name, channelID)
	if engErr != nil {
		slog.Error("failed to load channel comment engagement", "error", engErr, "uploader", name)
	}
	page.Engagement = eng

	if !channelID.Valid {
		page.LoadError = "This uploader has no channel row yet, so analyzer counts cannot be stored."
		page.CoverageLabel = formatCoverage(0, 0)
		return templates.AnalyzerPage(page).Render(ctx, c.Response())
	}

	rollup, err := loadAnalyzerRollup(ctx, dbc, channelID)
	if err != nil {
		slog.Error("failed to read channel analyzer rollup", "error", err, "uploader", name, "channel_id", page.ChannelID)
		page.LoadError = analyzerUnavailable
		page.CoverageLabel = formatCoverage(0, 0)
		return templates.AnalyzerPage(page).Render(ctx, c.Response())
	}
	now := time.Now()
	rememberAnalyzerCreator(ctx, q, ch, &page)
	applyChannelSnapshotOpt(&page, rollup, analyzerChannelOptions(ctx, q, channelID), now)
	if page.ScopeFamily {
		if page.CreatorHref == "" {
			page.ScopeFamily = false
		} else {
			applyFamilySnapshot(ctx, q, ch, &page, now)
		}
	}

	weeks, err := loadAnalyzerWeeks(ctx, dbc, channelID)
	if err != nil {
		slog.Error("failed to read channel count weeks", "error", err, "uploader", name, "channel_id", page.ChannelID)
		page.LoadError = analyzerWeeksUnavailable
	} else {
		page.Weeks = weeks
		page.WeekMax = peakWeeks(weeks)
	}
	return templates.AnalyzerPage(page).Render(ctx, c.Response())
}

func keepAnalyzerCatalog(c echo.Context, dbc *db.DatabaseConnection, userID pgtype.UUID) string {
	if dbc == nil || dbc.Pool == nil {
		return "Could not keep this channel on a catalog schedule."
	}
	ctx := c.Request().Context()
	name := strings.TrimSpace(c.FormValue("uploader"))
	label := strings.TrimSpace(c.FormValue("label"))
	if label == "" {
		label = name
	}
	rawURL := strings.TrimSpace(c.FormValue("url"))
	q := dbc.Queries(ctx)
	overview, err := q.GetChannelOverview(ctx, name)
	if err != nil {
		return "Channel not found."
	}
	if rawURL == "" {
		rawURL = analyzerChannelURL(overview)
	}
	if rawURL == "" {
		return "Channel URL is required to keep a catalog follow."
	}
	ch := lookupAnalyzerChannel(ctx, dbc, overview)
	if ch == nil || !ch.ID.Valid {
		return "This uploader has no channel row yet."
	}
	if analyzerSkipCatalog(overview, ch) {
		return "This channel is not crawled."
	}
	if err = sqlcQueries(dbc.Pool).AnalyzerKeepArgs(ctx, userID, rawURL, label, analyzerCatalogCron, ch.ID); err != nil {
		slog.Error("failed to keep catalog follow", "error", err, "uploader", name)
		return "Could not keep this channel on a catalog schedule."
	}
	return ""
}

func analyzerChannelURL(overview *db.GetChannelOverviewRow) string {
	if overview == nil {
		return ""
	}
	if u := strings.TrimSpace(overview.ChannelURL); u != "" {
		return u
	}
	return strings.TrimSpace(overview.UploaderURL)
}

func analyzerSkipCatalog(overview *db.GetChannelOverviewRow, ch *db.Channel) bool {
	if overview == nil {
		return false
	}
	skip := catalog.SkipPlatform(channelid.PlatformFromSrc(overview.ChannelURL)) ||
		catalog.SkipPlatform(channelid.PlatformFromSrc(overview.UploaderURL))
	if ch != nil && catalog.SkipPlatform(ch.Platform) {
		skip = true
	}
	return skip
}

func loadAnalyzerRollup(ctx context.Context, dbc *db.DatabaseConnection, channelID pgtype.UUID) (analyzerRollup, error) {
	if dbc == nil || dbc.Pool == nil {
		return analyzerRollup{}, errors.New("database unavailable")
	}
	var row analyzerRollup
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).AnalyzerSelectArgs(ctx, channelID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&row.FileCount, v.Column1); err != nil {
			return err
		}
		if err = sqlcAssign(&row.CatalogCount, v.Column2); err != nil {
			return err
		}
		if err = sqlcAssign(&row.TranscriptCount, v.Column3); err != nil {
			return err
		}
		if err = sqlcAssign(&row.ChatVideoCount, v.Column4); err != nil {
			return err
		}
		if err = sqlcAssign(&row.CoverageSum, v.Column5); err != nil {
			return err
		}
		if err = sqlcAssign(&row.CoverageN, v.Column6); err != nil {
			return err
		}
		if err = sqlcAssign(&row.AvailPublic, v.Column7); err != nil {
			return err
		}
		if err = sqlcAssign(&row.AvailUnlisted, v.Column8); err != nil {
			return err
		}
		if err = sqlcAssign(&row.AvailMembersOnly, v.Column9); err != nil {
			return err
		}
		if err = sqlcAssign(&row.AvailPrivate, v.Column10); err != nil {
			return err
		}
		if err = sqlcAssign(&row.AvailDeleted, v.Column11); err != nil {
			return err
		}
		if err = sqlcAssign(&row.AvailMissing, v.Column12); err != nil {
			return err
		}
		if err = sqlcAssign(&row.AvailUnknown, v.Column13); err != nil {
			return err
		}
		if err = sqlcAssign(&row.RefreshedAt, v.RefreshedAt); err != nil {
			return err
		}
		if err = sqlcAssign(&row.Autopsy, v.Autopsy); err != nil {
			return err
		}
		if err = sqlcAssign(&row.Uploads, v.UploadsByMonth); err != nil {
			return err
		}
		if err = sqlcAssign(&row.DirtyAt, v.DirtyAt); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		if insErr := sqlcQueries(dbc.Pool).AnalyzerEnsureArgs(ctx, channelID); insErr != nil {
			return analyzerRollup{}, insErr
		}
		return analyzerRollup{}, nil
	}
	if err != nil {
		return analyzerRollup{}, err
	}
	return row, nil
}

func loadAnalyzerWeeks(ctx context.Context, dbc *db.DatabaseConnection, channelID pgtype.UUID) ([]templates.AnalyzerWeek, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	rows, err := sqlcQueries(dbc.Pool).AnalyzerWeeksArgs(ctx, channelID)
	if err != nil {
		return nil, err
	}
	var out []templates.AnalyzerWeek
	for _, sqlcRow := range rows {
		var start pgtype.Date
		var videos, views, likes, comments int64
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&start, sqlcRow.WeekStart); err != nil {
				return err
			}
			if err := sqlcAssign(&videos, sqlcRow.VideoCount); err != nil {
				return err
			}
			if err := sqlcAssign(&views, sqlcRow.ViewSum); err != nil {
				return err
			}
			if err := sqlcAssign(&likes, sqlcRow.LikeSum); err != nil {
				return err
			}
			if err := sqlcAssign(&comments, sqlcRow.CommentSum); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		label := ""
		if start.Valid {
			label = start.Time.UTC().Format("2006-01-02")
		}
		out = append(out, templates.AnalyzerWeek{
			Label:      label,
			VideoCount: videos,
			ViewSum:    views,
			LikeSum:    likes,
			CommentSum: comments,
		})
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func formatCoverage(sum float64, n int64) string {
	if n <= 0 {
		return "—"
	}
	avg := sum / float64(n)
	if avg >= 0 && avg <= 1 {
		return fmt.Sprintf("%.0f%%", avg*100)
	}
	return fmt.Sprintf("%.1f", avg)
}

func decodeAutopsy(raw []byte) (string, []analyze.Signal) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || bytes.Equal(raw, []byte("{}")) {
		return "", nil
	}
	var report analyze.Report
	if err := json.Unmarshal(raw, &report); err != nil {
		return "", nil
	}
	if report.Status == "" && len(report.Signals) == 0 {
		return "", nil
	}
	return report.Status, report.Signals
}

func parseLabeledCounts(raw []byte) []analyzerCount {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	switch raw[0] {
	case '{':
		var nums map[string]float64
		if err := json.Unmarshal(raw, &nums); err == nil && len(nums) > 0 {
			return countsFromMap(nums)
		}
		var nested map[string]map[string]any
		if err := json.Unmarshal(raw, &nested); err == nil && len(nested) > 0 {
			out := make([]analyzerCount, 0, len(nested))
			for label, obj := range nested {
				label = strings.TrimSpace(label)
				if label == "" || strings.HasPrefix(label, "$") || strings.HasPrefix(label, "_") {
					continue
				}
				out = append(out, analyzerCount{Label: label, Value: firstCount(obj)})
			}
			return out
		}
	case '[':
		var arr []map[string]any
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil
		}
		out := make([]analyzerCount, 0, len(arr))
		for _, obj := range arr {
			label := firstString(obj, "month", "ym", "label", "availability", "status", "name", "week")
			if label == "" || strings.HasPrefix(label, "$") || strings.HasPrefix(label, "_") {
				continue
			}
			out = append(out, analyzerCount{Label: label, Value: firstCount(obj)})
		}
		return out
	}
	return nil
}

func countsFromMap(nums map[string]float64) []analyzerCount {
	out := make([]analyzerCount, 0, len(nums))
	for label, n := range nums {
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		out = append(out, analyzerCount{Label: label, Value: int64(n)})
	}
	return out
}

func firstCount(obj map[string]any) int64 {
	for _, key := range []string{"count", "n", "videos", "video_count", "value"} {
		if v, ok := obj[key]; ok {
			return asInt64(v)
		}
	}
	_, video := obj["video"]
	_, live := obj["livestream"]
	_, short := obj["short"]
	if video || live || short {
		return asInt64(obj["video"]) + asInt64(obj["livestream"]) + asInt64(obj["short"])
	}
	return 0
}

func firstString(obj map[string]any, keys ...string) string {
	for _, key := range keys {
		s, ok := obj[key].(string)
		if ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0
		}
		return i
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		if err != nil {
			return 0
		}
		return i
	default:
		return 0
	}
}

func sortCountsByLabel(in []analyzerCount) []analyzerCount {
	sort.Slice(in, func(i, j int) bool { return in[i].Label < in[j].Label })
	return in
}

func sortCountsByValueDesc(in []analyzerCount) []analyzerCount {
	sort.Slice(in, func(i, j int) bool {
		if in[i].Value == in[j].Value {
			return in[i].Label < in[j].Label
		}
		return in[i].Value > in[j].Value
	})
	return in
}

func toMonths(in []analyzerCount) []templates.AnalyzerMonth {
	if len(in) == 0 {
		return nil
	}
	out := make([]templates.AnalyzerMonth, 0, len(in))
	for _, item := range in {
		out = append(out, templates.AnalyzerMonth{Label: item.Label, Count: item.Value})
	}
	return out
}

func analyzerSearchView(c echo.Context, name string) templates.AnalyzerSearchView {
	var q url.Values
	if c.Request() != nil && c.Request().URL != nil {
		q = c.Request().URL.Query()
	}
	layers, from, to, formats, availability := SearchLayersFromQuery(q)
	view := templates.AnalyzerSearchView{
		Name:         name,
		Widen:        c.QueryParam("widen") == "1",
		From:         from,
		To:           to,
		Formats:      formats,
		Availability: availability,
	}
	if len(layers) == 0 {
		return view
	}
	view.Layers = make([]templates.AnalyzerSearchLayer, len(layers))
	for i, layer := range layers {
		view.Layers[i] = templates.AnalyzerSearchLayer{
			Group:   layer.Group,
			Scope:   layer.Scope,
			Query:   layer.Query,
			Exclude: layer.Exclude,
		}
	}
	return view
}

func storedAvailability(row analyzerRollup) []templates.AnalyzerAvail {
	items := []templates.AnalyzerAvail{
		{Label: "public", Count: row.AvailPublic},
		{Label: "unlisted", Count: row.AvailUnlisted},
		{Label: "members only", Count: row.AvailMembersOnly},
		{Label: "private", Count: row.AvailPrivate},
		{Label: "deleted", Count: row.AvailDeleted},
		{Label: "missing", Count: row.AvailMissing},
		{Label: "unknown", Count: row.AvailUnknown},
	}
	out := make([]templates.AnalyzerAvail, 0, len(items))
	for _, item := range items {
		if item.Count > 0 {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func peakMonths(in []templates.AnalyzerMonth) int64 {
	var peak int64
	for _, item := range in {
		if item.Count > peak {
			peak = item.Count
		}
	}
	return peak
}

func peakWeeks(in []templates.AnalyzerWeek) int64 {
	var peak int64
	for _, item := range in {
		if item.VideoCount > peak {
			peak = item.VideoCount
		}
	}
	return peak
}

// Search is bounded by the existing analyzer service's 2000-match cap and 3s timeout.
// queryFailed is a transport or query error. Callers that already showed a result
// set must not replace it or acknowledge the failed query.
func runAnalyzerSearch(c echo.Context, dbc *db.DatabaseConnection, ch *db.Channel, view *templates.AnalyzerSearchView) (queryFailed bool) {
	layers, from, to, formats, availability := SearchLayersFromQuery(c.Request().URL.Query())
	hasQuery := false
	for _, layer := range layers {
		if strings.TrimSpace(layer.Query) != "" && !layer.Exclude {
			hasQuery = true
		}
	}
	if !hasQuery {
		return false
	}
	if common.LiveWorkspaceWrite() {
		view.Err = "Transcript search is unavailable until workspace-scoped analysis is configured."
		return false
	}
	if ch == nil || !ch.ID.Valid || dbc == nil || dbc.Pool == nil {
		view.Err = "Link a channel before searching."
		return false
	}
	result, err := analyzer.Search(c.Request().Context(), dbc.Pool, analyzer.Request{ChannelIDs: analyzerScopeIDs(c, dbc, ch), Layers: analyzerLayers(layers), From: dayPtr(from), To: dayPtr(to), Formats: formats, Availability: availability})
	if err != nil {
		view.Err = searchNote(err)
		slog.Error("analyzer search", "error", err)
		return true
	}
	view.Matched, view.Partial = result.Matched, result.Partial
	for _, month := range result.Months {
		view.Months = append(view.Months, templates.AnalyzerSearchMonth{Month: month.Month, Format: month.Format, Videos: month.Videos})
	}
	hits := result.Hits
	if len(hits) > 30 {
		hits = hits[:30]
	}
	for _, hit := range hits {
		view.Hits = append(view.Hits, templates.AnalyzerSearchHit{Title: hit.Title, Format: hit.Format, Media: hit.Media, Src: hit.Src, VideoID: hit.VideoID.String(), When: hit.Upload.Format("2006-01-02"), Scope: hit.Scope, Snippet: hit.Snippet, StartSec: hit.StartSec})
	}
	return false
}

func analyzerFragmentKind(c echo.Context) string {
	if c == nil || c.Request() == nil {
		return ""
	}
	return c.Request().Header.Get("X-Rewind-Fragment")
}

func analyzerFragmentStatusKind(kind string) string {
	switch kind {
	case "analyzer-restore":
		return "analyzer-search"
	case "analyzer-index", "analyzer-search", "analyzer-subject", "analyzer-ask":
		return kind
	default:
		return "analyzer-search"
	}
}

func analyzerFragmentBridge(kind string) string {
	if kind == "analyzer-index" {
		return "analyzer-index"
	}
	return "analyzer-search"
}

func analyzerFragmentPath(c echo.Context) string {
	query := c.Request().URL.Query()
	query.Del("datastar")
	path := c.Request().URL.Path
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return path
}

// analyzerFragmentQueryError reports a failed in-page query without patching
// the previous result markup or calling applied().
func analyzerFragmentQueryError(c echo.Context, kind, message string) error {
	if strings.TrimSpace(message) == "" {
		message = "Search failed."
	}
	common.SetSSEHeaders(c)
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	target, _ := json.Marshal(analyzerFragmentPath(c))
	text, _ := json.Marshal(message)
	script := fmt.Sprintf("(() => { const bridge = document.querySelector('[data-fragment-request=%q]'); if (!bridge || bridge.dataset.url !== %s) return; const status = document.querySelector('[data-fragment-status=%q]'); if (status) status.replaceChildren(document.createTextNode(%s)); })()", analyzerFragmentBridge(kind), target, analyzerFragmentStatusKind(kind), text)
	return sse.ExecuteScript(script)
}

func analyzerLayers(in []SearchLayer) []analyzer.Layer {
	out := make([]analyzer.Layer, 0, len(in))
	for _, layer := range in {
		out = append(out, analyzer.Layer{Group: layer.Group, Scope: layer.Scope, Query: layer.Query, Exclude: layer.Exclude})
	}
	return out
}

func applyAnalyzerFragment(c echo.Context, sse *datastar.ServerSentEventGenerator, kind string) error {
	target, _ := json.Marshal(analyzerFragmentPath(c))
	return sse.ExecuteScript(fmt.Sprintf("window.RewindFragmentForms?.applied('%s',%s)", kind, target))
}
func fillAnalyzerTasks(c echo.Context, dbc *db.DatabaseConnection, ch *db.Channel, page *templates.AnalyzerPageData) {
	if common.LiveWorkspaceWrite() {
		page.Subject.Note = "Creator-wide analysis is unavailable until workspace-scoped analysis is configured."
		if page.Ask.Question != "" {
			page.Ask.Err = "Transcript answers are unavailable until workspace-scoped analysis is configured."
		}
		return
	}
	if ch == nil {
		return
	}
	ids := analyzerScopeIDs(c, dbc, ch)
	if page.Subject.Widen && ch.CreatorID.Valid {
		channels, err := dbc.Queries(c.Request().Context()).ListChannelsByCreator(c.Request().Context(), ch.CreatorID)
		if err == nil {
			for _, channel := range channels {
				page.Subject.Links = append(page.Subject.Links, templates.AnalyzerChannelLink{Name: channel.Uploader, Platform: channel.Platform, Href: "/channels/analyze?name=" + url.QueryEscape(channel.Uploader)})
			}
		}
	}
	if page.Ask.Question != "" {
		desk := templates.CreatorDesk{}
		answerDesk(c.Request().Context(), dbc, ids, analyzerAskForm(c, page.Ask.Question), &desk)
		page.Ask.Answer, page.Ask.Err = desk.Answer, desk.AskErr
		for _, hit := range desk.Hits {
			page.Ask.Citations = append(page.Ask.Citations, templates.AnalyzerCitation{Title: hit.Title, Snippet: hit.Snippet, Href: hit.Href})
		}
	}
}

func analyzerScopeIDs(c echo.Context, dbc *db.DatabaseConnection, ch *db.Channel) []pgtype.UUID {
	ids := []pgtype.UUID{ch.ID}
	if c.QueryParam("widen") == "1" && ch.CreatorID.Valid {
		channels, err := dbc.Queries(c.Request().Context()).ListChannelsByCreator(c.Request().Context(), ch.CreatorID)
		if err == nil {
			ids = nil
			for _, channel := range channels {
				ids = append(ids, channel.ID)
			}
		}
	}
	return ids
}
func analyzerAskForm(c echo.Context, question string) deskForm {
	layers, from, to, formats, availability := SearchLayersFromQuery(c.Request().URL.Query())
	form := deskForm{Ask: question, From: from, To: to, Formats: formats, Avails: availability}
	for _, layer := range layers {
		form.Layers = append(form.Layers, deskLayer{Group: layer.Group, Scope: layer.Scope, Query: layer.Query, Exclude: layer.Exclude})
	}
	return form
}
