package topics

import (
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/wiki"
)

func TestNewLabelUnderThresholdIndexesWithoutPage(t *testing.T) {
	idx := NewIndex(DefaultThreshold())
	later := time.Date(2026, 4, 5, 15, 0, 0, 0, time.UTC)
	early := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)

	got := idx.See(Sighting{
		Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver,
		Channel: "alpha", MomentAt: later,
	})
	if got.PageCreated || idx.PageCount() != 0 {
		t.Fatalf("new label created a page: %+v pages=%d", got, idx.PageCount())
	}
	tag, ok := idx.LookupTag("bruce-willis")
	if !ok || tag.MomentCount != 1 || tag.ChannelCount != 1 {
		t.Fatalf("index after first sighting: ok=%v tag=%+v", ok, tag)
	}
	if !tag.LastMomentAt.Equal(later) {
		t.Fatalf("last moment = %s", tag.LastMomentAt)
	}

	got = idx.See(Sighting{
		Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver,
		Channel: "alpha", MomentAt: early,
	})
	if got.PageCreated || idx.PageCount() != 0 {
		t.Fatalf("second sighting created a page: %+v pages=%d", got, idx.PageCount())
	}
	tag, ok = idx.LookupTag("bruce-willis")
	if !ok || tag.MomentCount != 2 || tag.ChannelCount != 1 {
		t.Fatalf("index after second sighting: ok=%v tag=%+v", ok, tag)
	}
	if !tag.LastMomentAt.Equal(later) {
		t.Fatalf("older sighting moved last moment to %s", tag.LastMomentAt)
	}
}

func TestSecondChannelStaysUnpagedUntilBothThresholds(t *testing.T) {
	t.Run("one channel", func(t *testing.T) {
		idx := NewIndex(DefaultThreshold())
		for i := 0; i < 8; i++ {
			got := idx.See(Sighting{Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: "alpha"})
			if got.PageCreated || idx.PageCount() != 0 {
				t.Fatalf("sighting %d on one channel created a page", i+1)
			}
		}
		tag, ok := idx.LookupTag("bruce-willis")
		if !ok || tag.MomentCount != 8 || tag.ChannelCount != 1 {
			t.Fatalf("one channel tag: ok=%v %+v", ok, tag)
		}
	})

	t.Run("second channel", func(t *testing.T) {
		idx := NewIndex(DefaultThreshold())
		first := idx.See(Sighting{Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: "alpha"})
		second := idx.See(Sighting{Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: "beta"})
		if first.PageCreated || second.PageCreated || idx.PageCount() != 0 {
			t.Fatalf("second channel opened a page: pages=%d", idx.PageCount())
		}
		tag, ok := idx.LookupTag("bruce-willis")
		if !ok || tag.MomentCount != 2 || tag.ChannelCount != 2 {
			t.Fatalf("two channels still under the moment count: ok=%v %+v", ok, tag)
		}
		var created int
		for i := 0; i < 6; i++ {
			got := idx.See(Sighting{Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: "beta"})
			if got.PageCreated {
				created++
			}
		}
		if created != 1 || idx.PageCount() != 1 {
			t.Fatalf("page opens once when both parts are met: created=%d pages=%d", created, idx.PageCount())
		}
		tag, _ = idx.LookupTag("bruce-willis")
		if tag.MomentCount != 8 || tag.ChannelCount != 2 {
			t.Fatalf("threshold tag: %+v", tag)
		}
		got := idx.See(Sighting{Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: "beta"})
		if got.PageCreated || idx.PageCount() != 1 {
			t.Fatalf("later sighting opened another page: pages=%d", idx.PageCount())
		}
	})
}

func TestArchivedSlugStaysArchivedAndStillCounts(t *testing.T) {
	idx := NewIndex(DefaultThreshold())
	idx.Archive("bruce-willis", "Bruce Willis", []string{"bruce", "walter-bruce-willis"})
	if !idx.Skips("bruce-willis") || !idx.Skips("bruce") {
		t.Fatal("archived slug and its alias should be skipped by the generator")
	}
	page, ok := idx.LookupPage("bruce-willis")
	if !ok || page.Status != wiki.StatusArchived {
		t.Fatalf("archived page: ok=%v %+v", ok, page)
	}

	for i := 0; i < 9; i++ {
		channel := "alpha"
		if i%2 == 1 {
			channel = "beta"
		}
		got := idx.See(Sighting{Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: channel})
		if got.PageCreated {
			t.Fatalf("sighting %d reopened an archived slug", i+1)
		}
		page, _ = idx.LookupPage("bruce-willis")
		if page.Status != wiki.StatusArchived {
			t.Fatalf("status became %q", page.Status)
		}
	}
	tag, ok := idx.LookupTag("bruce-willis")
	if !ok || tag.MomentCount != 9 || tag.ChannelCount != 2 {
		t.Fatalf("archived tag was not counted: ok=%v %+v", ok, tag)
	}
	if idx.PageCount() != 1 {
		t.Fatalf("pages=%d, want the archived page only", idx.PageCount())
	}

	before := tag.MomentCount
	got := idx.See(Sighting{Slug: "bruce", Title: "Bruce", Origin: OriginResolver, Channel: "gamma"})
	if got.PageCreated || got.Slug != "bruce-willis" || !got.Tombstoned {
		t.Fatalf("alias sighting: %+v", got)
	}
	tag, _ = idx.LookupTag("bruce")
	if tag.Slug != "bruce-willis" || tag.MomentCount != before+1 {
		t.Fatalf("alias did not count on the tombstoned tag: %+v", tag)
	}
	if idx.PageCount() != 1 {
		t.Fatalf("alias opened a page: pages=%d", idx.PageCount())
	}
	page, _ = idx.LookupPage("bruce")
	if page.Status != wiki.StatusArchived || page.Slug != "bruce-willis" {
		t.Fatalf("alias page: %+v", page)
	}

	if got := idx.EnsureWritten("bruce-willis", "Bruce Willis"); got.PageCreated || got.PageStatus != wiki.StatusArchived {
		t.Fatalf("hand-written ensure revived an archived slug: %+v", got)
	}
	if idx.PageCount() != 1 {
		t.Fatalf("pages=%d after hand-written ensure", idx.PageCount())
	}
}

func TestArchivedPageWithoutPriorTombstoneStaysArchived(t *testing.T) {
	idx := NewIndex(DefaultThreshold())
	idx.init()
	idx.pages["bruce-willis"] = &pageRec{
		Slug: "bruce-willis", Title: "Bruce Willis",
		Status: wiki.StatusArchived, Origin: OriginSystem,
	}
	if idx.Skips("bruce-willis") {
		t.Fatal("fixture starts archived without a tombstone")
	}
	got := idx.See(Sighting{
		Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: "alpha",
	})
	if got.PageCreated || !got.Tombstoned {
		t.Fatalf("archived page without a tombstone: %+v", got)
	}
	if !idx.Skips("bruce-willis") {
		t.Fatal("decide should tombstone an already archived page")
	}
	page, ok := idx.LookupPage("bruce-willis")
	if !ok || page.Status != wiki.StatusArchived {
		t.Fatalf("page: ok=%v %+v", ok, page)
	}
	for i := 0; i < 10; i++ {
		channel := "alpha"
		if i%2 == 1 {
			channel = "beta"
		}
		got = idx.See(Sighting{
			Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: channel,
		})
		if got.PageCreated {
			t.Fatalf("sighting %d recreated an archived page", i+1)
		}
	}
	tag, ok := idx.LookupTag("bruce-willis")
	if !ok || tag.MomentCount != 11 || tag.ChannelCount != 2 {
		t.Fatalf("archived tag was not counted: ok=%v %+v", ok, tag)
	}
	written := idx.EnsureWritten("bruce-willis", "Bruce Willis")
	if written.PageCreated || written.PageStatus != wiki.StatusArchived || idx.PageCount() != 1 {
		t.Fatalf("ensure recreated archived page: %+v pages=%d", written, idx.PageCount())
	}
}

func TestHandWrittenEnsureCreatesPageUnderThreshold(t *testing.T) {
	idx := NewIndex(DefaultThreshold())
	got := idx.See(Sighting{Slug: "bruce-willis", Title: "Bruce Willis", Origin: OriginResolver, Channel: "alpha"})
	if got.PageCreated || idx.PageCount() != 0 {
		t.Fatal("resolver sighting opened a page")
	}
	got = idx.EnsureWritten("bruce-willis", "Bruce Willis")
	if !got.PageCreated || idx.PageCount() != 1 {
		t.Fatalf("hand-written ensure: %+v pages=%d", got, idx.PageCount())
	}
	if got.PageStatus == wiki.StatusArchived || got.PageStatus == "" {
		t.Fatalf("page status %q", got.PageStatus)
	}
	tag, ok := idx.LookupTag("bruce-willis")
	if !ok || tag.MomentCount != 1 {
		t.Fatalf("hand-written ensure counted a moment: ok=%v %+v", ok, tag)
	}
	again := idx.EnsureWritten("bruce-willis", "Bruce Willis")
	if again.PageCreated || idx.PageCount() != 1 {
		t.Fatalf("second ensure opened another page: %+v pages=%d", again, idx.PageCount())
	}
}

func TestThresholdDefaultsAndOverride(t *testing.T) {
	got := DefaultThreshold()
	if got.Moments != 8 || got.Channels != 2 {
		t.Fatalf("defaults = %+v", got)
	}
	s := New(nil)
	s.SetThreshold(Threshold{Moments: 4, Channels: 3})
	if th := s.Threshold(); th.Moments != 4 || th.Channels != 3 {
		t.Fatalf("store threshold = %+v", th)
	}
	idx := NewIndex(Threshold{Moments: 1, Channels: 1})
	seen := idx.See(Sighting{Slug: "solo", Title: "Solo", Origin: OriginResolver, Channel: "alpha"})
	if !seen.PageCreated || idx.PageCount() != 1 {
		t.Fatalf("custom threshold did not open a page: %+v pages=%d", seen, idx.PageCount())
	}
}
