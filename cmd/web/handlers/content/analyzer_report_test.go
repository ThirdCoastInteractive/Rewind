package content

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

func TestScopeCoverageUsesTheSameSnapshot(t *testing.T) {
	label, detail, note := scopeCoverage(3, 0, 3)
	if label != "100%" || detail != "3 of 3" || note != "of archived videos; catalog has not been indexed" {
		t.Fatalf("%s %s %s", label, detail, note)
	}
	label, detail, note = scopeCoverage(2, 8, 5)
	if label != "50%" || detail != "5 of 10" {
		t.Fatalf("%s %s %s", label, detail, note)
	}
	label, detail, note = scopeCoverage(0, 0, 3)
	if label != "—" || detail != "no videos in scope" {
		t.Fatalf("%s %s", label, detail)
	}
}

func TestChannelSnapshotHidesZerosUntilCounted(t *testing.T) {
	var page templates.AnalyzerPageData
	applyChannelSnapshot(&page, analyzerRollup{FileCount: 0, TranscriptCount: 0}, time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC))
	if page.ShowCounts || page.CountState != "never_run" || page.CoverageLabel != "—" {
		t.Fatalf("%+v", page)
	}
	if page.CountLine == "" || page.ReportTitle != "October 2026 monthly report" {
		t.Fatal(page.CountLine, page.ReportTitle)
	}

	when := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	applyChannelSnapshot(&page, analyzerRollup{
		FileCount:       3,
		TranscriptCount: 3,
		RefreshedAt:     pgtype.Timestamptz{Time: when, Valid: true},
		DirtyAt:         pgtype.Timestamptz{Time: when, Valid: true},
		Uploads:         []byte(`{"2026-09":{"video":3,"long_views":12}}`),
	}, time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC))
	if !page.ShowCounts || page.CountState != "recounting" || page.FileCount != 3 || page.CoverageLabel != "100%" {
		t.Fatalf("state %s show %v label %s files %d", page.CountState, page.ShowCounts, page.CoverageLabel, page.FileCount)
	}
	if page.Uploads == nil || page.Uploads[0].Count != 3 {
		t.Fatalf("uploads %#v", page.Uploads)
	}
	if page.PartialNote == "" {
		t.Fatal("partial month")
	}
}

func TestFamilyRollupMarksADirtyMemberStale(t *testing.T) {
	rows := []*db.ListAnalyzerRollupsRow{
		{FileCount: 5, RefreshedAt: pgtype.Timestamptz{Time: time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC), Valid: true}, DirtyAt: pgtype.Timestamptz{Time: time.Date(2026, 10, 13, 1, 0, 0, 0, time.UTC), Valid: true}},
		{FileCount: 2, RefreshedAt: pgtype.Timestamptz{Time: time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC), Valid: true}},
	}
	var summed analyzerRollup
	for _, row := range rows {
		if row == nil || !row.RefreshedAt.Valid {
			continue
		}
		summed.FileCount += row.FileCount
		if row.DirtyAt.Valid {
			summed.DirtyAt = row.DirtyAt
		}
		if !summed.RefreshedAt.Valid || row.RefreshedAt.Time.Before(summed.RefreshedAt.Time) {
			summed.RefreshedAt = row.RefreshedAt
		}
	}
	page := templates.AnalyzerPageData{}
	applyChannelSnapshot(&page, summed, time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC))
	if page.CountState != "recounting" || page.FileCount != 7 || !strings.Contains(page.CountLine, "Recounting") {
		t.Fatalf("state %s files %d line %s", page.CountState, page.FileCount, page.CountLine)
	}
}

func TestFamilySnapshotSkipsUncountedChannels(t *testing.T) {
	rows := []*db.ListAnalyzerRollupsRow{
		{FileCount: 31, CatalogCount: 10, TranscriptCount: 20, RefreshedAt: pgtype.Timestamptz{Time: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), Valid: true}},
		{FileCount: 99, TranscriptCount: 99},
	}
	var files, transcripts int64
	ready := 0
	for _, row := range rows {
		if row == nil || !row.RefreshedAt.Valid {
			continue
		}
		ready++
		files += row.FileCount
		transcripts += row.TranscriptCount
	}
	if ready != 1 || files != 31 || transcripts != 20 {
		t.Fatalf("ready %d files %d transcripts %d", ready, files, transcripts)
	}
	label, detail, _ := scopeCoverage(files, 10, transcripts)
	if label != "49%" || detail != "20 of 41" {
		t.Fatalf("%s %s", label, detail)
	}
}

func TestAnalyzerPageHidesUncountedZeros(t *testing.T) {
	html := renderInvestigate(t, templates.AnalyzerPage(templates.AnalyzerPageData{
		Username:    "tester",
		Uploader:    "Kino Casino Clips",
		ReportTitle: "October 2026 monthly report",
		ScopeLabel:  "Scope: channel Kino Casino Clips",
		CountState:  "never",
		CountLine:   "Not counted yet. Zero is not a result until a count finishes.",
		ShowCounts:  false,
	}))
	if strings.Contains(html, "Counts are updating") {
		t.Fatal("silent updating state")
	}
	if !strings.Contains(html, "Not counted yet") || !strings.Contains(html, "October 2026 monthly report") {
		t.Fatal("missing status")
	}
	if strings.Contains(html, "mean of stored transcript coverage") {
		t.Fatal("old coverage copy")
	}
}

func TestUploadsSeriesRendersCountsAndCollapsesWhenEmpty(t *testing.T) {
	filled := renderInvestigate(t, templates.AnalyzerPage(templates.AnalyzerPageData{
		Username:   "tester",
		Uploader:   "The Quartering",
		ShowCounts: true,
		Uploads:    []templates.AnalyzerMonth{{Label: "2026-09", Count: 3}},
		UploadMax:  3,
	}))
	if !strings.Contains(filled, "2026-09") || !strings.Contains(filled, "3 uploads") {
		t.Fatal("upload series omitted the count")
	}
	if strings.Contains(filled, "p-6 text-center") {
		t.Fatal("empty chart box")
	}
	empty := renderInvestigate(t, templates.AnalyzerPage(templates.AnalyzerPageData{
		Username:   "tester",
		Uploader:   "Kino Casino Clips",
		ShowCounts: true,
	}))
	if !strings.Contains(empty, "Uploads · no months stored yet") {
		t.Fatal(empty)
	}
	if strings.Contains(empty, "p-6 text-center") {
		t.Fatal("blank uploads box")
	}
}

func TestAnalyzerSearchTitleIsEscapedOnce(t *testing.T) {
	html := renderInvestigate(t, templates.AnalyzerSearchContent(templates.AnalyzerSearchView{
		Name:    "quartering",
		Matched: 1,
		Layers:  []templates.AnalyzerSearchLayer{{Query: "sequels"}},
		Hits: []templates.AnalyzerSearchHit{{
			Title: "Superchats &amp; Sequels", Format: "video", Media: "file", VideoID: "vid-1",
		}},
	}))
	if strings.Contains(html, "&amp;amp;") {
		t.Fatal("title was escaped twice")
	}
	if !strings.Contains(html, "Superchats &amp; Sequels") {
		t.Fatal(html)
	}
}

func TestPartialMonthNote(t *testing.T) {
	note := partialMonthNote(time.Date(2026, 10, 13, 18, 0, 0, 0, time.UTC))
	if note != "October 2026 is still in progress (13 of 31 days). That month is not like-for-like." {
		t.Fatal(note)
	}
	if partialMonthNote(time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)) != "" {
		t.Fatal("complete month")
	}
}
