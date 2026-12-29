package content

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/youtube"
)

// HandleStitchReviewGallery renders cuts waiting for review as a thumbnail gallery.
func HandleStitchReviewGallery(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		query := normalizeApprovedQuery(c.QueryParam("q"), c.QueryParam("show"), c.QueryParam("format"), c.QueryParam("sort"))
		view, err := loadReviewQueueGallery(c.Request().Context(), dbc, query, time.Now())
		if err != nil {
			return c.String(http.StatusInternalServerError, "Could not load the review queue.")
		}
		return templates.StitchReviewGalleryPage(username, view).Render(c.Request().Context(), c.Response())
	}
}

// HandleStitchReviewApproved renders approved cuts as a thumbnail gallery.
func HandleStitchReviewApproved(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		query := normalizeApprovedQuery(c.QueryParam("q"), c.QueryParam("show"), c.QueryParam("format"), c.QueryParam("sort"))
		view, err := loadApprovedGallery(c.Request().Context(), dbc, query, time.Now())
		if err != nil {
			return c.String(http.StatusInternalServerError, "Could not load approved videos.")
		}
		if msg := strings.TrimSpace(c.QueryParam("error")); msg != "" {
			if len(msg) > 300 {
				msg = msg[:300]
			}
			if view.Notice != "" {
				view.Notice = msg + " " + view.Notice
			} else {
				view.Notice = msg
			}
		}
		return templates.StitchReviewGalleryPage(username, view).Render(c.Request().Context(), c.Response())
	}
}

func loadApprovedGallery(ctx context.Context, dbc *db.DatabaseConnection, query approvedQuery, now time.Time) (templates.StitchReviewGalleryView, error) {
	tx, err := dbc.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return templates.StitchReviewGalleryView{}, err
	}
	defer tx.Rollback(ctx)
	queries := db.New(tx)
	rows, err := queries.ListStitchReviewApproved(ctx)
	if err != nil {
		return templates.StitchReviewGalleryView{}, err
	}
	total, err := queries.CountStitchReviewApproved(ctx)
	if err != nil {
		return templates.StitchReviewGalleryView{}, err
	}
	ids := approvedProjectIDs(rows)
	var holds []*db.ListApprovedYouTubeHoldsRow
	var spans []*db.ListApprovedSourceSpansRow
	var times []*db.ListApprovedCalendarTimesRow
	if len(ids) > 0 {
		holds, err = queries.ListApprovedYouTubeHolds(ctx, ids)
		if err != nil {
			return templates.StitchReviewGalleryView{}, err
		}
		spans, err = queries.ListApprovedSourceSpans(ctx, ids)
		if err != nil {
			return templates.StitchReviewGalleryView{}, err
		}
		times, err = queries.ListApprovedCalendarTimes(ctx, ids)
		if err != nil {
			return templates.StitchReviewGalleryView{}, err
		}
	}
	return buildApprovedGallery(rows, int(total), query, now, approvedPublishFacts(rows, holds, spans, times, now)), nil
}

func loadReviewQueueGallery(ctx context.Context, dbc *db.DatabaseConnection, query approvedQuery, now time.Time) (templates.StitchReviewGalleryView, error) {
	tx, err := dbc.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return templates.StitchReviewGalleryView{}, err
	}
	defer tx.Rollback(ctx)
	queries := db.New(tx)
	rows, err := queries.ListStitchReviewWaiting(ctx)
	if err != nil {
		return templates.StitchReviewGalleryView{}, err
	}
	total, err := queries.CountStitchReviewWaiting(ctx)
	if err != nil {
		return templates.StitchReviewGalleryView{}, err
	}
	return buildReviewQueueGallery(rows, int(total), query, now), nil
}

type approvedQuery struct {
	q      string
	show   string
	format string
	sort   string
}

type approvedItem struct {
	title         string
	show          string
	owner         string
	playlist      string
	portrait      bool
	scheduled     bool
	durationUS    int64
	approvedAt    time.Time
	publishState  string
	holdAge       string
	calendarLabel string
	sourceLine    string
	card          templates.StitchReviewGalleryCard
}

type approvedPublishFact struct {
	State     string
	Age       string
	When      string
	Source    string
	Hint      string
	Reconcile bool
}

func normalizeApprovedQuery(q, show, format, sortKey string) approvedQuery {
	return approvedQuery{
		q:      strings.TrimSpace(q),
		show:   strings.TrimSpace(show),
		format: normalizeApprovedFormat(format),
		sort:   normalizeApprovedSort(sortKey),
	}
}

func normalizeApprovedFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "videos", "video", "landscape":
		return "videos"
	case "shorts", "short", "portrait":
		return "shorts"
	default:
		return "all"
	}
}

func normalizeApprovedSort(sortKey string) string {
	switch strings.ToLower(strings.TrimSpace(sortKey)) {
	case "oldest":
		return "oldest"
	case "title":
		return "title"
	case "longest", "duration":
		return "longest"
	default:
		return "latest"
	}
}

type galleryPage struct {
	title        string
	action       string
	searchLabel  string
	emptySummary string
	emptyText    string
	cap          string
	path         string
	links        func(approvedQuery) []templates.StitchReviewGalleryLink
}

func buildApprovedGallery(rows []*db.ListStitchReviewApprovedRow, total int, query approvedQuery, now time.Time, facts map[string]approvedPublishFact) templates.StitchReviewGalleryView {
	items := make([]approvedItem, 0, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		id := stitchReviewUUID(row.ID)
		item := newGalleryItem(row.Title, row.ShowName, row.CreatedByName, row.YoutubePlaylist, row.ThumbnailURL, "/stitch/"+id, row.Portrait, row.Scheduled, row.DurationUs, galleryTime(row.ApprovedAt))
		item.card.ProjectID = id
		item.card.ReturnURL = "/review/approved/" + id + "/return"
		item.card.DropURL = "/review/approved/" + id + "/drop"
		if row.ExportID.Valid {
			item.card.VideoURL = "/api/stitch/" + stitchReviewUUID(row.ExportID) + "/stream"
		}
		if fact, ok := facts[id]; ok {
			item.publishState = fact.State
			item.holdAge = fact.Age
			item.calendarLabel = fact.When
			item.sourceLine = fact.Source
			item.card.PublishState = fact.State
			item.card.SourceLine = fact.Source
			item.card.VideoIDHint = fact.Hint
			item.card.Reconcile = fact.Reconcile
			item.card.AttachURL = "/review/approved/" + id + "/attach-youtube"
			item.card.AuthorizeURL = "/review/approved/" + id + "/authorize-upload"
		}
		items = append(items, item)
	}
	view := finishGallery(items, total, query, now, approvedGalleryPage())
	view.ApprovedPlayer = true
	return view
}

func buildReviewQueueGallery(rows []*db.ListStitchReviewWaitingRow, total int, query approvedQuery, now time.Time) templates.StitchReviewGalleryView {
	items := make([]approvedItem, 0, len(rows))
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		id := stitchReviewUUID(row.ID)
		item := newGalleryItem(row.Title, row.ShowName, row.CreatedByName, row.YoutubePlaylist, row.ThumbnailURL, reviewQueueCardHref(id, query.show), row.Portrait, row.Scheduled, row.DurationUs, galleryTime(row.QueueTime))
		item.card.ProjectID = id
		item.card.ReviewVersion = stitch.WaitingReviewVersion(row)
		items = append(items, item)
	}
	view := finishGallery(items, total, query, now, reviewQueuePage())
	if view.Shown > 0 {
		view.Issues = stitchReviewIssues()
	}
	return view
}

func newGalleryItem(title, showName, owner, playlist, thumb, href string, portrait, scheduled bool, duration int64, at time.Time) approvedItem {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Untitled"
	}
	show := reviewDisplayShow(showName)
	item := approvedItem{
		title: title, show: show, owner: strings.TrimSpace(owner), playlist: strings.TrimSpace(playlist),
		portrait: portrait, scheduled: scheduled, durationUS: duration, approvedAt: at,
	}
	item.card = templates.StitchReviewGalleryCard{
		Title: title, Href: href, Duration: galleryDuration(duration), ThumbnailURL: thumb,
	}
	if show != "No show" {
		item.card.Show = show
	}
	return item
}

func approvedGalleryPage() galleryPage {
	return galleryPage{
		title: "Approved", action: reviewApprovedPath, searchLabel: "Search approved videos",
		emptySummary: "No approved videos yet.", emptyText: "Nothing is approved yet.",
		cap: "approved", path: reviewApprovedPath,
		links: func(approvedQuery) []templates.StitchReviewGalleryLink {
			return []templates.StitchReviewGalleryLink{{Label: "Review", Href: reviewGalleryPath}}
		},
	}
}

func reviewQueuePage() galleryPage {
	return galleryPage{
		title: "Review", action: reviewGalleryPath, searchLabel: "Search the review queue",
		emptySummary: "No videos are waiting.", emptyText: "Nothing is waiting for review.",
		cap: "waiting", path: reviewGalleryPath,
		links: func(query approvedQuery) []templates.StitchReviewGalleryLink {
			return []templates.StitchReviewGalleryLink{
				{Label: "Play queue", Href: reviewQueuePlayHref(query.show)},
				{Label: "Approved", Href: reviewApprovedPath},
			}
		},
	}
}

func finishGallery(items []approvedItem, total int, query approvedQuery, now time.Time, page galleryPage) templates.StitchReviewGalleryView {
	view := templates.StitchReviewGalleryView{
		Title: page.title, Action: page.action, SearchLabel: page.searchLabel, EmptyText: page.emptyText,
		Links: page.links(query), Query: query.q, Show: query.show, Shows: approvedShows(items),
		Format: query.format, Sort: query.sort,
		Formats: galleryFormatChips(page.path, query), Sorts: gallerySortChips(page.path, query),
	}
	if len(items) == 0 {
		view.Empty = true
		view.Summary = page.emptySummary
		return view
	}
	filtered := filterApproved(items, query)
	sortApproved(filtered, query.sort)
	view.Shelves = approvedShelves(filtered, query.format, now)
	view.Shown = len(filtered)
	view.Loaded = len(items)
	view.Summary = approvedSummary(len(filtered), len(items))
	if total > len(items) {
		view.Notice = fmt.Sprintf("%d are %s. This page lists the %d most recent.", total, page.cap, len(items))
	}
	if len(filtered) == 0 {
		view.Miss = true
	}
	return view
}

func reviewQueueCardHref(id, show string) string {
	values := url.Values{}
	values.Set("id", id)
	if strings.TrimSpace(show) != "" {
		values.Set("show", show)
	}
	return reviewQueuePath + "?" + values.Encode()
}

func reviewQueuePlayHref(show string) string {
	show = strings.TrimSpace(show)
	if show == "" {
		return reviewQueuePath
	}
	return reviewQueuePath + "?show=" + url.QueryEscape(show)
}

func galleryTime(ts pgtype.Timestamptz) time.Time {
	if !ts.Valid {
		return time.Time{}
	}
	return ts.Time
}

func approvedShows(items []approvedItem) []string {
	names := make([]string, 0)
	for _, item := range items {
		if reviewShowSeen(names, item.show) {
			continue
		}
		names = append(names, item.show)
	}
	sort.SliceStable(names, func(i, j int) bool {
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
	if len(names) == 0 {
		return nil
	}
	return names
}

func filterApproved(items []approvedItem, query approvedQuery) []approvedItem {
	filtered := make([]approvedItem, 0, len(items))
	for _, item := range items {
		if query.format == "videos" && item.portrait {
			continue
		}
		if query.format == "shorts" && !item.portrait {
			continue
		}
		if query.show != "" && !strings.EqualFold(item.show, query.show) {
			continue
		}
		if query.q != "" && !approvedMatches(item, query.q) {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func approvedMatches(item approvedItem, q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	blob := strings.ToLower(strings.Join([]string{item.title, item.show, item.owner, item.playlist}, "\n"))
	return strings.Contains(blob, q)
}

func sortApproved(items []approvedItem, sortKey string) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch sortKey {
		case "oldest":
			if !a.approvedAt.Equal(b.approvedAt) {
				return a.approvedAt.Before(b.approvedAt)
			}
		case "title":
			if cmp := strings.Compare(strings.ToLower(a.title), strings.ToLower(b.title)); cmp != 0 {
				return cmp < 0
			}
		case "longest":
			if a.durationUS != b.durationUS {
				return a.durationUS > b.durationUS
			}
		default:
			if !a.approvedAt.Equal(b.approvedAt) {
				return a.approvedAt.After(b.approvedAt)
			}
		}
		return a.card.Href < b.card.Href
	})
}

func approvedShelves(items []approvedItem, format string, now time.Time) []templates.StitchReviewGalleryShelf {
	videos := make([]templates.StitchReviewGalleryCard, 0)
	shorts := make([]templates.StitchReviewGalleryCard, 0)
	for _, item := range items {
		item.card.Meta = approvedMeta(item, now)
		if item.portrait {
			shorts = append(shorts, item.card)
			continue
		}
		videos = append(videos, item.card)
	}
	shelves := make([]templates.StitchReviewGalleryShelf, 0, 2)
	if format != "shorts" && len(videos) > 0 {
		shelves = append(shelves, templates.StitchReviewGalleryShelf{
			Title: "Videos", Kind: "videos", Count: strconv.Itoa(len(videos)), Cards: videos,
		})
	}
	if format != "videos" && len(shorts) > 0 {
		shelves = append(shelves, templates.StitchReviewGalleryShelf{
			Title: "Shorts", Kind: "shorts", Count: strconv.Itoa(len(shorts)), Cards: shorts,
		})
	}
	return shelves
}

func approvedMeta(item approvedItem, now time.Time) string {
	parts := make([]string, 0, 4)
	if item.owner != "" {
		parts = append(parts, item.owner)
	}
	if when := galleryWhen(item.approvedAt, now); when != "" {
		parts = append(parts, when)
	}
	if item.publishState != "" {
		label := item.publishState
		if item.holdAge != "" && item.publishState == youtube.StateNeedsReconciliation {
			label += " · " + item.holdAge
		}
		parts = append(parts, label)
	} else if item.scheduled {
		parts = append(parts, "Scheduled")
	}
	if item.calendarLabel != "" {
		parts = append(parts, item.calendarLabel)
	}
	if item.sourceLine != "" {
		parts = append(parts, item.sourceLine)
	}
	if item.playlist != "" {
		parts = append(parts, item.playlist)
	}
	return strings.Join(parts, " · ")
}

func approvedSummary(shown, loaded int) string {
	if loaded == 1 && shown == 1 {
		return "1 video"
	}
	if shown == loaded {
		return strconv.Itoa(loaded) + " videos"
	}
	return strconv.Itoa(shown) + " of " + strconv.Itoa(loaded)
}

func galleryDuration(us int64) string {
	if us <= 0 {
		return ""
	}
	total := int(us / 1_000_000)
	hours := total / 3600
	minutes := (total % 3600) / 60
	secs := total % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, secs)
	}
	return fmt.Sprintf("%d:%02d", minutes, secs)
}

func galleryWhen(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return strconv.Itoa(int(d.Minutes())) + "m ago"
	}
	if d < 24*time.Hour {
		return strconv.Itoa(int(d.Hours())) + "h ago"
	}
	if d < 30*24*time.Hour {
		return strconv.Itoa(int(d.Hours()/24)) + "d ago"
	}
	return at.Format("Jan 2, 2006")
}

func galleryFormatChips(path string, query approvedQuery) []templates.StitchReviewGalleryChip {
	return []templates.StitchReviewGalleryChip{
		{Label: "All", Href: galleryHref(path, query, "all", query.sort), Current: query.format == "all"},
		{Label: "Videos", Href: galleryHref(path, query, "videos", query.sort), Current: query.format == "videos"},
		{Label: "Shorts", Href: galleryHref(path, query, "shorts", query.sort), Current: query.format == "shorts"},
	}
}

func gallerySortChips(path string, query approvedQuery) []templates.StitchReviewGalleryChip {
	return []templates.StitchReviewGalleryChip{
		{Label: "Latest", Href: galleryHref(path, query, query.format, "latest"), Current: query.sort == "latest"},
		{Label: "Oldest", Href: galleryHref(path, query, query.format, "oldest"), Current: query.sort == "oldest"},
		{Label: "Title", Href: galleryHref(path, query, query.format, "title"), Current: query.sort == "title"},
		{Label: "Longest", Href: galleryHref(path, query, query.format, "longest"), Current: query.sort == "longest"},
	}
}

func approvedGalleryHref(query approvedQuery, format, sortKey string) string {
	return galleryHref(reviewApprovedPath, query, format, sortKey)
}

func galleryHref(path string, query approvedQuery, format, sortKey string) string {
	values := url.Values{}
	if query.q != "" {
		values.Set("q", query.q)
	}
	if query.show != "" {
		values.Set("show", query.show)
	}
	if format != "" && format != "all" {
		values.Set("format", format)
	}
	if sortKey != "" && sortKey != "latest" {
		values.Set("sort", sortKey)
	}
	encoded := values.Encode()
	if encoded == "" {
		return path
	}
	return path + "?" + encoded
}
