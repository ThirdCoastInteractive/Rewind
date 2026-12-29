package creators

import "testing"

func TestListCreatorNameFilter(t *testing.T) {
	entries := []Entry{{Name: "Louis Rossmann"}, {Name: "Kino Casino"}}
	got := filterEntriesByName(entries, "Rossmann")
	if len(got) != 1 || got[0].Name != "Louis Rossmann" {
		t.Fatalf("filter Rossmann = %#v", got)
	}
	got = filterEntriesByName(entries, "rossmann")
	if len(got) != 1 || got[0].Name != "Louis Rossmann" {
		t.Fatalf("filter rossmann = %#v", got)
	}
}

func TestListCreatorPageSkipsFirst(t *testing.T) {
	entries := []Entry{{Name: "Alpha"}, {Name: "Bravo"}, {Name: "Charlie"}}
	got, total, page, pages := pageEntries(entries, 2, 1)
	if total != 3 || page != 2 || pages != 3 || len(got) != 1 || got[0].Name != "Bravo" {
		t.Fatalf("page 2 = %#v total=%d page=%d pages=%d", got, total, page, pages)
	}
}

func TestListCreatorPageSizeZeroKeepsFifty(t *testing.T) {
	entries := make([]Entry, 51)
	for i := range entries {
		entries[i].Name = "creator"
	}
	entries[50].Name = "last"
	got, total, page, pages := pageEntries(entries, 1, 0)
	if total != 51 || page != 1 || pages != 2 || len(got) != 50 || got[0].Name != "creator" {
		t.Fatalf("default page = %d entries total=%d page=%d pages=%d first=%q", len(got), total, page, pages, got[0].Name)
	}
	clamped, _, _, clampedPages := pageEntries(entries, 1, 100)
	if len(clamped) != 50 || clampedPages != 2 {
		t.Fatalf("clamped page = %d entries pages=%d", len(clamped), clampedPages)
	}
}
