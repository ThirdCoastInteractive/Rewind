package content

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/topics"
	"thirdcoast.systems/rewind/internal/wiki"
)

func loadWikiNav(ctx context.Context, store *wiki.Store, dbc *db.DatabaseConnection, active, q string) templates.WikiNav {
	nav := templates.WikiNav{Active: active, Q: q, Counts: map[string]int{}}
	if store != nil {
		if counts, err := store.TreeCounts(ctx); err == nil {
			for tree, by := range counts {
				nav.Counts[tree] = wiki.TreeTotal(by)
			}
		}
	}
	nav.PersonColors = loadWikiPersonColors(ctx, dbc)
	return nav
}

func loadWikiPersonColors(ctx context.Context, dbc *db.DatabaseConnection) map[string]string {
	if dbc == nil || dbc.Pool == nil {
		return nil
	}
	rows, err := dbc.Queries(ctx).WikiPersonColorIndex(ctx, wiki.TenantFromContext(ctx))
	if err != nil {
		return nil
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		key := strings.TrimSpace(row.PageKey)
		color := strings.ToLower(strings.TrimSpace(row.Color))
		if key == "" || !people.ValidPersonColor(color) {
			continue
		}
		out[key] = color
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func renderWikiHome(c echo.Context, store *wiki.Store, dbc *db.DatabaseConnection, username, q string) error {
	ctx := c.Request().Context()
	home, err := store.LoadHome(ctx)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}
	var hits []wiki.SearchHit
	if q != "" {
		hits, err = store.Search(ctx, q, "", 40)
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
	}
	topicCounts := home.ByTree[wiki.TreeTopic]
	view := templates.WikiHomeView{
		Nav:        loadWikiNav(ctx, store, dbc, "home", q),
		Coverage:   wiki.CoverageTotal(topicCounts),
		TopicCount: wiki.TreeTotal(topicCounts),
		Recent:     home.Recent,
		Covered:    home.Covered,
		MaxWindows: home.MaxWindows,
		Roots:      home.Roots,
		StubCount:  topicCounts[wiki.StatusStub],
		ThinCount:  topicCounts[wiki.StatusThin],
		Weak:       home.Weak,
		WeakTotal:  home.WeakTopics,
		Hits:       hits,
		Q:          q,
	}
	if view.Nav.Counts == nil {
		view.Nav.Counts = map[string]int{}
	}
	for _, tree := range wiki.Trees {
		view.Total += wiki.TreeTotal(home.ByTree[tree])
		view.Nav.Counts[tree] = wiki.TreeTotal(home.ByTree[tree])
	}
	view.Tiles = wikiHomeTiles(home, view.TopicCount, view.StubCount, view.Coverage)
	return templates.WikiHome(username, view).Render(ctx, c.Response())
}

func wikiHomeTiles(home wiki.Home, topicCount, stubCount, coverage int) []templates.WikiHomeTile {
	roots := make([]string, 0, 3)
	for _, root := range home.Roots {
		if len(roots) == 3 {
			break
		}
		roots = append(roots, root.Slug)
	}
	clipDetail := "nights, regulars, and how to cut"
	if len(roots) > 0 {
		clipDetail = strings.Join(roots, ", ")
	}
	return []templates.WikiHomeTile{
		{Tree: wiki.TreeTopic, Label: "Topics", Count: topicCount, Href: "/wiki/topic",
			Blurb: "Subjects that span creators and episodes", Detail: fmt.Sprintf("%d real · %d stubs", coverage, stubCount)},
		{Tree: wiki.TreeClipping, Label: "Clipping", Count: wiki.TreeTotal(home.ByTree[wiki.TreeClipping]), Href: "/wiki/clipping",
			Blurb: "How to cut each show, nights, regulars", Detail: clipDetail},
		{Tree: wiki.TreeCreator, Label: "Creators", Count: wiki.TreeTotal(home.ByTree[wiki.TreeCreator]), Href: "/wiki/creator",
			Blurb: "One home page per person or brand", Detail: "linked channels + topics"},
		{Tree: wiki.TreeChannel, Label: "Channels", Count: wiki.TreeTotal(home.ByTree[wiki.TreeChannel]), Href: "/wiki/channel",
			Blurb: "Accounts on YouTube, X, Rumble, Kick", Detail: "platform + handle"},
	}
}

func renderTopicIndex(c echo.Context, store *wiki.Store, dbc *db.DatabaseConnection, userID pgtype.UUID, username string) error {
	ctx := c.Request().Context()
	q := strings.TrimSpace(c.QueryParam("q"))
	sortKey := topicSortKey(c.QueryParam("sort"))
	viewMode := c.QueryParam("view")
	if viewMode != "cards" {
		viewMode = "chips"
	}
	statuses := c.Request().URL.Query()["status"]
	stubs := c.QueryParam("stubs") == "1" || statusListHas(statuses, wiki.StatusStub)
	weak := c.QueryParam("weak") == "1"
	cursor, _ := strconv.Atoi(c.QueryParam("cursor"))
	filter := wiki.ListFilter{
		Tree: wiki.TreeTopic, Q: q, Sort: sortKey, Cursor: cursor, Limit: 200, WeakOnly: weak,
	}
	if len(statuses) > 0 {
		filter.Status = statuses
	} else if !stubs {
		filter.Status = []string{wiki.StatusThin, wiki.StatusReal}
	}
	res, err := store.List(ctx, filter)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}
	admin := false
	if dbc != nil && userID.Valid {
		admin = runtimecfg.RequireAdmin(ctx, dbc, userID) == nil
	}
	real := res.CountsByStatus[wiki.StatusThin] + res.CountsByStatus[wiki.StatusReal]
	stubCount := res.CountsByStatus[wiki.StatusStub]
	view := templates.WikiTopicIndexView{
		Nav: loadWikiNav(ctx, store, dbc, wiki.TreeTopic, ""), Q: q, Sort: sortKey, View: viewMode,
		Stubs: stubs, Weak: weak, Admin: admin, Shown: res.Total, Real: real, StubCount: stubCount,
		MaxWindows: res.MaxWindows, Statuses: statuses,
		URLCovered:  templates.WikiTopicQuery(q, "windows", viewMode, stubs, weak, statuses, 0),
		URLRecent:   templates.WikiTopicQuery(q, "recent", viewMode, stubs, weak, statuses, 0),
		URLAz:       templates.WikiTopicQuery(q, "az", viewMode, stubs, weak, statuses, 0),
		URLChips:    templates.WikiTopicQuery(q, sortKey, "chips", stubs, weak, statuses, 0),
		URLCards:    templates.WikiTopicQuery(q, sortKey, "cards", stubs, weak, statuses, 0),
		URLStubsOn:  templates.WikiTopicQuery(q, sortKey, viewMode, true, weak, nil, 0),
		URLStubsOff: templates.WikiTopicQuery(q, sortKey, viewMode, false, weak, nil, 0),
	}
	if res.NextCursor > 0 {
		view.NextCursor = res.NextCursor
		view.URLMore = templates.WikiTopicQuery(q, sortKey, viewMode, stubs, weak, statuses, res.NextCursor)
	}
	view.Jumps = topicJumps(sortKey, res.Buckets)
	view.Groups = groupTopicPages(res.Pages, sortKey, res.Buckets)
	if q == "" && cursor == 0 && sortKey == "windows" && !weak {
		for _, p := range res.Pages {
			if p.Status == wiki.StatusStub {
				continue
			}
			view.Top = append(view.Top, p)
			if len(view.Top) == 10 {
				break
			}
		}
	}
	if !stubs && stubCount > 0 && q == "" && cursor == 0 {
		view.Examples, _ = store.StubExamples(ctx, wiki.TreeTopic, 3)
	}
	if c.QueryParam("results") == "1" {
		sse := datastar.NewSSE(c.Response(), c.Request())
		if err := sse.PatchElementTempl(templates.WikiTopicResults(view)); err != nil {
			return err
		}
		if err := sse.PatchSignals([]byte(`{"wikiLoading":false,"wikiFailed":false}`)); err != nil {
			return err
		}
		params := c.Request().URL.Query()
		params.Del("results")
		params.Del("datastar")
		if q == "" {
			params.Del("q")
		} else {
			params.Set("q", q)
		}
		href := "/wiki/topic"
		if query := params.Encode(); query != "" {
			href += "?" + query
		}
		encoded, _ := json.Marshal(href)
		return sse.ExecuteScript("window.RewindWiki?.applied(" + string(encoded) + ")")
	}
	return templates.WikiTopicIndex(username, view).Render(ctx, c.Response())
}

func topicSortKey(raw string) string {
	switch strings.TrimSpace(raw) {
	case "recent", "last_moment_desc":
		return "recent"
	case "az", "a", "title", "title_az":
		return "az"
	case "updated", "updated_desc":
		return "updated"
	default:
		return "windows"
	}
}

func statusListHas(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func topicJumps(sortKey string, buckets []wiki.ListBucket) []templates.WikiJump {
	counts := map[string]int{}
	labels := map[string]string{}
	for _, b := range buckets {
		counts[b.Key] = b.Count
		labels[b.Key] = b.Label
	}
	var keys []string
	switch sortKey {
	case "az":
		for r := 'A'; r <= 'Z'; r++ {
			keys = append(keys, string(r))
		}
		keys = append(keys, "#")
	case "recent":
		keys = []string{"recent"}
	default:
		keys = []string{"50+", "15–49", "5–14", "1–4", "0"}
	}
	out := make([]templates.WikiJump, 0, len(keys))
	for _, key := range keys {
		label := labels[key]
		if label == "" {
			label = key
			if key == "recent" {
				label = "Updated recently"
			}
		}
		n := counts[key]
		out = append(out, templates.WikiJump{Label: label, Count: n, Anchor: topicAnchor(key), Enabled: n > 0})
	}
	return out
}

func topicAnchor(key string) string {
	switch key {
	case "50+":
		return "g50"
	case "15–49":
		return "g15"
	case "5–14":
		return "g5"
	case "1–4":
		return "g1"
	case "0":
		return "g0"
	case "#":
		return "ghash"
	case "recent":
		return "grecent"
	default:
		return "g" + strings.ToLower(key)
	}
}

func groupTopicPages(pages []wiki.Page, sortKey string, buckets []wiki.ListBucket) []templates.WikiTopicGroup {
	labels := map[string]string{}
	counts := map[string]int{}
	for _, b := range buckets {
		labels[b.Key] = b.Label
		counts[b.Key] = b.Count
	}
	order := make([]string, 0)
	grouped := map[string][]wiki.Page{}
	for _, p := range pages {
		key := topicGroupKey(p, sortKey)
		if _, ok := grouped[key]; !ok {
			order = append(order, key)
		}
		grouped[key] = append(grouped[key], p)
	}
	out := make([]templates.WikiTopicGroup, 0, len(order))
	for _, key := range order {
		label := labels[key]
		if label == "" {
			label = key
		}
		n := counts[key]
		if n == 0 {
			n = len(grouped[key])
		}
		out = append(out, templates.WikiTopicGroup{Label: label, Anchor: topicAnchor(key), Count: n, Pages: grouped[key]})
	}
	return out
}

func topicGroupKey(p wiki.Page, sortKey string) string {
	switch sortKey {
	case "az":
		return wiki.TitleLetter(p.Title)
	case "recent":
		return "recent"
	default:
		return wiki.CoverageBucket(p.WindowCount)
	}
}

func renderTopicPage(c echo.Context, store *wiki.Store, dbc *db.DatabaseConnection, username string, page wiki.Page, nav templates.WikiNav) error {
	ctx := c.Request().Context()
	page = wiki.DecorateMedia(page, wikiClipLookup(ctx, dbc))
	body := wiki.PaintPersonSwatches(strings.TrimSpace(wiki.GuideHTML(page.HTML)), nav.PersonColors)
	group := c.QueryParam("group")
	if group != "date" {
		group = "channel"
	}
	strongOnly := c.QueryParam("strong") == "1"
	var arch topics.ArchiveSummary
	var cross []templates.WikiCrossClip
	if dbc != nil {
		if loaded, err := topics.New(dbc).LoadArchive(ctx, page.Slug, 80); err == nil {
			arch = loaded
		}
		cross = loadWikiCrossClips(ctx, dbc, page.Slug)
	}
	groups, hiddenWeak, banner := buildTopicMoments(page, arch.Windows, group, strongOnly)
	showing := ""
	if page.WindowCount > len(arch.Windows) && len(arch.Windows) > 0 {
		showing = fmt.Sprintf("Showing %d of %d", len(arch.Windows), page.WindowCount)
	}
	related := make([]templates.WikiRelatedTopic, 0, len(arch.Related))
	for _, t := range arch.Related {
		related = append(related, templates.WikiRelatedTopic{Slug: t.Slug, Title: t.Title, Count: t.Count})
	}
	base := wiki.PageURL(page.Tree, page.Slug)
	view := templates.WikiTopicPageView{
		Nav: nav, Page: page, When: wiki.RecentWhen(page.UpdatedAt), Author: wiki.ShortAuthor(page.UpdatedBy),
		Runtime: wiki.FormatRuntime(page.RuntimeSeconds), Related: related, Groups: groups, Banner: banner,
		Showing: showing, HiddenWeak: hiddenWeak, StrongOnly: strongOnly, Group: group, Cross: cross, BodyHTML: body,
		URLChannel: base + "?group=channel",
		URLDate:    base + "?group=date",
		URLStrong:  base + "?group=" + group + "&strong=1",
		URLAll:     base + "?group=" + group,
	}
	return templates.WikiTopicPage(username, view).Render(ctx, c.Response())
}

type topicMoment struct {
	row                         templates.WikiMomentRow
	uploader, video, date, flag string
	weak                        bool
	suggested, label, id        string
	start                       float64
}

func buildTopicMoments(page wiki.Page, windows []topics.ArchiveWindow, group string, strongOnly bool) ([]templates.WikiMomentGroup, int, templates.WikiWeakBanner) {
	moments := make([]topicMoment, 0, len(windows))
	for _, w := range windows {
		weak, flag := momentFlag(w)
		moments = append(moments, topicMoment{
			row: templates.WikiMomentRow{
				Title:   html.UnescapeString(strings.TrimSpace(w.Title)),
				Meta:    momentMeta(w),
				Dur:     formatWikiClock(w.End - w.Start),
				Poster:  "/api/videos/" + w.VideoID + "/thumbnail",
				WebPath: w.WebPath,
			},
			uploader:  strings.TrimSpace(w.Uploader),
			video:     html.UnescapeString(strings.TrimSpace(w.VideoTitle)),
			date:      w.UploadDate,
			flag:      flag,
			weak:      weak,
			suggested: w.SuggestedTopic,
			label:     w.SuggestedLabel,
			id:        w.ID,
			start:     w.Start,
		})
	}
	banner := dominantWeakBanner(page, moments)
	hidden := 0
	if strongOnly {
		kept := moments[:0]
		for _, m := range moments {
			if m.weak {
				hidden++
				continue
			}
			kept = append(kept, m)
		}
		moments = kept
	}
	type acc struct {
		key, title, video, flag string
		weak                    bool
		moments                 []topicMoment
	}
	order := make([]string, 0)
	by := map[string]*acc{}
	for _, m := range moments {
		key := m.uploader
		title := m.uploader
		if title == "" {
			title = "Unknown channel"
			key = title
		}
		if group == "date" {
			key = m.date
			title = m.date
			if title == "" {
				title = "Undated"
				key = title
			}
		}
		g := by[key]
		if g == nil {
			g = &acc{key: key, title: title}
			by[key] = g
			order = append(order, key)
		}
		g.moments = append(g.moments, m)
		if g.video == "" {
			g.video = m.video
		}
		if m.weak && !g.weak {
			g.weak = true
			g.flag = m.flag
		} else if g.flag == "" {
			g.flag = m.flag
		}
	}
	out := make([]templates.WikiMomentGroup, 0, len(order))
	for _, key := range order {
		g := by[key]
		sort.SliceStable(g.moments, func(i, j int) bool { return g.moments[i].start < g.moments[j].start })
		rows := make([]templates.WikiMomentRow, 0, len(g.moments))
		for _, m := range g.moments {
			rows = append(rows, m.row)
		}
		initials := wikiInitials(g.title)
		if group == "date" {
			initials = ""
		}
		out = append(out, templates.WikiMomentGroup{
			Uploader: g.title, Initials: initials, Count: len(rows),
			VideoTitle: g.video, Weak: g.weak, Flag: g.flag, Moments: rows,
		})
	}
	if group == "date" {
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].Uploader == "Undated" {
				return false
			}
			if out[j].Uploader == "Undated" {
				return true
			}
			return out[i].Uploader > out[j].Uploader
		})
	} else {
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].Weak != out[j].Weak {
				return !out[i].Weak
			}
			if out[i].Count != out[j].Count {
				return out[i].Count > out[j].Count
			}
			return out[i].Uploader < out[j].Uploader
		})
	}
	return out, hidden, banner
}

func momentFlag(w topics.ArchiveWindow) (weak bool, flag string) {
	if w.Kept || w.MatchScore >= wiki.ConfidentScore || w.SuggestedTopic == "" {
		if strings.Contains(strings.ToLower(w.MatchReason), "named") {
			return false, "✓ named in window"
		}
		if w.Kept {
			return false, "✓ kept"
		}
		if w.MatchScore >= wiki.ConfidentScore && w.MatchReason != "" {
			return false, "✓ " + w.MatchReason
		}
		return false, ""
	}
	label := strings.TrimSpace(w.SuggestedLabel)
	if label == "" {
		label = w.SuggestedTopic
	}
	return true, "⚠ weak match · likely " + label
}

func momentMeta(w topics.ArchiveWindow) string {
	meta := formatWikiRange(w.Start, w.End)
	reason := strings.TrimSpace(w.MatchReason)
	if reason == "" && w.MatchKind != "" {
		reason = w.MatchKind + " match"
	}
	if reason != "" {
		meta += " · " + reason
	}
	return meta
}

func dominantWeakBanner(page wiki.Page, moments []topicMoment) templates.WikiWeakBanner {
	type sug struct {
		slug, label, uploader string
		ids                   []string
	}
	by := map[string]*sug{}
	var best *sug
	for _, m := range moments {
		if !m.weak || m.suggested == "" {
			continue
		}
		s := by[m.suggested]
		if s == nil {
			label := m.label
			if label == "" {
				label = m.suggested
			}
			s = &sug{slug: m.suggested, label: label, uploader: m.uploader}
			by[m.suggested] = s
		}
		s.ids = append(s.ids, m.id)
		if best == nil || len(s.ids) > len(best.ids) {
			best = s
		}
	}
	if best == nil {
		return templates.WikiWeakBanner{}
	}
	text := fmt.Sprintf("%d of %d moments are weak matches.", len(best.ids), page.WindowCount)
	if page.WeakCount > len(best.ids) {
		text = fmt.Sprintf("%d of %d moments are weak matches.", page.WeakCount, page.WindowCount)
	}
	if best.uploader != "" {
		text += fmt.Sprintf(" %s windows are titled \"%s…\".", best.uploader, best.label)
	}
	return templates.WikiWeakBanner{
		Show: true, Text: text, ToSlug: best.slug, ToLabel: best.label, WindowIDs: best.ids, Slug: page.Slug,
	}
}

func wikiInitials(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "?"
	}
	var b strings.Builder
	for _, part := range strings.Fields(name) {
		r, _ := utf8.DecodeRuneInString(part)
		if r == utf8.RuneError {
			continue
		}
		b.WriteRune(unicode.ToUpper(r))
		if b.Len() >= 3 {
			break
		}
	}
	if b.Len() == 0 {
		return "?"
	}
	s := b.String()
	if utf8.RuneCountInString(s) > 2 {
		return string([]rune(s)[:2])
	}
	return s
}

func renderGuidePage(c echo.Context, store *wiki.Store, dbc *db.DatabaseConnection, username string, page wiki.Page, nav templates.WikiNav) error {
	ctx := c.Request().Context()
	page = wiki.DecorateMedia(page, wikiClipLookup(ctx, dbc))
	htmlBody := wiki.PaintPersonSwatches(strings.TrimSpace(wiki.GuideHTML(page.HTML)), nav.PersonColors)
	siblings, rootLabel, rootTitle := guideSiblings(ctx, store, page)
	kicker := wiki.TreeLabel(page.Tree)
	if page.Tree == wiki.TreeClipping {
		name := rootTitle
		if name == "" {
			name = rootLabel
		}
		kicker = "Clipping guide · " + name
	}
	view := templates.WikiGuideView{
		Nav: nav, Page: page, When: wiki.RecentWhen(page.UpdatedAt), Author: wiki.ShortAuthor(page.UpdatedBy),
		Kicker: kicker, HTML: htmlBody, TOC: wiki.ArticleHeadings(htmlBody),
		Siblings: siblings, RootLabel: rootLabel, Links: page.Links,
	}
	return templates.WikiGuide(username, view).Render(ctx, c.Response())
}

func guideSiblings(ctx context.Context, store *wiki.Store, page wiki.Page) ([]templates.WikiGuideSibling, string, string) {
	root := page.Slug
	if i := strings.Index(page.Slug, "/"); i > 0 {
		root = page.Slug[:i]
	}
	slugLabel := strings.ReplaceAll(root, "-", " ")
	rootTitle := ""
	var pages []wiki.Page
	if page.Tree == wiki.TreeCreator && page.CreatorID.Valid {
		if list, err := store.PagesForCreator(ctx, page.CreatorID); err == nil {
			pages = list
		}
	}
	if len(pages) == 0 {
		res, err := store.List(ctx, wiki.ListFilter{Tree: page.Tree, Prefix: root, Depth: 1, Sort: "title_az", Limit: 500})
		if err == nil || len(res.Pages) > 0 {
			pages = res.Pages
		}
	}
	sort.SliceStable(pages, func(i, j int) bool {
		iRoot := pages[i].Tree == page.Tree && pages[i].Slug == root
		jRoot := pages[j].Tree == page.Tree && pages[j].Slug == root
		if iRoot != jRoot {
			return iRoot
		}
		return strings.ToLower(pages[i].Title) < strings.ToLower(pages[j].Title)
	})
	out := make([]templates.WikiGuideSibling, 0, len(pages)+1)
	seen := false
	for _, p := range pages {
		if p.Slug == root && p.Tree == page.Tree && strings.TrimSpace(p.Title) != "" {
			rootTitle = p.Title
		}
		current := p.Tree == page.Tree && p.Slug == page.Slug
		if current {
			seen = true
		}
		title := p.Title
		if title == "" {
			title = p.Slug
		}
		if p.Slug == root {
			title = "Overview"
		}
		out = append(out, templates.WikiGuideSibling{Title: title, Href: wiki.PageURL(p.Tree, p.Slug), Tree: p.Tree, Slug: p.Slug, Current: current})
	}
	if !seen {
		out = append([]templates.WikiGuideSibling{{Title: page.Title, Href: wiki.PageURL(page.Tree, page.Slug), Tree: page.Tree, Slug: page.Slug, Current: true}}, out...)
	}
	label := slugLabel
	if page.Tree != wiki.TreeClipping && rootTitle != "" {
		label = rootTitle
	}
	return out, label, rootTitle
}

func renderWikiGone(c echo.Context, store *wiki.Store, dbc *db.DatabaseConnection, userID pgtype.UUID, username string, page wiki.Page) error {
	ctx := c.Request().Context()
	admin := false
	if dbc != nil && userID.Valid {
		admin = runtimecfg.RequireAdmin(ctx, dbc, userID) == nil
	}
	c.Response().Status = http.StatusGone
	return templates.WikiGone(username, loadWikiNav(ctx, store, dbc, page.Tree, ""), page, admin).Render(ctx, c.Response())
}

func loadWikiCrossClips(ctx context.Context, dbc *db.DatabaseConnection, slug string) []templates.WikiCrossClip {
	clips, err := topics.New(dbc).LoadCrossClips(ctx, slug)
	if err != nil {
		return nil
	}
	out := make([]templates.WikiCrossClip, 0, len(clips))
	for _, c := range clips {
		label := strings.TrimSpace(c.Hook)
		if label == "" {
			label = strings.TrimSpace(c.Title)
		}
		if label == "" {
			label = "Moment"
		}
		meta := strings.TrimSpace(c.Uploader)
		if vt := strings.TrimSpace(c.VideoTitle); vt != "" {
			if meta != "" {
				meta += " · "
			}
			meta += vt
		}
		out = append(out, templates.WikiCrossClip{
			Label: label, Meta: meta, Range: formatWikiRange(c.Start, c.End),
			Poster:  "/api/videos/" + c.VideoID + "/thumbnail",
			Stream:  "/api/videos/" + c.VideoID + "/stream",
			WebPath: "/videos/" + c.VideoID + "?t=" + strconv.FormatFloat(c.Start, 'f', 3, 64),
			Start:   strconv.FormatFloat(c.Start, 'f', 3, 64),
			End:     strconv.FormatFloat(c.End, 'f', 3, 64),
		})
	}
	return out
}
