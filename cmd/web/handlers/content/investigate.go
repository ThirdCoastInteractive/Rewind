package content

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/comments"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoid"
	"thirdcoast.systems/rewind/pkg/encryption"
	"thirdcoast.systems/rewind/pkg/utils/commentfmt"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// visibleChat is the display form of a commenter name or chat line.
func visibleChat(s string) string {
	return commentfmt.NormalizeEmotes(s)
}

// HandleInvestigatePage serves GET /investigate — watchlist, open flags, campaigns, search.
func HandleInvestigatePage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		ctx := c.Request().Context()

		// The search box GETs this URL as a DataStar fragment. Shell navigation
		// sends the same Datastar-Request header, and must render the page.
		navigating, _ := ctx.Value(ctxkeys.PageNavigation).(bool)
		if !navigating && c.Request().Header.Get("X-Rewind-Fragment") == "" && strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
			var sig struct {
				Query string `json:"investigateQuery"`
			}
			_ = datastar.ReadSignals(c.Request(), &sig)
			hits := searchCommenters(ctx, dbc, strings.TrimSpace(sig.Query))
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			return sse.PatchElementTempl(templates.InvestigateSearchResults(hits), datastar.WithSelectorID("investigate-search-results"))
		}

		fragment := c.Request().Header.Get("X-Rewind-Fragment")
		data := templates.InvestigateIndexData{Username: username, Notice: strings.TrimSpace(c.QueryParam("notice"))}
		if fragment == "investigate-enrichment" {
			data.Watchlist = loadWatchlist(ctx, dbc, userID)
			data.Flags = loadOpenFlags(ctx, dbc)
			data.Campaigns = loadRecentCampaigns(ctx, dbc, 25)
			data.Graph = templates.PruneInvestigateGraph(
				buildInvestigateGraph(ctx, dbc, data.Watchlist, campaignLinkedFlags(data.Flags), data.Campaigns, data.Flags),
				90,
			)
			data.Commenters = loadCommenterCards(ctx, dbc, data.Flags, data.Watchlist)
			common.SetSSEHeaders(c)
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
				templates.InvestigateEnrichment(data),
				datastar.WithSelectorID("investigate-enrichment"),
				datastar.WithModeReplace(),
			)
		}
		if fragment == "investigate-data" {
			data.Watchlist = loadWatchlist(ctx, dbc, userID)
			data.Flags = loadOpenFlags(ctx, dbc)
			data.Campaigns = loadRecentCampaigns(ctx, dbc, 25)
			common.SetSSEHeaders(c)
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			if err := sse.PatchElementTempl(templates.InvestigateCore(data), datastar.WithSelectorID("investigate-core"), datastar.WithModeReplace()); err != nil {
				return err
			}
			target, _ := json.Marshal(c.Request().URL.RequestURI())
			return sse.ExecuteScript(fmt.Sprintf("window.RewindFragmentForms?.applied('investigate-data',%s)", target))
		}
		data.Deferred = true
		return templates.Investigate(data).Render(ctx, c.Response())
	}
}

// HandleInvestigateCommenterPage serves GET /investigate/commenters/:id.
func HandleInvestigateCommenterPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/investigate")
		}
		ctx := c.Request().Context()
		dossier, ok := loadCommenterDossier(ctx, dbc, userID, id)
		if !ok {
			return c.Redirect(302, "/investigate")
		}
		return templates.InvestigateCommenter(dossier, username).Render(ctx, c.Response())
	}
}

// HandleInvestigateCampaignPage serves GET /investigate/campaigns/:id.
func HandleInvestigateCampaignPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return c.Redirect(302, "/investigate")
		}
		ctx := c.Request().Context()
		camp, ok := loadCampaignDetail(ctx, dbc, id)
		if !ok {
			return c.Redirect(302, "/investigate")
		}
		return templates.InvestigateCampaign(camp, username).Render(ctx, c.Response())
	}
}

// HandleInvestigateWatch serves POST /api/investigate/commenters/:id/watch.
func HandleInvestigateWatch(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		note := strings.TrimSpace(c.FormValue("note"))
		ctx := c.Request().Context()
		err = sqlcQueries(dbc.Pool).InvestigateHandleInvestigateWatchArgs(ctx, userID, id, note)
		if err != nil {
			slog.Error("investigate watch failed", "error", err, "commenter_id", id)
			return err
		}
		return respondInvestigateCommenterAction(c, dbc, userID, id)
	}
}

// HandleInvestigateUnwatch serves POST /api/investigate/commenters/:id/unwatch.
func HandleInvestigateUnwatch(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		err = sqlcQueries(dbc.Pool).InvestigateHandleInvestigateUnwatchArgs(ctx, userID, id)
		if err != nil {
			slog.Error("investigate unwatch failed", "error", err, "commenter_id", id)
			return err
		}
		return respondInvestigateCommenterAction(c, dbc, userID, id)
	}
}

// HandleInvestigateDismissFlag serves POST /api/investigate/flags/:id/dismiss.
func HandleInvestigateDismissFlag(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		err = sqlcQueries(dbc.Pool).InvestigateHandleInvestigateDismissFlagArgs(ctx, id, userID)
		if err != nil {
			slog.Error("investigate dismiss flag failed", "error", err, "flag_id", id)
			return err
		}
		redir := strings.TrimSpace(c.FormValue("redirect"))
		if redir == "" {
			redir = "/investigate"
		}
		if c.Request().Header.Get("X-Rewind-Investigate") == "flag" {
			flags := loadOpenFlags(ctx, dbc)
			if strings.HasPrefix(redir, "/investigate/commenters/") {
				commenter, err := common.ParseUUID(strings.TrimPrefix(redir, "/investigate/commenters/"))
				if err != nil {
					return err
				}
				flags = loadCommenterFlags(ctx, dbc, commenter)
			} else {
				redir = "/investigate"
			}
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.InvestigateOpenFlags(flags, redir))
		}
		return c.Redirect(302, redir)
	}
}

// HandleInvestigateLinkCommenters serves POST /api/investigate/commenters/:id/link
// (kind=user assertion that two commenters are the same actor; a_id < b_id).
func HandleInvestigateLinkCommenters(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		otherRaw := strings.TrimSpace(c.FormValue("other_id"))
		if otherRaw == "" {
			otherRaw = strings.TrimSpace(c.FormValue("commenter_id"))
		}
		other, err := common.ParseUUID(otherRaw)
		if err != nil || !other.Valid {
			return echo.NewHTTPError(400, "invalid other commenter id")
		}
		if id.String() == other.String() {
			return echo.NewHTTPError(400, "cannot link a commenter to itself")
		}
		ctx := c.Request().Context()
		err = sqlcQueries(dbc.Pool).InvestigateHandleInvestigateLinkCommentersArgs(ctx, id, other, userID)
		if err != nil {
			slog.Error("investigate link commenters failed", "error", err, "a", id, "b", other)
			return err
		}
		if c.Request().Header.Get("X-Rewind-Investigate") == "link" {
			return datastar.NewSSE(c.Response(), c.Request()).PatchElements(`<p id="investigate-link-` + id.String() + `-` + other.String() + `" role="status">Same actor assertion saved.</p>`)
		}
		return c.Redirect(302, "/investigate/commenters/"+id.String())
	}
}

// HandleInvestigateIndexXReplies fetches public replies for an archived X status URL.
func HandleInvestigateIndexXReplies(sm *auth.SessionManager, dbc *db.DatabaseConnection, encMgr *encryption.Manager) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		rawURL := strings.TrimSpace(c.FormValue("url"))
		normalized, canon, nerr := videoid.NormalizeSourceURL(rawURL)
		if nerr != nil || canon != "x.com" || !strings.Contains(normalized, "/status/") {
			return c.Redirect(302, "/investigate?notice="+url.QueryEscape("Not an X status URL."))
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		video, err := q.SelectVideoBySrc(ctx, &db.SelectVideoBySrcParams{Src: normalized, TenantID: db.OSSTenant()})
		if err != nil {
			return c.Redirect(302, "/investigate?notice="+url.QueryEscape("Archive that X post first, then index replies."))
		}
		client := ytdlp.New()
		if cookies, cerr := q.GetUserCookies(ctx, userID); cerr == nil && len(cookies) > 0 {
			client.Cookies = netscapeCookies(encMgr, cookies)
		}
		err = comments.IndexXReplies(ctx, q, client, video.ID, normalized)
		if err != nil {
			return c.Redirect(302, "/investigate?notice="+url.QueryEscape(err.Error()))
		}
		return c.Redirect(302, "/investigate?notice="+url.QueryEscape("Indexed public replies."))
	}
}

func netscapeCookies(encMgr *encryption.Manager, cookies []*db.GetUserCookiesRow) string {
	if len(cookies) == 0 {
		return ""
	}
	lines := []string{"# Netscape HTTP Cookie File"}
	for _, cookie := range cookies {
		val := cookie.Value
		if err := encryption.Decrypt(encMgr, &val); err != nil {
			continue
		}
		plain, ok := val.Get()
		if !ok {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s\t%d\t%s\t%s",
			cookie.Domain, cookie.Flag, cookie.Path, cookie.Secure, cookie.Expiration, cookie.Name, plain))
	}
	return strings.Join(lines, "\n")
}

func loadWatchlist(ctx context.Context, dbc *db.DatabaseConnection, userID pgtype.UUID) []templates.InvestigateWatchItem {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadWatchlistArgs(ctx, userID)
	if err != nil {
		slog.Error("investigate load watchlist", "error", err)
		return nil
	}
	var out []templates.InvestigateWatchItem
	for _, sqlcRow := range rows {
		var item templates.InvestigateWatchItem
		var commenterID pgtype.UUID
		var createdAt, lastSeen time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&commenterID, sqlcRow.CommenterID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Note, sqlcRow.Note); err != nil {
				return err
			}
			if err := sqlcAssign(&createdAt, sqlcRow.CreatedAt); err != nil {
				return err
			}
			if err := sqlcAssign(&item.DisplayName, sqlcRow.DisplayName); err != nil {
				return err
			}
			if err := sqlcAssign(&item.AuthorID, sqlcRow.AuthorID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Source, sqlcRow.Source); err != nil {
				return err
			}
			if err := sqlcAssign(&item.CommentCount, sqlcRow.CommentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&lastSeen, sqlcRow.LastSeen); err != nil {
				return err
			}
			if err := sqlcAssign(&item.VideoCount, sqlcRow.Count); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("investigate scan watchlist", "error", err)
			continue
		}
		item.CommenterID = commenterID.String()
		item.DisplayName = visibleChat(item.DisplayName)
		item.LastSeen = formatTS(lastSeen)
		out = append(out, item)
	}
	return out
}

func loadCommenterCards(ctx context.Context, dbc *db.DatabaseConnection, flags []templates.InvestigateFlagItem, watch []templates.InvestigateWatchItem) []templates.InvestigateCommenterCard {
	kindByID := map[string]string{}
	var ids []pgtype.UUID
	for _, f := range flags {
		if f.CommenterID == "" {
			continue
		}
		if _, seen := kindByID[f.CommenterID]; seen {
			continue
		}
		var id pgtype.UUID
		if err := id.Scan(f.CommenterID); err != nil || !id.Valid {
			continue
		}
		kindByID[f.CommenterID] = f.Kind
		ids = append(ids, id)
		if len(ids) == 40 {
			break
		}
	}
	if len(ids) == 0 {
		return nil
	}
	watching := map[string]bool{}
	for _, w := range watch {
		watching[w.CommenterID] = true
	}
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterCardsArgs(ctx, ids)
	if err != nil {
		slog.Error("investigate commenter cards", "error", err)
		return nil
	}
	var cards []templates.InvestigateCommenterCard
	var picked []pgtype.UUID
	for _, sqlcRow := range rows {
		var card templates.InvestigateCommenterCard
		var id pgtype.UUID
		var firstSeen time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&card.DisplayName, sqlcRow.DisplayName); err != nil {
				return err
			}
			if err := sqlcAssign(&card.AuthorID, sqlcRow.AuthorID); err != nil {
				return err
			}
			if err := sqlcAssign(&card.CommentCount, sqlcRow.CommentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&firstSeen, sqlcRow.FirstSeen); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("investigate commenter card scan", "error", err)
			continue
		}
		card.ID = id.String()
		card.DisplayName = visibleChat(card.DisplayName)
		card.FirstSeen = formatTS(firstSeen)
		card.FlagKind = kindByID[card.ID]
		card.Watching = watching[card.ID]
		cards = append(cards, card)
		picked = append(picked, id)
	}
	if err != nil {
		slog.Error("investigate commenter cards", "error", err)
	}
	if len(cards) == 0 {
		return nil
	}
	fillCommenterCardCounts(ctx, dbc, cards, picked)
	return cards
}

func fillCommenterCardCounts(ctx context.Context, dbc *db.DatabaseConnection, cards []templates.InvestigateCommenterCard, ids []pgtype.UUID) {
	byID := map[string]int{}
	for i := range cards {
		byID[cards[i].ID] = i
		cards[i].Activity = make([]int, 30)
	}
	counts, err := sqlcQueries(dbc.Pool).InvestigateFillCommenterCardCountsArgs(ctx, ids)
	if err != nil {
		slog.Error("investigate commenter card video counts", "error", err)
		return
	}
	for _, sqlcRow := range counts {
		var id string
		var n int64
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.CommenterID); err != nil {
				return err
			}
			if err := sqlcAssign(&n, sqlcRow.Count); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		if idx, ok := byID[id]; ok {
			cards[idx].VideoCount = n
		}
	}
	rows, err := sqlcQueries(dbc.Pool).InvestigateFillCommenterCardCounts2Args(ctx, ids)
	if err != nil {
		slog.Error("investigate commenter card activity", "error", err)
		return
	}
	for _, sqlcRow := range rows {
		var id string
		var ago int
		var n int64
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.CommenterID); err != nil {
				return err
			}
			if err := sqlcAssign(&ago, sqlcRow.Column2); err != nil {
				return err
			}
			if err := sqlcAssign(&n, sqlcRow.Count); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		idx, ok := byID[id]
		if !ok || ago < 0 || ago > 29 {
			continue
		}
		day := 29 - ago
		cards[idx].Activity[day] = int(n)
		if cards[idx].Activity[day] > cards[idx].ActivityMax {
			cards[idx].ActivityMax = cards[idx].Activity[day]
		}
	}
}

func loadCommenterActivity(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) ([]int, int) {
	days := make([]int, 30)
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterActivityArgs(ctx, id)
	if err != nil {
		slog.Error("investigate commenter activity", "error", err)
		return days, 0
	}
	max := 0
	for _, sqlcRow := range rows {
		var ago int
		var n int64
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&ago, sqlcRow.Ago); err != nil {
				return err
			}
			if err := sqlcAssign(&n, sqlcRow.Count); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("investigate commenter activity scan", "error", err)
			continue
		}
		if ago < 0 || ago > 29 {
			continue
		}
		days[29-ago] = int(n)
		if int(n) > max {
			max = int(n)
		}
	}
	return days, max
}

func loadOpenFlags(ctx context.Context, dbc *db.DatabaseConnection) []templates.InvestigateFlagItem {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadOpenFlags(ctx)
	if err != nil {
		slog.Error("investigate load open flags", "error", err)
		return nil
	}
	var out []templates.InvestigateFlagItem
	for _, sqlcRow := range rows {
		var item templates.InvestigateFlagItem
		var flagID pgtype.UUID
		var commenterID, videoID, campaignID pgtype.UUID
		var evidence []byte
		var createdAt time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&flagID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Kind, sqlcRow.Kind); err != nil {
				return err
			}
			if err := sqlcAssign(&commenterID, sqlcRow.CommenterID); err != nil {
				return err
			}
			if err := sqlcAssign(&videoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&campaignID, sqlcRow.CampaignID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Score, sqlcRow.Score); err != nil {
				return err
			}
			if err := sqlcAssign(&evidence, sqlcRow.Evidence); err != nil {
				return err
			}
			if err := sqlcAssign(&createdAt, sqlcRow.CreatedAt); err != nil {
				return err
			}
			if err := sqlcAssign(&item.CommenterName, sqlcRow.DisplayName); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("investigate scan flag", "error", err)
			continue
		}
		item.ID = flagID.String()
		if commenterID.Valid {
			item.CommenterID = commenterID.String()
		}
		if videoID.Valid {
			item.VideoID = videoID.String()
		}
		if campaignID.Valid {
			item.CampaignID = campaignID.String()
		}
		item.CommenterName = visibleChat(item.CommenterName)
		item.Evidence = evidenceText(evidence)
		item.PeerID = sockPeerID(item.CommenterID, evidence)
		item.CreatedAt = formatTS(createdAt)
		out = append(out, item)
	}
	return out
}

func loadRecentCampaigns(ctx context.Context, dbc *db.DatabaseConnection, limit int) []templates.InvestigateCampaignItem {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadRecentCampaignsArgs(ctx, limit)
	if err != nil {
		slog.Error("investigate load campaigns", "error", err)
		return nil
	}
	var out []templates.InvestigateCampaignItem
	for _, sqlcRow := range rows {
		var item templates.InvestigateCampaignItem
		var id pgtype.UUID
		var firstSeen, lastSeen time.Time
		var evidence []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Kind, sqlcRow.Kind); err != nil {
				return err
			}
			if err := sqlcAssign(&item.NormalizedText, sqlcRow.NormalizedText); err != nil {
				return err
			}
			if err := sqlcAssign(&firstSeen, sqlcRow.FirstSeen); err != nil {
				return err
			}
			if err := sqlcAssign(&lastSeen, sqlcRow.LastSeen); err != nil {
				return err
			}
			if err := sqlcAssign(&item.CommentCount, sqlcRow.CommentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&item.CommenterCount, sqlcRow.CommenterCount); err != nil {
				return err
			}
			if err := sqlcAssign(&item.VideoCount, sqlcRow.VideoCount); err != nil {
				return err
			}
			if err := sqlcAssign(&evidence, sqlcRow.Evidence); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			slog.Error("investigate scan campaign", "error", err)
			continue
		}
		item.ID = id.String()
		item.NormalizedText = visibleChat(item.NormalizedText)
		item.FirstSeen = formatTS(firstSeen)
		item.LastSeen = formatTS(lastSeen)
		item.Evidence = evidenceText(evidence)
		out = append(out, item)
	}
	return out
}

// commenterLookup is an indexable search. Name uses the display-name trigram
// index. Author id is a prefix. Profile URLs match the URL exactly, plus an
// id parsed out of the path. Leading-wildcard OR across all three columns
// seq-scanned the commenter table.
type commenterLookup struct {
	nameLike string
	idPrefix string
	urlExact string
}

func planCommenterLookup(query string) (commenterLookup, bool) {
	query = strings.TrimSpace(query)
	if len([]rune(query)) < 2 {
		return commenterLookup{}, false
	}
	if looksLikeProfileURL(query) {
		id := pathAuthorID(query)
		look := commenterLookup{urlExact: query}
		if len([]rune(id)) >= 2 {
			look.idPrefix = likeLiteral(id)
		}
		return look, look.urlExact != "" || look.idPrefix != ""
	}
	lit := likeLiteral(query)
	return commenterLookup{nameLike: lit, idPrefix: lit}, true
}

func looksLikeProfileURL(q string) bool {
	l := strings.ToLower(q)
	return strings.Contains(l, "://") || strings.Contains(l, "youtube.com") || strings.Contains(l, "youtu.be") || strings.Contains(l, "x.com/") || strings.Contains(l, "twitter.com/")
}

func pathAuthorID(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	parts := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	if len(parts) == 0 {
		return ""
	}
	for _, p := range parts {
		if strings.HasPrefix(p, "UC") && len(p) > 8 {
			return p
		}
	}
	if len(parts) >= 3 && parts[len(parts)-2] == "status" {
		return strings.TrimPrefix(parts[0], "@")
	}
	return strings.TrimPrefix(parts[len(parts)-1], "@")
}

func likeLiteral(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func searchCommenters(ctx context.Context, dbc *db.DatabaseConnection, query string) []templates.InvestigateSearchHit {
	look, ok := planCommenterLookup(query)
	if !ok {
		return nil
	}
	rows, err := dbc.Queries(ctx).LookupCommenters(ctx, &db.LookupCommentersParams{
		NameLike: look.nameLike,
		IDPrefix: look.idPrefix,
		URLExact: look.urlExact,
	})
	if err != nil {
		slog.Error("investigate search commenters", "error", err)
		return nil
	}
	out := make([]templates.InvestigateSearchHit, 0, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		out = append(out, templates.InvestigateSearchHit{
			ID:           row.ID.String(),
			DisplayName:  visibleChat(row.DisplayName),
			AuthorID:     row.AuthorID,
			AuthorURL:    row.AuthorURL,
			CommentCount: row.CommentCount,
		})
	}
	return out
}

func loadCommenterDossier(ctx context.Context, dbc *db.DatabaseConnection, userID, id pgtype.UUID) (templates.CommenterDossier, bool) {
	var d templates.CommenterDossier
	var firstSeen, lastSeen time.Time
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterDossierArgs(ctx, id)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&id, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&d.Source, v.Source); err != nil {
			return err
		}
		if err = sqlcAssign(&d.AuthorID, v.AuthorID); err != nil {
			return err
		}
		if err = sqlcAssign(&d.AuthorURL, v.AuthorURL); err != nil {
			return err
		}
		if err = sqlcAssign(&d.DisplayName, v.DisplayName); err != nil {
			return err
		}
		if err = sqlcAssign(&firstSeen, v.FirstSeen); err != nil {
			return err
		}
		if err = sqlcAssign(&lastSeen, v.LastSeen); err != nil {
			return err
		}
		if err = sqlcAssign(&d.CommentCount, v.CommentCount); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if err != pgx.ErrNoRows {
			slog.Error("investigate get commenter", "error", err)
		}
		return d, false
	}
	d.ID = id.String()
	d.DisplayName = visibleChat(d.DisplayName)
	d.FirstSeen = formatTS(firstSeen)
	d.LastSeen = formatTS(lastSeen)

	_ = func() error {
		v, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterDossier2Args(ctx, userID, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&d.Watching, v); err != nil {
			return err
		}
		return nil
	}()

	var meanSent, meanTox *float64
	_ = func() error {
		v, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterDossier3Args(ctx, id)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&meanSent, v.Column1); err != nil {
			return err
		}
		if err = sqlcAssign(&meanTox, v.Column2); err != nil {
			return err
		}
		return nil
	}()
	d.MeanSentiment = meanSent
	d.MeanToxicity = meanTox

	_ = func() error {
		v, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterDossier4Args(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&d.VideoCount, v); err != nil {
			return err
		}
		return nil
	}()
	d.Activity, d.ActivityMax = loadCommenterActivity(ctx, dbc, id)

	d.Names = loadCommenterNames(ctx, dbc, id)
	d.Flags = loadCommenterFlags(ctx, dbc, id)
	d.Campaigns = loadCommenterCampaigns(ctx, dbc, id)
	d.StyleSuggestions = loadStyleSuggestions(ctx, dbc, id)
	d.RecentComments = loadCommenterComments(ctx, dbc, id, 40)
	seed := []templates.InvestigateWatchItem{{
		CommenterID: d.ID, DisplayName: d.DisplayName, AuthorID: d.AuthorID, Source: d.Source,
	}}
	d.Graph = buildInvestigateGraph(ctx, dbc, seed, d.Flags, d.Campaigns, d.Flags)
	return d, true
}

func loadCommenterNames(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) []templates.CommenterNameHist {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterNamesArgs(ctx, id)
	if err != nil {
		return nil
	}
	var out []templates.CommenterNameHist
	for _, sqlcRow := range rows {
		var n templates.CommenterNameHist
		var firstSeen, lastSeen time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&n.DisplayName, sqlcRow.DisplayName); err != nil {
				return err
			}
			if err := sqlcAssign(&firstSeen, sqlcRow.FirstSeen); err != nil {
				return err
			}
			if err := sqlcAssign(&lastSeen, sqlcRow.LastSeen); err != nil {
				return err
			}
			if err := sqlcAssign(&n.N, sqlcRow.N); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		n.DisplayName = visibleChat(n.DisplayName)
		n.FirstSeen = formatTS(firstSeen)
		n.LastSeen = formatTS(lastSeen)
		out = append(out, n)
	}
	return out
}

func loadCommenterFlags(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) []templates.InvestigateFlagItem {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterFlagsArgs(ctx, id)
	if err != nil {
		return nil
	}
	var out []templates.InvestigateFlagItem
	for _, sqlcRow := range rows {
		var item templates.InvestigateFlagItem
		var flagID, videoID, campaignID pgtype.UUID
		var evidence []byte
		var createdAt time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&flagID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Kind, sqlcRow.Kind); err != nil {
				return err
			}
			if err := sqlcAssign(&videoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&campaignID, sqlcRow.CampaignID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Score, sqlcRow.Score); err != nil {
				return err
			}
			if err := sqlcAssign(&evidence, sqlcRow.Evidence); err != nil {
				return err
			}
			if err := sqlcAssign(&createdAt, sqlcRow.CreatedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		item.ID = flagID.String()
		item.CommenterID = id.String()
		if videoID.Valid {
			item.VideoID = videoID.String()
		}
		if campaignID.Valid {
			item.CampaignID = campaignID.String()
		}
		item.Evidence = evidenceText(evidence)
		item.PeerID = sockPeerID(item.CommenterID, evidence)
		item.CreatedAt = formatTS(createdAt)
		out = append(out, item)
	}
	return out
}

func loadCommenterCampaigns(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) []templates.InvestigateCampaignItem {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterCampaignsArgs(ctx, id)
	if err != nil {
		return nil
	}
	var out []templates.InvestigateCampaignItem
	for _, sqlcRow := range rows {
		var item templates.InvestigateCampaignItem
		var campID pgtype.UUID
		var firstSeen, lastSeen time.Time
		var evidence []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&campID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Kind, sqlcRow.Kind); err != nil {
				return err
			}
			if err := sqlcAssign(&item.NormalizedText, sqlcRow.NormalizedText); err != nil {
				return err
			}
			if err := sqlcAssign(&firstSeen, sqlcRow.FirstSeen); err != nil {
				return err
			}
			if err := sqlcAssign(&lastSeen, sqlcRow.LastSeen); err != nil {
				return err
			}
			if err := sqlcAssign(&item.CommentCount, sqlcRow.CommentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&item.CommenterCount, sqlcRow.CommenterCount); err != nil {
				return err
			}
			if err := sqlcAssign(&item.VideoCount, sqlcRow.VideoCount); err != nil {
				return err
			}
			if err := sqlcAssign(&evidence, sqlcRow.Evidence); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		item.ID = campID.String()
		item.NormalizedText = visibleChat(item.NormalizedText)
		item.FirstSeen = formatTS(firstSeen)
		item.LastSeen = formatTS(lastSeen)
		item.Evidence = evidenceText(evidence)
		out = append(out, item)
	}
	return out
}

func loadStyleSuggestions(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) []templates.CommenterLinkItem {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadStyleSuggestionsArgs(ctx, id)
	if err != nil {
		return nil
	}
	var out []templates.CommenterLinkItem
	for _, sqlcRow := range rows {
		var item templates.CommenterLinkItem
		var aID, bID, otherID pgtype.UUID
		var evidence []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&aID, sqlcRow.AID); err != nil {
				return err
			}
			if err := sqlcAssign(&bID, sqlcRow.BID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Score, sqlcRow.Score); err != nil {
				return err
			}
			if err := sqlcAssign(&evidence, sqlcRow.Evidence); err != nil {
				return err
			}
			if err := sqlcAssign(&otherID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.OtherName, sqlcRow.DisplayName); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		item.OtherID = otherID.String()
		item.OtherName = visibleChat(item.OtherName)
		item.Kind = "style"
		item.Evidence = evidenceText(evidence)
		out = append(out, item)
	}
	return out
}

func loadCommenterComments(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, limit int) []templates.CommenterCommentItem {
	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadCommenterCommentsArgs(ctx, id, limit)
	if err != nil {
		slog.Error("investigate load commenter comments", "error", err)
		return nil
	}
	var out []templates.CommenterCommentItem
	for _, sqlcRow := range rows {
		var item templates.CommenterCommentItem
		var videoID pgtype.UUID
		var at time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&videoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&item.VideoTitle, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&item.Text, sqlcRow.Text); err != nil {
				return err
			}
			if err := sqlcAssign(&at, sqlcRow.PublishedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		item.VideoID = videoID.String()
		item.Text = visibleChat(item.Text)
		item.TimeLabel = formatTS(at)
		out = append(out, item)
	}
	return out
}

func loadCampaignDetail(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) (templates.InvestigateCampaignDetail, bool) {
	var d templates.InvestigateCampaignDetail
	var firstSeen, lastSeen time.Time
	var evidence []byte
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).InvestigateLoadCampaignDetailArgs(ctx, id)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&id, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&d.Kind, v.Kind); err != nil {
			return err
		}
		if err = sqlcAssign(&d.NormalizedText, v.NormalizedText); err != nil {
			return err
		}
		if err = sqlcAssign(&firstSeen, v.FirstSeen); err != nil {
			return err
		}
		if err = sqlcAssign(&lastSeen, v.LastSeen); err != nil {
			return err
		}
		if err = sqlcAssign(&d.CommentCount, v.CommentCount); err != nil {
			return err
		}
		if err = sqlcAssign(&d.CommenterCount, v.CommenterCount); err != nil {
			return err
		}
		if err = sqlcAssign(&d.VideoCount, v.VideoCount); err != nil {
			return err
		}
		if err = sqlcAssign(&evidence, v.Evidence); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if err != pgx.ErrNoRows {
			slog.Error("investigate get campaign", "error", err)
		}
		return d, false
	}
	d.ID = id.String()
	d.NormalizedText = visibleChat(d.NormalizedText)
	d.FirstSeen = formatTS(firstSeen)
	d.LastSeen = formatTS(lastSeen)
	d.Evidence = evidenceText(evidence)

	rows, err := sqlcQueries(dbc.Pool).InvestigateLoadCampaignDetail2Args(ctx, id)
	if err != nil {
		slog.Error("investigate load campaign members", "error", err)
		return d, true
	}
	for _, sqlcRow := range rows {
		var m templates.CampaignMemberItem
		var videoID, commenterID pgtype.UUID
		var at time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&videoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&m.VideoTitle, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&m.Text, sqlcRow.Text); err != nil {
				return err
			}
			if err := sqlcAssign(&m.Author, sqlcRow.Author); err != nil {
				return err
			}
			if err := sqlcAssign(&commenterID, sqlcRow.CommenterID); err != nil {
				return err
			}
			if err := sqlcAssign(&at, sqlcRow.PublishedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			continue
		}
		m.VideoID = videoID.String()
		m.Text = visibleChat(m.Text)
		m.Author = visibleChat(m.Author)
		if commenterID.Valid {
			m.CommenterID = commenterID.String()
		}
		m.TimeLabel = formatTS(at)
		d.Members = append(d.Members, m)
	}
	var seed []templates.InvestigateWatchItem
	seen := map[string]bool{}
	for _, m := range d.Members {
		if m.CommenterID == "" || seen[m.CommenterID] {
			continue
		}
		seen[m.CommenterID] = true
		seed = append(seed, templates.InvestigateWatchItem{
			CommenterID: m.CommenterID, DisplayName: m.Author,
		})
	}
	camps := []templates.InvestigateCampaignItem{{
		ID: d.ID, Kind: d.Kind, NormalizedText: d.NormalizedText,
		CommentCount: d.CommentCount, CommenterCount: d.CommenterCount, VideoCount: d.VideoCount,
		FirstSeen: d.FirstSeen, LastSeen: d.LastSeen,
	}}
	d.Graph = buildInvestigateGraph(ctx, dbc, seed, nil, camps, nil)
	return d, true
}

func formatTS(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04")
}

func sockPeerID(commenterID string, raw []byte) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	a, _ := m["a_id"].(string)
	b, _ := m["b_id"].(string)
	if a != "" && a != commenterID {
		return a
	}
	if b != "" && b != commenterID {
		return b
	}
	return ""
}

func evidenceText(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	if m, ok := v.(map[string]any); ok {
		if why, ok := m["why"].(string); ok && strings.TrimSpace(why) != "" {
			return why
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

func campaignLinkedFlags(flags []templates.InvestigateFlagItem) []templates.InvestigateFlagItem {
	var out []templates.InvestigateFlagItem
	for _, f := range flags {
		if f.CampaignID != "" {
			out = append(out, f)
		}
	}
	return out
}

func buildInvestigateGraph(ctx context.Context, dbc *db.DatabaseConnection, watch []templates.InvestigateWatchItem, flags []templates.InvestigateFlagItem, camps []templates.InvestigateCampaignItem, evidenceFlags []templates.InvestigateFlagItem) templates.InvestigateGraph {
	var commenterIDs, campaignIDs []pgtype.UUID
	seenC, seenP := map[string]bool{}, map[string]bool{}
	addC := func(s string) {
		if s == "" || seenC[s] {
			return
		}
		u, err := common.ParseUUID(s)
		if err != nil || !u.Valid {
			return
		}
		seenC[s] = true
		commenterIDs = append(commenterIDs, u)
	}
	addP := func(s string) {
		if s == "" || seenP[s] {
			return
		}
		u, err := common.ParseUUID(s)
		if err != nil || !u.Valid {
			return
		}
		seenP[s] = true
		campaignIDs = append(campaignIDs, u)
	}
	for _, w := range watch {
		addC(w.CommenterID)
	}
	for _, f := range flags {
		addC(f.CommenterID)
		addP(f.CampaignID)
	}
	for _, c := range camps {
		addP(c.ID)
	}
	for _, f := range evidenceFlags {
		addC(f.CommenterID)
		addC(f.PeerID)
		addP(f.CampaignID)
	}
	extra := loadInvestigateGraphEdges(ctx, dbc, commenterIDs, campaignIDs)
	extra = append(extra, templates.EdgesFromFlagEvidence(evidenceFlags)...)
	return templates.BuildInvestigateGraph(watch, flags, camps, extra)
}

func loadInvestigateGraphEdges(ctx context.Context, dbc *db.DatabaseConnection, commenterIDs, campaignIDs []pgtype.UUID) []templates.InvestigateGraphEdge {
	var extra []templates.InvestigateGraphEdge
	if len(commenterIDs) > 0 {
		rows, err := dbc.Pool.Query(ctx, `
			SELECT cl.a_id, cl.b_id, cl.kind,
			       COALESCE(NULLIF(a.display_name, ''), a.author_id),
			       COALESCE(NULLIF(b.display_name, ''), b.author_id)
			FROM commenter_links cl
			JOIN commenters a ON a.id = cl.a_id
			JOIN commenters b ON b.id = cl.b_id
			WHERE cl.a_id = ANY($1::uuid[]) OR cl.b_id = ANY($1::uuid[])
			ORDER BY cl.kind, cl.score DESC
			LIMIT 200
		`, commenterIDs)
		if err != nil {
			slog.Error("investigate load graph links", "error", err)
		} else {
			for rows.Next() {
				var aID, bID pgtype.UUID
				var kind, aName, bName string
				if err := rows.Scan(&aID, &bID, &kind, &aName, &bName); err != nil {
					continue
				}
				extra = append(extra, templates.InvestigateGraphEdge{
					From: "commenter:" + aID.String(), To: "commenter:" + bID.String(), Kind: kind,
					FromLabel: aName, ToLabel: bName,
				})
			}
			rows.Close()
		}
	}
	if len(campaignIDs) > 0 {
		rows, err := sqlcQueries(dbc.Pool).InvestigateLoadInvestigateGraphEdges2Args(ctx, campaignIDs)
		if err != nil {
			slog.Error("investigate load graph campaign members", "error", err)
			return extra
		}
		for _, sqlcRow := range rows {
			var campID, commenterID pgtype.UUID
			var actorLabel, campLabel string
			if err := func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&campID, sqlcRow.CampaignID); err != nil {
					return err
				}
				if err := sqlcAssign(&commenterID, sqlcRow.CommenterID); err != nil {
					return err
				}
				if err := sqlcAssign(&actorLabel, sqlcRow.AuthorID); err != nil {
					return err
				}
				if err := sqlcAssign(&campLabel, sqlcRow.Kind); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				continue
			}
			extra = append(extra, templates.InvestigateGraphEdge{
				From: "commenter:" + commenterID.String(), To: "campaign:" + campID.String(), Kind: "campaign",
				FromLabel: actorLabel, ToLabel: campLabel,
			})
		}
	}
	return extra
}

// Native submissions retain their redirect. DataStar callers receive only the
// control or inspector that initiated the mutation, preserving the dossier.
func respondInvestigateCommenterAction(c echo.Context, dbc *db.DatabaseConnection, user, id pgtype.UUID) error {
	if c.Request().Header.Get("X-Rewind-Investigate") == "watch" {
		var watching bool
		if err := dbc.QueryRow(c.Request().Context(), `SELECT EXISTS(SELECT 1 FROM commenter_watchlist WHERE user_id=$1 AND commenter_id=$2)`, user, id).Scan(&watching); err != nil {
			return err
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.InvestigateWatchControl(id.String(), watching))
	}
	if strings.EqualFold(c.Request().Header.Get("Datastar-Request"), "true") {
		detail, err := loadNetworkCommenterInspector(c.Request().Context(), dbc, id, user)
		if err != nil {
			return err
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.NetworkCommenterInspector(*detail))
	}
	return c.Redirect(302, "/investigate/commenters/"+id.String())
}
