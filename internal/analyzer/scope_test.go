package analyzer

import (
	"testing"
	"time"
)

func TestCoverageUsesOneSnapshot(t *testing.T) {
	when := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	archived := Counts([]ScopeRow{{
		FileCount:       3,
		TranscriptCount: 3,
		Refreshed:       true,
		RefreshedAt:     when,
	}}, ScopeOptions{})
	cov := archived.Coverage()
	if cov.Numerator != archived.VideosWithTranscript || cov.Denominator != archived.Files {
		t.Fatalf("coverage left the snapshot: %+v from %+v", cov, archived)
	}
	if cov.Label != "100%" || cov.Detail != "3 of 3" || cov.Note != "of archived videos; catalog has not been indexed" {
		t.Fatalf("%+v", cov)
	}
	if !archived.CatalogNeverIndexed {
		t.Fatal("catalog looked indexed")
	}

	indexed := Counts([]ScopeRow{{
		FileCount:       2,
		CatalogCount:    8,
		TranscriptCount: 5,
		ChatCount:       1,
		Refreshed:       true,
		RefreshedAt:     when,
	}}, ScopeOptions{FeedsKnown: true, FeedsIndexed: 2, FeedsTotal: 3})
	cov = indexed.Coverage()
	if cov.Numerator != indexed.VideosWithTranscript || cov.Denominator != indexed.VideosInScope {
		t.Fatalf("split snapshot: %+v from %+v", cov, indexed)
	}
	if cov.Label != "50%" || cov.Detail != "5 of 10" || indexed.Files != 2 || indexed.Transcripts != 5 || indexed.Chat != 1 {
		t.Fatalf("%+v %+v", cov, indexed)
	}
	if indexed.CatalogFeedsIndexed != 2 || indexed.CatalogFeedsTotal != 3 || indexed.CatalogNeverIndexed {
		t.Fatalf("feeds %+v", indexed)
	}
}

func TestRecountDoesNotReplaceLastCompleteWithZeros(t *testing.T) {
	when := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	last := Counts([]ScopeRow{{
		FileCount:       31,
		CatalogCount:    10,
		TranscriptCount: 20,
		ChatCount:       4,
		Refreshed:       true,
		RefreshedAt:     when,
		Uploads:         []byte(`{"2026-09":{"video":12,"long_views":100}}`),
	}}, ScopeOptions{Channels: 1})
	if !last.HasComplete || last.Files != 31 || last.Transcripts != 20 || last.Videos != 41 {
		t.Fatalf("last %+v", last)
	}
	started := when.Add(time.Hour)
	working := BeginRecount(last, started, 1)
	if working.Files != 31 || working.Transcripts != 20 || working.Chat != 4 || working.Videos != 41 {
		t.Fatalf("recount wiped counts %+v", working)
	}
	if working.State != CountRecounting || working.ProgressDone != 0 || working.ProgressTotal != 1 || !working.StartedAt.Equal(started) {
		t.Fatalf("job %+v", working)
	}
	if len(working.Months) != 1 || working.Months[0].Uploads != 12 {
		t.Fatalf("series %+v", working.Months)
	}

	// A job that has not finished still has the old row. Zeros on a
	// working snapshot must not become the numbers the page renders.
	zeros := ScopeCounts{State: CountRecounting, ProgressDone: 0, ProgressTotal: 1, StartedAt: started}
	shown := ShowLastComplete(last, zeros)
	if shown.Files != 31 || shown.Transcripts != 20 || shown.State != CountRecounting {
		t.Fatalf("shown %+v", shown)
	}

	dirty := Counts([]ScopeRow{{
		FileCount:    31,
		CatalogCount: 10,
		Refreshed:    true,
		RefreshedAt:  when,
		Dirty:        true,
		DirtyAt:      started,
	}}, ScopeOptions{Channels: 1})
	if dirty.Files != 31 || dirty.State != CountRecounting {
		t.Fatalf("dirty row replaced the snapshot %+v", dirty)
	}
}

func TestCompareDeltaNullWhenPriorWindowHasNoUploads(t *testing.T) {
	if CompareDelta(100, 0, 0) != nil {
		t.Fatal("empty prior window returned a percent")
	}
	if CompareDelta(100, 80, 0) != nil {
		t.Fatal("no uploads returned a percent")
	}
	if CompareDelta(100, 0, 4) != nil {
		t.Fatal("zero views returned a percent")
	}
	got := CompareDelta(50, 100, 4)
	if got == nil || *got != -50 {
		t.Fatalf("%v", got)
	}
}

func TestParseMonthsReturnsCountsAndSkipsOperators(t *testing.T) {
	points := ParseMonths([]byte(`{"2026-01":{"video":0,"livestream":0,"short":0},"2026-02":{"video":4,"long_views":9},"$in":["nope"],"_count_job":{"state":"failed"}}`))
	if len(points) != 2 {
		t.Fatalf("%+v", points)
	}
	if points[0].Month != "2026-01" || points[0].Uploads != 0 {
		t.Fatalf("zero month %+v", points[0])
	}
	if points[1].Month != "2026-02" || points[1].Uploads != 4 || points[1].LongViews != 9 || !points[1].HasViews {
		t.Fatalf("count month %+v", points[1])
	}
}

func TestUncountedRowIsNotAddedAsZero(t *testing.T) {
	snap := Counts([]ScopeRow{
		{FileCount: 31, CatalogCount: 10, TranscriptCount: 20, Refreshed: true, RefreshedAt: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)},
		{FileCount: 99, TranscriptCount: 99},
	}, ScopeOptions{Channels: 2})
	if snap.Files != 31 || snap.Transcripts != 20 || snap.Videos != 41 || snap.State != CountRecounting {
		t.Fatalf("%+v", snap)
	}
	if snap.CompleteChannels != 1 || snap.ProgressDone != 1 || snap.ProgressTotal != 2 {
		t.Fatalf("progress %+v", snap)
	}
}

func TestFailedJobKeepsLastCompleteCounts(t *testing.T) {
	when := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	snap := Counts([]ScopeRow{{
		FileCount:   8,
		Refreshed:   true,
		RefreshedAt: when,
		Dirty:       true,
		DirtyAt:     when.Add(time.Hour),
		Uploads:     []byte(`{"2026-09":{"video":3,"long_views":1},"_count_job":{"state":"failed","reason":"db down","started_at":"2026-10-02T00:00:00Z"}}`),
	}}, ScopeOptions{Channels: 1})
	if snap.State != CountFailed || snap.FailReason != "db down" || snap.Files != 8 {
		t.Fatalf("%+v", snap)
	}
	if len(snap.Months) != 1 || snap.Months[0].Uploads != 3 {
		t.Fatalf("months %+v", snap.Months)
	}
}
