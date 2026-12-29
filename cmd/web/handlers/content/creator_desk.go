package content

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/analyze"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	deskMonths   = 24
	deskLayerCap = 6
	deskGroupMax = 5
	deskAskHits  = 25
	deskShowHits = 30
)

var deskAvailOrder = []string{"public", "unlisted", "members_only", "private", "deleted"}

// deskForm is the creator page query. All means every linked channel.
type deskForm struct {
	Tab      string
	Query    string
	Also     string
	Or       string
	Scope    string
	From     string
	To       string
	Ask      string
	ShowAlso bool
	ShowOr   bool
	All      bool
	Video    bool
	Live     bool
	Short    bool
	Formats  []string
	Avails   []string
	Layers   []deskLayer
	Chosen   []string
}

// deskLayer is one include or exclude. Layers that share Group are AND.
type deskLayer struct {
	Group   int
	Scope   string
	Query   string
	Exclude bool
}

// loadCreatorDesk reads stored rollups and, when the query asks, runs one search.
// Opening the page does not mark a channel dirty and does not scan videos.
func loadCreatorDesk(c echo.Context, dbc *db.DatabaseConnection, creator *db.Creator, channels []*db.Channel) (templates.CreatorDesk, analyze.Report) {
	form := readDeskForm(c, channels)
	desk := templates.CreatorDesk{
		ID:          creatorID(creator),
		Tab:         form.Tab,
		Query:       form.Query,
		Also:        form.Also,
		Or:          form.Or,
		Scope:       form.Scope,
		ShowAlso:    form.ShowAlso,
		ShowOr:      form.ShowOr,
		Video:       form.Video,
		Live:        form.Live,
		Short:       form.Short,
		From:        form.From,
		To:          form.To,
		Ask:         form.Ask,
		HasQuery:    hasSearchText(form),
		FiltersOpen: len(form.Formats) > 0 || len(form.Avails) > 0 || form.From != "" || form.To != "",
		Avails:      form.Avails,
		Groups:      deskGroups(form.Layers),
		AllChannels: form.All,
		Channels:    deskChips(creatorID(creator), channels, form),
		Reset:       "/creators/" + creatorID(creator),
	}
	desk.SearchTab = creatorPath(desk.ID, deskValues(form, form.chosen(), "search"))
	desk.DupTab = creatorPath(desk.ID, deskValues(form, form.chosen(), "duplicates"))
	desk.AskTab = creatorPath(desk.ID, deskValues(form, form.chosen(), "ask"))
	desk.DeclineTab = creatorPath(desk.ID, deskValues(form, form.chosen(), "decline"))
	desk.Share = requestShare(c)

	ids := selectedChannelIDs(channels, form)
	if dbc == nil || dbc.Pool == nil {
		desk.HitNote = "Search is not available yet."
		desk.LoadError = desk.HitNote
		return desk, analyze.Report{Status: "fine"}
	}
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	rows, err := q.ListAnalyzerRollups(ctx, ids)
	if err != nil {
		if !missingSchema(err) {
			slog.Error("creator rollup", "error", err, "creator_id", desk.ID)
		}
		rows = nil
		desk.LoadError = "Chart data could not load. Try the filter again."
	}
	opt := analyzer.ScopeOptions{Channels: len(ids)}
	if len(ids) == 1 {
		if crawls, crawlErr := q.ListCatalogCrawlsForChannel(ctx, ids[0]); crawlErr == nil {
			opt.FeedsKnown = true
			opt.FeedsTotal = len(crawls)
			for _, crawl := range crawls {
				if crawl != nil && crawl.Status == "complete" {
					opt.FeedsIndexed++
				}
			}
		}
	} else if creator != nil && creator.ID.Valid {
		if crawls, crawlErr := q.ListCatalogCrawlsForCreator(ctx, creator.ID); crawlErr == nil {
			opt.FeedsKnown = true
			opt.FeedsTotal = len(crawls)
			for _, crawl := range crawls {
				if crawl != nil && crawl.Status == "complete" {
					opt.FeedsIndexed++
				}
			}
		}
	}
	report := storedCreatorReport(rows)
	desk.Totals = rollupTotals(rows, opt)
	weeks, err := q.ListAnalyzerWeeks(ctx, ids)
	if err != nil {
		if !missingSchema(err) {
			slog.Error("creator weeks", "error", err, "creator_id", desk.ID)
		}
		weeks = nil
		desk.LoadError = "Chart data could not load. Try the filter again."
	}

	switch form.Tab {
	case "duplicates":
		desk.Clusters = loadDeskClusters(ctx, q, ids)
		desk.ChartLabel = "Uploads"
		desk.Chart = monthBars(uploadCounts(rows), deskMonths)
		if len(desk.Chart) == 0 {
			desk.Chart = weekBars(weeks)
			if len(desk.Chart) > 0 {
				desk.ChartLabel = "Uploads this week"
			}
		}
	case "ask":
		desk.ChartLabel = "Uploads"
		desk.Chart = monthBars(uploadCounts(rows), deskMonths)
		answerDesk(ctx, dbc, ids, form, &desk)
	case "decline":
		view := declineView(rows, time.Now().UTC())
		view.ChannelID = declineChannelID(desk.Channels)
		desk.Decline = view
	default:
		fillDeskSearch(ctx, dbc, q, ids, rows, weeks, form, &desk)
	}
	if len(ids) == 0 && (desk.HasQuery || form.Ask != "") {
		desk.HitNote = "Link a channel before searching."
	}
	return desk, report
}

func fillDeskSearch(ctx context.Context, dbc *db.DatabaseConnection, q *db.Queries, ids []pgtype.UUID, rows []*db.ListAnalyzerRollupsRow, weeks []*db.ChannelCountWeek, form deskForm, desk *templates.CreatorDesk) {
	layers := searchLayers(form)
	if len(layers) == 0 || len(ids) == 0 {
		desk.ChartLabel = "Uploads"
		desk.Chart = monthBars(uploadCounts(rows), deskMonths)
		if len(desk.Chart) == 0 {
			desk.Chart = weekBars(weeks)
			if len(desk.Chart) > 0 {
				desk.ChartLabel = "Uploads this week"
			}
		}
		return
	}
	res, err := analyzer.Search(ctx, dbc, analyzer.Request{
		ChannelIDs:   ids,
		Layers:       layers,
		From:         dayPtr(form.From),
		To:           dayPtr(form.To),
		Formats:      deskFormatFilter(form.Formats),
		Availability: deskAvailFilter(form.Avails),
	})
	if err != nil {
		if errors.Is(err, analyzer.ErrEmptyQuery) || errors.Is(err, analyzer.ErrNoChannel) {
			desk.ChartLabel = "Uploads"
			desk.Chart = monthBars(uploadCounts(rows), deskMonths)
			if errors.Is(err, analyzer.ErrEmptyQuery) {
				desk.HitNote = "Add a word to include."
			}
			return
		}
		slog.Error("creator search", "error", err)
		desk.HitNote = searchNote(err)
		desk.LoadError = desk.HitNote
		desk.ChartLabel = "Uploads"
		desk.Chart = monthBars(uploadCounts(rows), deskMonths)
		return
	}
	shown := res.Hits
	if len(shown) > deskShowHits {
		shown = shown[:deskShowHits]
	}
	names := videoChannelNames(ctx, q, shown)
	desk.Hits = deskHits(shown, names, highlightQueries(layers))
	desk.ChartLabel = "Matches"
	desk.Chart = withMonthLinks(monthBars(matchCounts(res.Months), deskMonths), desk.ID, form)
	switch {
	case len(res.Hits) == 0:
		desk.HitNote = "No matches."
	case res.Partial:
		desk.HitNote = fmt.Sprintf("At least 2,000 matches. Showing the latest %d lines.", len(shown))
	case len(res.Hits) > len(shown):
		desk.HitNote = fmt.Sprintf("%d matches. Showing the latest %d lines.", len(res.Hits), len(shown))
	}
}

func answerDesk(ctx context.Context, dbc *db.DatabaseConnection, ids []pgtype.UUID, form deskForm, desk *templates.CreatorDesk) {
	question := strings.TrimSpace(form.Ask)
	if question == "" {
		question = form.Query
	}
	if question == "" || len(ids) == 0 {
		return
	}
	res, err := analyzer.Search(ctx, dbc, analyzer.Request{
		ChannelIDs:   ids,
		Layers:       askLayers(form),
		From:         dayPtr(form.From),
		To:           dayPtr(form.To),
		Formats:      deskFormatFilter(form.Formats),
		Availability: deskAvailFilter(form.Avails),
	})
	if err != nil {
		if errors.Is(err, analyzer.ErrEmptyQuery) {
			desk.AskErr = "Add a word to include."
			return
		}
		slog.Error("creator ask search", "error", err)
		desk.AskErr = searchNote(err)
		return
	}
	shown := res.Hits
	if len(shown) > deskAskHits {
		shown = shown[:deskAskHits]
	}
	desk.Hits = deskHits(shown, videoChannelNames(ctx, dbc.Queries(ctx), shown), highlightQueries(askLayers(form)))
	if len(res.Hits) == 0 {
		desk.AskErr = "No transcript matches to answer from."
		return
	}
	answer, err := Answer(ctx, question, askHits(shown))
	if err != nil {
		slog.Error("creator ask", "error", err)
		desk.AskErr = "The model could not answer."
		return
	}
	desk.Answer = answer
}

func loadDeskClusters(ctx context.Context, q *db.Queries, ids []pgtype.UUID) []templates.CreatorCluster {
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.ListCreatorMirrorClusters(ctx, ids)
	if err != nil {
		if !missingSchema(err) {
			slog.Error("creator duplicates", "error", err)
		}
		return nil
	}
	var (
		clusters []templates.CreatorCluster
		cur      pgtype.UUID
		members  []templates.CreatorHit
	)
	flush := func() {
		if len(members) > 1 {
			clusters = append(clusters, templates.CreatorCluster{Members: members})
		}
		members = nil
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		if cur.Valid && row.ClusterID != cur {
			flush()
		}
		cur = row.ClusterID
		start := 0.0
		if row.OffsetSeconds != nil {
			start = *row.OffsetSeconds
		}
		members = append(members, templates.CreatorHit{
			Title:   row.Title,
			Channel: row.Uploader,
			Href:    hitHref(row.VideoID, row.Media, row.Src, start, row.Media == "file"),
			Time:    clockLabel(start, row.Media == "file" && start > 0),
		})
	}
	flush()
	return clusters
}

func videoChannelNames(ctx context.Context, q *db.Queries, hits []analyzer.Hit) map[string]string {
	ids := make([]pgtype.UUID, 0, len(hits))
	seen := map[string]bool{}
	for _, hit := range hits {
		if !hit.VideoID.Valid {
			continue
		}
		key := hit.VideoID.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		ids = append(ids, hit.VideoID)
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.ListVideoUploaders(ctx, ids)
	if err != nil {
		if !missingSchema(err) {
			slog.Error("creator hit channels", "error", err)
		}
		return nil
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		if row != nil && row.ID.Valid {
			out[row.ID.String()] = row.Uploader
		}
	}
	return out
}

func highlightQueries(layers []analyzer.Layer) []string {
	var out []string
	seen := map[string]bool{}
	for _, layer := range layers {
		if layer.Exclude {
			continue
		}
		for _, lex := range strings.Fields(strings.ToLower(layer.Query)) {
			lex = strings.Trim(lex, `"'`)
			if len(lex) < 3 || seen[lex] {
				continue
			}
			seen[lex] = true
			out = append(out, lex)
		}
	}
	return out
}

func markSnippet(text string, terms []string) []templates.CreatorMark {
	if text == "" || len(terms) == 0 {
		if text == "" {
			return nil
		}
		return []templates.CreatorMark{{Text: text}}
	}
	want := map[string]bool{}
	for _, term := range terms {
		want[term] = true
	}
	var out []templates.CreatorMark
	var b strings.Builder
	flush := func(mark bool) {
		if b.Len() == 0 {
			return
		}
		out = append(out, templates.CreatorMark{Text: b.String(), On: mark})
		b.Reset()
	}
	var word strings.Builder
	wordOn := false
	inWord := false
	for _, r := range text {
		letter := unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\''
		if letter {
			if !inWord {
				flush(false)
				inWord = true
				wordOn = false
			}
			word.WriteRune(r)
			continue
		}
		if inWord {
			key := strings.ToLower(strings.Trim(word.String(), "'"))
			wordOn = want[key]
			b.WriteString(word.String())
			word.Reset()
			flush(wordOn)
			inWord = false
		}
		b.WriteRune(r)
	}
	if inWord {
		key := strings.ToLower(strings.Trim(word.String(), "'"))
		b.WriteString(word.String())
		flush(want[key])
	} else {
		flush(false)
	}
	return out
}

func deskHits(hits []analyzer.Hit, names map[string]string, terms []string) []templates.CreatorHit {
	out := make([]templates.CreatorHit, 0, len(hits))
	for _, hit := range hits {
		timed := hit.Scope == "spoken" || hit.Scope == "chat"
		title := hit.Title
		if title == "" {
			title = "(untitled)"
		}
		when := ""
		if !hit.Upload.IsZero() {
			when = hit.Upload.UTC().Format("2006-01-02")
		}
		item := templates.CreatorHit{
			Title:   title,
			Channel: names[hit.VideoID.String()],
			When:    when,
			Snippet: hit.Snippet,
			Quote:   markSnippet(hit.Snippet, terms),
			Href:    hitHref(hit.VideoID, hit.Media, hit.Src, hit.StartSec, timed && hit.Media == "file"),
		}
		if timed && hit.Snippet != "" {
			item.Time = clockLabel(hit.StartSec, true)
		}
		out = append(out, item)
	}
	return out
}

func askHits(hits []analyzer.Hit) []AskHit {
	out := make([]AskHit, 0, len(hits))
	for _, hit := range hits {
		id := ""
		if hit.VideoID.Valid {
			id = hit.VideoID.String()
		}
		out = append(out, AskHit{
			Title:    hit.Title,
			Snippet:  hit.Snippet,
			Media:    hit.Media,
			Src:      hit.Src,
			VideoID:  id,
			StartSec: hit.StartSec,
		})
	}
	return out
}

func hitHref(id pgtype.UUID, media, src string, start float64, timed bool) string {
	if media == "file" && id.Valid {
		href := "/videos/" + id.String()
		if timed {
			href += "?t=" + strconv.FormatFloat(start, 'f', 3, 64)
		}
		return href
	}
	if src != "" {
		return src
	}
	if id.Valid {
		return "/videos/" + id.String()
	}
	return ""
}

func clockLabel(sec float64, show bool) string {
	if !show {
		return ""
	}
	if sec < 0 {
		sec = 0
	}
	total := int(sec + 0.5)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return strconv.Itoa(h) + ":" + twoDigits(m) + ":" + twoDigits(s)
	}
	return strconv.Itoa(m) + ":" + twoDigits(s)
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func searchLayers(form deskForm) []analyzer.Layer {
	if len(form.Layers) > 0 {
		return layersFromDesk(form.Layers)
	}
	var layers []analyzer.Layer
	if form.Query != "" {
		layers = append(layers, analyzer.Layer{Group: 0, Scope: form.Scope, Query: form.Query})
	}
	if form.Also != "" {
		layers = append(layers, analyzer.Layer{Group: 0, Scope: form.Scope, Query: form.Also})
	}
	if form.Or != "" {
		layers = append(layers, analyzer.Layer{Group: 1, Scope: form.Scope, Query: form.Or})
	}
	return layers
}

func hasSearchText(form deskForm) bool {
	for _, layer := range searchLayers(form) {
		if !layer.Exclude && strings.TrimSpace(layer.Query) != "" {
			return true
		}
	}
	return false
}

func layersFromDesk(in []deskLayer) []analyzer.Layer {
	var layers []analyzer.Layer
	for _, layer := range in {
		query := strings.TrimSpace(layer.Query)
		if query == "" {
			continue
		}
		layers = append(layers, analyzer.Layer{
			Group:   layer.Group,
			Scope:   cleanScope(layer.Scope),
			Query:   query,
			Exclude: layer.Exclude,
		})
	}
	return layers
}

func askLayers(form deskForm) []analyzer.Layer {
	if layers := searchLayers(form); len(layers) > 0 {
		return layers
	}
	question := strings.TrimSpace(form.Ask)
	if question == "" {
		question = strings.TrimSpace(form.Query)
	}
	if question == "" {
		return nil
	}
	return []analyzer.Layer{{Scope: "spoken", Query: question}}
}

func readDeskForm(c echo.Context, channels []*db.Channel) deskForm {
	params := url.Values{}
	if c != nil && c.Request() != nil && c.Request().URL != nil {
		params = c.Request().URL.Query()
	}
	rawTab := strings.TrimSpace(params.Get("tab"))
	form := deskForm{
		Query: strings.TrimSpace(params.Get("q")),
		Also:  strings.TrimSpace(params.Get("also")),
		Or:    strings.TrimSpace(params.Get("orq")),
		Scope: cleanScope(params.Get("scope")),
		From:  cleanDay(params.Get("from")),
		To:    cleanDay(params.Get("to")),
		Ask:   strings.TrimSpace(params.Get("ask")),
	}
	if _, ok := params["also"]; ok {
		form.ShowAlso = true
	}
	if _, ok := params["orq"]; ok {
		form.ShowOr = true
	}
	form.Formats = pickedFormats(params["format"])
	form.Video, form.Live, form.Short = formatFlags(form.Formats)
	form.Avails = pickedAvails(params["avail"])
	form.Layers = readLayers(params)
	form.All, form.Chosen = chosenChannels(channels, params["ch"])
	switch rawTab {
	case "search", "duplicates", "ask", "decline":
		form.Tab = rawTab
	default:
		form.Tab = idleDeskTab(form)
	}
	return form
}

// idleDeskTab opens Decline unless the URL already carries a search or a question.
func idleDeskTab(form deskForm) string {
	if strings.TrimSpace(form.Ask) != "" {
		return "ask"
	}
	if deskHasQuery(form) || len(form.Formats) > 0 || len(form.Avails) > 0 || form.From != "" || form.To != "" {
		return "search"
	}
	return "decline"
}

func deskHasQuery(form deskForm) bool {
	for _, layer := range form.Layers {
		if strings.TrimSpace(layer.Query) != "" {
			return true
		}
	}
	return form.Query != "" || form.Also != "" || form.Or != ""
}

func readLayers(params url.Values) []deskLayer {
	if _, ok := params["lq"]; ok {
		return zipLayers(params["lq"], params["ls"], params["lg"], params["lx"])
	}
	return legacyLayers(params)
}

func zipLayers(queries, scopes, groups, excludes []string) []deskLayer {
	n := len(queries)
	if n > deskLayerCap {
		n = deskLayerCap
	}
	out := make([]deskLayer, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, deskLayer{
			Group:   clampGroup(layerAt(groups, i)),
			Scope:   cleanScope(layerAt(scopes, i)),
			Query:   strings.TrimSpace(layerAt(queries, i)),
			Exclude: excludeOn(layerAt(excludes, i)),
		})
	}
	return out
}

func legacyLayers(params url.Values) []deskLayer {
	scope := cleanScope(params.Get("scope"))
	var out []deskLayer
	if query := strings.TrimSpace(params.Get("q")); query != "" {
		out = append(out, deskLayer{Scope: scope, Query: query})
	}
	if _, ok := params["also"]; ok {
		out = append(out, deskLayer{Scope: scope, Query: strings.TrimSpace(params.Get("also"))})
	}
	if _, ok := params["orq"]; ok {
		out = append(out, deskLayer{Group: 1, Scope: scope, Query: strings.TrimSpace(params.Get("orq"))})
	}
	if len(out) > deskLayerCap {
		out = out[:deskLayerCap]
	}
	return out
}

func layerAt(vals []string, i int) string {
	if i < 0 || i >= len(vals) {
		return ""
	}
	return vals[i]
}

func clampGroup(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0
	}
	if n > deskGroupMax {
		return deskGroupMax
	}
	return n
}

func excludeOn(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true":
		return true
	default:
		return false
	}
}

func deskGroups(layers []deskLayer) []templates.CreatorGroup {
	if len(layers) == 0 {
		return []templates.CreatorGroup{{
			Layers: []templates.CreatorLayer{{Scope: "spoken"}},
		}}
	}
	var order []int
	seen := map[int]bool{}
	bucket := map[int][]templates.CreatorLayer{}
	for _, layer := range layers {
		if !seen[layer.Group] {
			seen[layer.Group] = true
			order = append(order, layer.Group)
		}
		bucket[layer.Group] = append(bucket[layer.Group], templates.CreatorLayer{
			Group:   layer.Group,
			Scope:   cleanScope(layer.Scope),
			Query:   layer.Query,
			Exclude: layer.Exclude,
		})
	}
	out := make([]templates.CreatorGroup, 0, len(order))
	for _, id := range order {
		out = append(out, templates.CreatorGroup{ID: id, Layers: bucket[id]})
	}
	return out
}

func chosenChannels(channels []*db.Channel, raw []string) (all bool, chosen []string) {
	allowed := map[string]bool{}
	n := 0
	for _, ch := range channels {
		if ch != nil && ch.ID.Valid {
			allowed[ch.ID.String()] = true
			n++
		}
	}
	seen := map[string]bool{}
	var keep []string
	for _, item := range raw {
		id := strings.TrimSpace(item)
		if allowed[id] && !seen[id] {
			seen[id] = true
			keep = append(keep, id)
		}
	}
	if len(keep) == 0 || len(keep) == n {
		return true, nil
	}
	return false, keep
}

func (f deskForm) chosen() []string {
	if f.All {
		return nil
	}
	return f.Chosen
}

func selectedChannelIDs(channels []*db.Channel, form deskForm) []pgtype.UUID {
	want := map[string]bool{}
	if !form.All {
		for _, id := range form.Chosen {
			want[id] = true
		}
	}
	var ids []pgtype.UUID
	for _, ch := range channels {
		if ch == nil || !ch.ID.Valid {
			continue
		}
		if form.All || want[ch.ID.String()] {
			ids = append(ids, ch.ID)
		}
	}
	if ids == nil {
		return []pgtype.UUID{}
	}
	return ids
}

func deskChips(creatorID string, channels []*db.Channel, form deskForm) []templates.CreatorChip {
	var ids []string
	names := map[string]string{}
	for _, ch := range channels {
		if ch == nil || !ch.ID.Valid {
			continue
		}
		id := ch.ID.String()
		ids = append(ids, id)
		name := strings.TrimSpace(ch.Uploader)
		if name == "" {
			name = ch.IdentityKey
		}
		names[id] = name
	}
	on := map[string]bool{}
	if form.All {
		for _, id := range ids {
			on[id] = true
		}
	} else {
		for _, id := range form.Chosen {
			on[id] = true
		}
	}
	out := make([]templates.CreatorChip, 0, len(ids))
	for _, id := range ids {
		out = append(out, templates.CreatorChip{
			ID:   id,
			Name: names[id],
			On:   on[id],
			Href: creatorPath(creatorID, deskValues(form, toggleIDs(ids, on, id), form.Tab)),
		})
	}
	return out
}

func toggleIDs(all []string, on map[string]bool, id string) []string {
	next := map[string]bool{}
	for key, value := range on {
		if value {
			next[key] = true
		}
	}
	if next[id] {
		delete(next, id)
	} else {
		next[id] = true
	}
	if len(next) == 0 || len(next) == len(all) {
		return nil
	}
	var out []string
	for _, item := range all {
		if next[item] {
			out = append(out, item)
		}
	}
	return out
}

func deskValues(form deskForm, chosen []string, tab string) url.Values {
	v := url.Values{}
	if len(form.Layers) > 0 {
		for _, layer := range form.Layers {
			if strings.TrimSpace(layer.Query) == "" {
				continue
			}
			v.Add("lq", layer.Query)
			v.Add("ls", cleanScope(layer.Scope))
			v.Add("lg", strconv.Itoa(layer.Group))
			if layer.Exclude {
				v.Add("lx", "1")
			} else {
				v.Add("lx", "0")
			}
		}
	} else {
		if form.Query != "" {
			v.Set("q", form.Query)
		}
		if form.Scope != "" && form.Scope != "spoken" {
			v.Set("scope", form.Scope)
		}
		if form.ShowAlso || form.Also != "" {
			v.Set("also", form.Also)
		}
		if form.ShowOr || form.Or != "" {
			v.Set("orq", form.Or)
		}
	}
	for _, format := range form.Formats {
		v.Add("format", format)
	}
	for _, avail := range form.Avails {
		v.Add("avail", avail)
	}
	if form.From != "" {
		v.Set("from", form.From)
	}
	if form.To != "" {
		v.Set("to", form.To)
	}
	if tab == "ask" && form.Ask != "" {
		v.Set("ask", form.Ask)
	}
	if tab != "" {
		v.Set("tab", tab)
	}
	for _, id := range chosen {
		v.Add("ch", id)
	}
	return v
}

func creatorPath(id string, v url.Values) string {
	if id == "" {
		id = "0"
	}
	enc := v.Encode()
	if enc == "" {
		return "/creators/" + id
	}
	return "/creators/" + id + "?" + enc
}

func cleanScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "chat", "title", "description", "tags":
		return strings.ToLower(strings.TrimSpace(scope))
	default:
		return "spoken"
	}
}

func cleanDay(raw string) string {
	raw = strings.TrimSpace(raw)
	if _, err := time.Parse("2006-01-02", raw); err != nil {
		return ""
	}
	return raw
}

func dayPtr(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return nil
	}
	return &t
}

func pickedFormats(in []string) []string {
	has := map[string]bool{}
	for _, raw := range in {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "video", "livestream", "short":
			has[strings.ToLower(strings.TrimSpace(raw))] = true
		}
	}
	var out []string
	for _, format := range []string{"video", "livestream", "short"} {
		if has[format] {
			out = append(out, format)
		}
	}
	return out
}

func formatFlags(formats []string) (video, live, short bool) {
	for _, format := range formats {
		switch format {
		case "video":
			video = true
		case "livestream":
			live = true
		case "short":
			short = true
		}
	}
	return video, live, short
}

// deskFormatFilter drops the format filter when every format is selected or none is.
// An unlabeled video still matches in both of those cases.
func deskFormatFilter(checked []string) []string {
	if len(checked) == 0 || len(checked) >= 3 {
		return nil
	}
	return append([]string(nil), checked...)
}

func pickedAvails(in []string) []string {
	has := map[string]bool{}
	for _, raw := range in {
		key := strings.ToLower(strings.TrimSpace(raw))
		switch key {
		case "public", "unlisted", "members_only", "private", "deleted":
			has[key] = true
		}
	}
	var out []string
	for _, name := range deskAvailOrder {
		if has[name] {
			out = append(out, name)
		}
	}
	return out
}

// deskAvailFilter drops the availability filter when every offered state is
// selected or none is, so an unlabeled row still matches.
func deskAvailFilter(checked []string) []string {
	if len(checked) == 0 || len(checked) >= len(deskAvailOrder) {
		return nil
	}
	return append([]string(nil), checked...)
}

func creatorID(creator *db.Creator) string {
	if creator == nil || !creator.ID.Valid {
		return ""
	}
	return creator.ID.String()
}

func storedCreatorReport(rows []*db.ListAnalyzerRollupsRow) analyze.Report {
	snap := analyzer.Counts(scopeRows(rows), analyzer.ScopeOptions{Channels: len(rows)})
	if !snap.HasComplete {
		return analyze.Report{Signals: []analyze.Signal{}}
	}
	checks := analyzer.Checks(snap.Months, time.Now().UTC(), analyzer.MinVerdictUploads)
	signals := analyzer.CheckSignals(checks)
	if signals == nil {
		signals = []analyze.Signal{}
	}
	return analyze.Report{Status: analyzer.CheckStatus(checks), Signals: signals}
}

func rollupTotals(rows []*db.ListAnalyzerRollupsRow, opt analyzer.ScopeOptions) templates.CreatorTotals {
	if opt.Channels < 1 {
		opt.Channels = len(rows)
	}
	return totalsFromSnapshot(analyzer.Counts(scopeRows(rows), opt))
}

func totalsFromSnapshot(snap analyzer.ScopeCounts) templates.CreatorTotals {
	totals := templates.CreatorTotals{Status: snap.State, Coverage: "—"}
	if !snap.HasComplete {
		return totals
	}
	totals.Videos = snap.Videos
	totals.Files = snap.Files
	totals.Transcripts = snap.Transcripts
	totals.Coverage = snap.Coverage().Label
	if !snap.SnapshotAt.IsZero() {
		totals.Refreshed = snap.SnapshotAt.UTC().Format("2 Jan 2006")
	}
	if snap.Sources.Captions+snap.Sources.Local > 0 {
		totals.SourceNote = fmt.Sprintf("%d from captions · %d from local transcription", snap.Sources.Captions, snap.Sources.Local)
	} else if snap.Transcripts > 0 {
		totals.SourceNote = "Transcript source is not in this snapshot yet."
	}
	if snap.FeedsKnown {
		totals.Feeds = fmt.Sprintf("catalog %d of %d indexed", snap.CatalogFeedsIndexed, snap.CatalogFeedsTotal)
	}
	return totals
}

func uploadCounts(rows []*db.ListAnalyzerRollupsRow) map[string]int64 {
	snap := analyzer.Counts(scopeRows(rows), analyzer.ScopeOptions{Channels: len(rows)})
	counts := map[string]int64{}
	for _, month := range snap.Months {
		counts[month.Month] = month.Uploads
	}
	return counts
}

func addMonthJSON(dst map[string]int64, raw []byte) {
	for _, point := range analyzer.ParseMonths(raw) {
		dst[point.Month] += point.Uploads
	}
}

func monthKey(month string) bool {
	_, err := time.Parse("2006-01", month)
	return err == nil
}

func matchCounts(months []analyzer.MonthBucket) map[string]int64 {
	counts := map[string]int64{}
	for _, bucket := range months {
		if !monthKey(bucket.Month) {
			continue
		}
		counts[bucket.Month] += int64(bucket.Videos)
	}
	return counts
}

func monthBars(counts map[string]int64, n int) []templates.CreatorBar {
	if n <= 0 || len(counts) == 0 {
		return nil
	}
	var latest time.Time
	var any bool
	for key, count := range counts {
		t, err := time.Parse("2006-01", key)
		if err != nil {
			continue
		}
		if count != 0 {
			any = true
		}
		if t.After(latest) {
			latest = t
		}
	}
	if !any || latest.IsZero() {
		return nil
	}
	start := latest.AddDate(0, 1-n, 0)
	keys := make([]string, 0, n)
	vals := make([]int64, 0, n)
	var max int64
	for i := 0; i < n; i++ {
		key := start.AddDate(0, i, 0).Format("2006-01")
		keys = append(keys, key)
		vals = append(vals, counts[key])
		if counts[key] > max {
			max = counts[key]
		}
	}
	trim := 0
	for trim < len(vals) && vals[trim] == 0 {
		trim++
	}
	keys = keys[trim:]
	vals = vals[trim:]
	if max < 1 {
		max = 1
	}
	out := make([]templates.CreatorBar, 0, len(keys))
	for i, key := range keys {
		t, _ := time.Parse("2006-01", key)
		label := t.Format("Jan")
		if t.Month() == time.January {
			label = t.Format("Jan 06")
		}
		height := int(vals[i] * 100 / max)
		if vals[i] > 0 && height < 4 {
			height = 4
		}
		out = append(out, templates.CreatorBar{Label: label, Month: key, Count: vals[i], Height: height})
	}
	return out
}

func withMonthLinks(bars []templates.CreatorBar, id string, form deskForm) []templates.CreatorBar {
	if len(bars) == 0 {
		return bars
	}
	out := append([]templates.CreatorBar(nil), bars...)
	for i := range out {
		from, to, ok := monthSpan(out[i].Month)
		if !ok {
			continue
		}
		next := form
		next.From = from
		next.To = to
		out[i].Href = creatorPath(id, deskValues(next, form.chosen(), "search"))
	}
	return out
}

func monthSpan(month string) (string, string, bool) {
	start, err := time.Parse("2006-01", month)
	if err != nil {
		return "", "", false
	}
	end := start.AddDate(0, 1, -1)
	return start.Format("2006-01-02"), end.Format("2006-01-02"), true
}

func weekBars(rows []*db.ChannelCountWeek) []templates.CreatorBar {
	if len(rows) == 0 {
		return nil
	}
	sums := map[string]int64{}
	for _, row := range rows {
		if row == nil || !row.WeekStart.Valid {
			continue
		}
		sums[row.WeekStart.Time.UTC().Format("2006-01-02")] += row.VideoCount
	}
	if len(sums) == 0 {
		return nil
	}
	keys := make([]string, 0, len(sums))
	var max int64
	for key, count := range sums {
		keys = append(keys, key)
		if count > max {
			max = count
		}
	}
	sort.Strings(keys)
	if max < 1 {
		max = 1
	}
	out := make([]templates.CreatorBar, 0, len(keys))
	for _, key := range keys {
		t, _ := time.Parse("2006-01-02", key)
		height := int(sums[key] * 100 / max)
		if sums[key] > 0 && height < 4 {
			height = 4
		}
		out = append(out, templates.CreatorBar{Label: t.Format("Jan 02"), Count: sums[key], Height: height})
	}
	return out
}

func requestShare(c echo.Context) string {
	if c == nil || c.Request() == nil || c.Request().URL == nil {
		return ""
	}
	req := c.Request()
	if req.URL.Scheme != "" && req.URL.Host != "" {
		return req.URL.String()
	}
	if req.Host == "" {
		return req.URL.RequestURI()
	}
	return c.Scheme() + "://" + req.Host + req.URL.RequestURI()
}

func searchNote(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" {
		return "Search took too long. Narrow the channels or the dates."
	}
	if missingSchema(err) {
		return "Search is not available yet."
	}
	return "Search failed."
}

func missingSchema(err error) bool {
	if db.IsUndefinedColumnErr(err) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42883"
}
