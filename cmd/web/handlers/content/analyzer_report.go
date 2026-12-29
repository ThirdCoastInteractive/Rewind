package content

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"

	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/db"
)

// scopeCoverage is videos with a transcript divided by videos in one snapshot.
// File and catalog counts are a partition. When the catalog has never been
// indexed, the denominator is the archived files.
func scopeCoverage(files, catalog, transcripts int64) (label, detail, note string) {
	snap := analyzer.ScopeCounts{
		Files:                files,
		Videos:               files + catalog,
		VideosInScope:        files + catalog,
		Transcripts:          transcripts,
		VideosWithTranscript: transcripts,
		HasComplete:          true,
		CatalogNeverIndexed:  catalog == 0 && files > 0,
	}
	cov := snap.Coverage()
	return cov.Label, cov.Detail, cov.Note
}

func analyzerScopeURL(name, scope string) string {
	u := "/channels/analyze?name=" + url.QueryEscape(name)
	if scope == "family" {
		u += "&scope=family"
	}
	return u
}

func partialMonthNote(now time.Time) string {
	now = now.UTC()
	last := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if now.Day() >= last {
		return ""
	}
	return fmt.Sprintf("%s is still in progress (%d of %d days). That month is not like-for-like.", now.Format("January 2006"), now.Day(), last)
}

func analyzerCountLine(snap analyzer.ScopeCounts, refreshed string) string {
	switch snap.State {
	case analyzer.CountRecounting:
		return countJobLine("Recounting", snap, refreshed)
	case analyzer.CountFailed:
		line := "Failed"
		if snap.HasComplete {
			line = "Showing last complete count · Failed"
		}
		if snap.FailReason != "" {
			line += " · " + snap.FailReason
		}
		if snap.HasComplete && snap.ProgressTotal > 0 {
			line += fmt.Sprintf(" · %d of %d done", snap.ProgressDone, snap.ProgressTotal)
		}
		if !snap.StartedAt.IsZero() {
			line += " · started " + snap.StartedAt.UTC().Format("2 Jan 2006, 15:04 UTC")
		}
		if refreshed != "" {
			line += " · last updated " + refreshed
		}
		return line
	case analyzer.CountCurrent:
		line := "Counts current"
		if refreshed != "" {
			line += " · last updated " + refreshed
		}
		if snap.CatalogNeverIndexed {
			line += " · catalog never indexed"
		}
		if snap.FeedsKnown {
			line += fmt.Sprintf(" · catalog feeds %d of %d indexed", snap.CatalogFeedsIndexed, snap.CatalogFeedsTotal)
		}
		return line
	default:
		return "Not counted yet. Zero is not a result until a count finishes."
	}
}

func countJobLine(word string, snap analyzer.ScopeCounts, refreshed string) string {
	line := "Showing last complete count · " + word
	if snap.ProgressTotal > 0 {
		line += fmt.Sprintf(" · %d of %d done", snap.ProgressDone, snap.ProgressTotal)
	}
	if !snap.StartedAt.IsZero() {
		line += " · started " + snap.StartedAt.UTC().Format("2 Jan 2006, 15:04 UTC")
	}
	if refreshed != "" {
		line += " · last updated " + refreshed
	}
	return line
}

func rememberAnalyzerCreator(ctx context.Context, q *db.Queries, ch *db.Channel, page *templates.AnalyzerPageData) {
	if page == nil {
		return
	}
	wantedFamily := page.ScopeFamily
	if ch == nil || !ch.CreatorID.Valid || q == nil {
		page.FamilyScopeURL = ""
		page.ScopeFamily = false
		if wantedFamily && page.ActionError == "" {
			page.ActionError = "This channel is not in a creator family."
		}
		return
	}
	creator, err := q.GetCreator(ctx, ch.CreatorID)
	if err != nil || creator == nil || strings.TrimSpace(creator.Name) == "" {
		page.FamilyScopeURL = ""
		page.ScopeFamily = false
		if wantedFamily && page.ActionError == "" {
			page.ActionError = "This channel is not in a creator family."
		}
		return
	}
	page.CreatorHref = "/creators/" + creator.ID.String()
	page.CreatorLabel = creator.Name
}

func applyChannelSnapshot(page *templates.AnalyzerPageData, rollup analyzerRollup, now time.Time) {
	applyChannelSnapshotOpt(page, rollup, analyzer.ScopeOptions{Channels: 1}, now)
}

func applyChannelSnapshotOpt(page *templates.AnalyzerPageData, rollup analyzerRollup, opt analyzer.ScopeOptions, now time.Time) {
	if page == nil {
		return
	}
	if opt.Channels < 1 {
		opt.Channels = 1
	}
	applyScope(page, analyzer.Counts([]analyzer.ScopeRow{scopeFromRollup(rollup)}, opt), now)
	page.Availability = storedAvailability(rollup)
}

func analyzerChannelOptions(ctx context.Context, q *db.Queries, channelID pgtype.UUID) analyzer.ScopeOptions {
	opt := analyzer.ScopeOptions{Channels: 1}
	if q == nil || !channelID.Valid {
		return opt
	}
	crawls, err := q.ListCatalogCrawlsForChannel(ctx, channelID)
	if err != nil {
		return opt
	}
	opt.FeedsKnown = true
	opt.FeedsTotal = len(crawls)
	for _, crawl := range crawls {
		if crawl != nil && crawl.Status == "complete" {
			opt.FeedsIndexed++
		}
	}
	return opt
}

func scopeFromRollup(row analyzerRollup) analyzer.ScopeRow {
	return analyzer.ScopeRow{
		FileCount:       row.FileCount,
		CatalogCount:    row.CatalogCount,
		TranscriptCount: row.TranscriptCount,
		ChatCount:       row.ChatVideoCount,
		Refreshed:       row.RefreshedAt.Valid,
		RefreshedAt:     row.RefreshedAt.Time,
		Dirty:           row.DirtyAt.Valid,
		DirtyAt:         row.DirtyAt.Time,
		Uploads:         row.Uploads,
		Autopsy:         row.Autopsy,
	}
}

func scopeRows(rows []*db.ListAnalyzerRollupsRow) []analyzer.ScopeRow {
	out := make([]analyzer.ScopeRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, analyzer.ScopeRow{
			FileCount:       row.FileCount,
			CatalogCount:    row.CatalogCount,
			TranscriptCount: row.TranscriptCount,
			ChatCount:       row.ChatVideoCount,
			Refreshed:       row.RefreshedAt.Valid,
			RefreshedAt:     row.RefreshedAt.Time,
			Dirty:           row.DirtyAt.Valid,
			DirtyAt:         row.DirtyAt.Time,
			Uploads:         row.UploadsByMonth,
			Autopsy:         row.Autopsy,
		})
	}
	return out
}

func applyScope(page *templates.AnalyzerPageData, snap analyzer.ScopeCounts, now time.Time) {
	if page == nil {
		return
	}
	page.CountState = snap.State
	if page.CountState == "" {
		page.CountState = analyzer.CountNever
	}
	page.ShowCounts = snap.HasComplete
	page.Updating = snap.State == analyzer.CountRecounting || snap.State == analyzer.CountFailed || snap.State == analyzer.CountNever
	page.FileCount = 0
	page.CatalogCount = 0
	page.TranscriptCount = 0
	page.ChatVideoCount = 0
	page.CaptionTranscripts = 0
	page.LocalTranscripts = 0
	page.CatalogFeedsIndexed = snap.CatalogFeedsIndexed
	page.CatalogFeedsTotal = snap.CatalogFeedsTotal
	page.FeedsKnown = snap.FeedsKnown
	page.RefreshedAt = ""
	page.CoverageN = 0
	if snap.HasComplete {
		page.FileCount = snap.Files
		catalog := snap.VideosInScope - snap.Files
		if catalog < 0 {
			catalog = 0
		}
		page.CatalogCount = catalog
		page.TranscriptCount = snap.Transcripts
		page.ChatVideoCount = snap.Chat
		page.CaptionTranscripts = snap.Sources.Captions
		page.LocalTranscripts = snap.Sources.Local
		page.CoverageN = snap.VideosWithTranscript
		if !snap.SnapshotAt.IsZero() {
			page.RefreshedAt = snap.SnapshotAt.UTC().Format("2 Jan 2006, 15:04 UTC")
		}
	}
	page.CountLine = analyzerCountLine(snap, page.RefreshedAt)
	cov := snap.Coverage()
	page.CoverageLabel = cov.Label
	page.CoverageDetail = cov.Detail
	page.CoverageNote = cov.Note
	page.ReportTitle = now.UTC().Format("January 2006") + " monthly report"
	page.PartialNote = partialMonthNote(now)
	page.Uploads = analyzerMonths(snap.Months)
	page.UploadMax = 0
	for _, month := range page.Uploads {
		if month.Count > page.UploadMax {
			page.UploadMax = month.Count
		}
	}
	page.ThinNote = ""
	page.Status = ""
	page.Signals = nil
	page.Report = templates.DeclineView{}
	if snap.HasComplete {
		page.Report = declineFromSnapshot(snap, now)
		checks := analyzer.Checks(snap.Months, now, analyzer.MinVerdictUploads)
		page.Status = analyzer.CheckStatus(checks)
		page.Signals = analyzer.CheckSignals(checks)
		if snap.VideosInScope > 0 && snap.VideosInScope < int64(analyzer.MinVerdictUploads) {
			page.ThinNote = fmt.Sprintf("This scope has %d videos. A verdict needs more uploads before it is shown.", snap.VideosInScope)
		}
	}
	if page.ScopeLabel == "" && page.Uploader != "" {
		page.ScopeLabel = "Scope: channel " + page.Uploader
	}
}

func analyzerMonths(points []analyzer.MonthPoint) []templates.AnalyzerMonth {
	if len(points) == 0 {
		return nil
	}
	out := make([]templates.AnalyzerMonth, len(points))
	for i, point := range points {
		out[i] = templates.AnalyzerMonth{Label: point.Month, Count: point.Uploads}
	}
	return out
}

func applyFamilySnapshot(ctx context.Context, q *db.Queries, ch *db.Channel, page *templates.AnalyzerPageData, now time.Time) {
	if page == nil || ch == nil || !ch.CreatorID.Valid || q == nil {
		if page != nil {
			page.ScopeFamily = false
		}
		return
	}
	creator, err := q.GetCreator(ctx, ch.CreatorID)
	if err != nil || creator == nil {
		page.ScopeFamily = false
		page.ActionError = "Couldn't load the creator family. Showing this channel."
		return
	}
	page.CreatorHref = "/creators/" + creator.ID.String()
	page.CreatorLabel = creator.Name
	channels, err := q.ListChannelsByCreator(ctx, ch.CreatorID)
	if err != nil {
		page.ScopeFamily = false
		page.ActionError = "Couldn't load the creator family. Showing this channel."
		return
	}
	ids := make([]pgtype.UUID, 0, len(channels))
	for _, row := range channels {
		if row != nil && row.ID.Valid {
			ids = append(ids, row.ID)
		}
	}
	page.ScopeLabel = fmt.Sprintf("Scope: creator family %s · %d channels", creator.Name, len(ids))
	if len(ids) == 0 {
		page.ShowCounts = false
		page.CountState = analyzer.CountNever
		page.Updating = true
		page.CountLine = "This creator family has no channels to count."
		page.CoverageLabel = "—"
		page.CoverageDetail = "no videos in scope"
		page.CoverageNote = "no videos in scope"
		return
	}
	rows, err := q.ListAnalyzerRollups(ctx, ids)
	if err != nil {
		slog.Error("analyzer family rollup failed", "error", err, "creator", creator.Name)
		page.ScopeFamily = false
		page.ActionError = "Couldn't read the family counts. Showing this channel."
		return
	}
	opt := analyzer.ScopeOptions{Channels: len(ids)}
	if crawls, crawlErr := q.ListCatalogCrawlsForCreator(ctx, ch.CreatorID); crawlErr == nil {
		opt.FeedsKnown = true
		opt.FeedsTotal = len(crawls)
		for _, crawl := range crawls {
			if crawl != nil && crawl.Status == "complete" {
				opt.FeedsIndexed++
			}
		}
	}
	var avail analyzerRollup
	for _, row := range rows {
		if row == nil || !row.RefreshedAt.Valid {
			continue
		}
		avail.AvailPublic += row.AvailPublic
		avail.AvailUnlisted += row.AvailUnlisted
		avail.AvailMembersOnly += row.AvailMembersOnly
		avail.AvailPrivate += row.AvailPrivate
		avail.AvailDeleted += row.AvailDeleted
		avail.AvailMissing += row.AvailMissing
		avail.AvailUnknown += row.AvailUnknown
	}
	snap := analyzer.Counts(scopeRows(rows), opt)
	if !snap.HasComplete {
		page.ShowCounts = false
		page.CountState = snap.State
		if page.CountState == "" {
			page.CountState = analyzer.CountNever
		}
		page.Updating = true
		page.FileCount = 0
		page.CatalogCount = 0
		page.TranscriptCount = 0
		page.ChatVideoCount = 0
		page.CountLine = "This creator family has not been counted yet."
		if snap.State == analyzer.CountFailed && snap.FailReason != "" {
			page.CountLine = "Failed · " + snap.FailReason
		}
		page.CoverageLabel = "—"
		page.CoverageDetail = "not counted yet"
		page.CoverageNote = "not counted yet"
		page.Report = templates.DeclineView{}
		page.Signals = nil
		page.Status = ""
		page.Availability = nil
		page.ThinNote = ""
		page.ScopeFamily = true
		return
	}
	applyScope(page, snap, now)
	page.Availability = storedAvailability(avail)
	page.ScopeFamily = true
	page.ScopeLabel = fmt.Sprintf("Scope: creator family %s · %d channels", creator.Name, len(ids))
	if snap.ChannelTotal > snap.CompleteChannels {
		page.CountLine += fmt.Sprintf(" · %d channels not counted yet", snap.ChannelTotal-snap.CompleteChannels)
	}
}

// HandleAnalyzerRecount serves POST /channels/analyze/recount.
// It marks the stored rollup dirty. It does not scan videos.
func HandleAnalyzerRecount(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		name := c.FormValue("uploader")
		scope := c.FormValue("scope")
		if scope != "family" {
			scope = ""
		}
		back := analyzerScopeURL(name, scope)
		if dbc == nil || dbc.Pool == nil {
			return c.Redirect(302, back)
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		overview, err := q.GetChannelOverview(ctx, name)
		if err != nil {
			return c.Redirect(302, "/channels")
		}
		ch := lookupAnalyzerChannel(ctx, dbc, overview)
		if ch == nil || !ch.ID.Valid {
			return c.Redirect(302, back)
		}
		ids := []pgtype.UUID{ch.ID}
		if scope == "family" && ch.CreatorID.Valid {
			channels, listErr := q.ListChannelsByCreator(ctx, ch.CreatorID)
			if listErr == nil && len(channels) > 0 {
				ids = ids[:0]
				for _, row := range channels {
					if row != nil && row.ID.Valid {
						ids = append(ids, row.ID)
					}
				}
			}
		}
		for _, id := range ids {
			if insErr := sqlcQueries(dbc.Pool).AnalyzerEnsureArgs(ctx, id); insErr != nil {
				slog.Error("analyzer recount ensure failed", "error", insErr)
				return c.Redirect(302, back)
			}
		}
		if err = sqlcQueries(dbc.Pool).AnalyzerRecountArgs(ctx, ids); err != nil {
			slog.Error("analyzer recount failed", "error", err)
		}
		return c.Redirect(302, back)
	}
}
