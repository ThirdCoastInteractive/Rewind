package wiki

import "testing"

func TestSpecialCatalog(t *testing.T) {
	spec := []struct {
		name, title, group string
		kind               SpecialKind
	}{
		{"empty", "Empty pages", GroupMaintenance, KindReport},
		{"short", "Short pages", GroupMaintenance, KindReport},
		{"long", "Long pages", GroupMaintenance, KindReport},
		{"dead-end", "Dead-end pages", GroupMaintenance, KindReport},
		{"orphaned", "Orphaned pages", GroupMaintenance, KindReport},
		{"wanted", "Wanted pages", GroupMaintenance, KindReport},
		{"fewest-revisions", "Fewest revisions", GroupMaintenance, KindReport},
		{"stale", "Stale pages", GroupMaintenance, KindReport},
		{"no-topic-link", "Pages without a topic link", GroupMaintenance, KindReport},
		{"all-pages", "All pages", GroupLists, KindReport},
		{"prefix", "All pages with prefix", GroupLists, KindLookup},
		{"most-linked", "Most linked pages", GroupLists, KindReport},
		{"new-pages", "New pages", GroupLists, KindReport},
		{"recent-changes", "Recent changes", GroupRecent, KindReport},
		{"contributions", "User contributions", GroupRecent, KindLookup},
		{"random", "Random page", GroupTools, KindRandom},
		{"what-links-here", "What links here", GroupTools, KindLookup},
		{"statistics", "Statistics", GroupData, KindStats},
	}
	if len(SpecialPages) != len(spec) {
		t.Fatalf("catalog=%d spec=%d", len(SpecialPages), len(spec))
	}
	seen := map[string]bool{}
	for i, want := range spec {
		got := SpecialPages[i]
		if seen[got.Name] {
			t.Fatalf("duplicate name %q", got.Name)
		}
		seen[got.Name] = true
		if got.Name != want.name || got.Title != want.title || got.Group != want.group || got.Kind != want.kind {
			t.Fatalf("page %d = %+v want %+v", i, got, want)
		}
		if got.Blurb == "" {
			t.Fatalf("%s missing blurb", got.Name)
		}
		switch got.Kind {
		case KindReport, KindStats, KindRandom, KindLookup:
		default:
			t.Fatalf("%s kind %q", got.Name, got.Kind)
		}
	}

	groups := map[string]bool{}
	for _, p := range SpecialPages {
		groups[p.Group] = true
	}
	if len(groups) != len(SpecialGroupOrder) {
		t.Fatalf("groups=%v", groups)
	}
	wantGroups := []string{
		"Maintenance reports",
		"Lists of pages",
		"Recent changes and logs",
		"Page tools",
		"Data and tools",
	}
	if len(SpecialGroupOrder) != len(wantGroups) {
		t.Fatalf("group order %#v", SpecialGroupOrder)
	}
	for i, g := range wantGroups {
		if SpecialGroupOrder[i] != g || !groups[g] {
			t.Fatalf("group %d = %q", i, SpecialGroupOrder[i])
		}
	}

	wanted, ok := SpecialByName("wanted")
	if !ok || wanted.Name != "wanted" || wanted.Title != "Wanted pages" {
		t.Fatalf("wanted lookup: %+v ok=%v", wanted, ok)
	}
	if _, ok := SpecialByName("want"); ok {
		t.Fatal("typo want should not resolve")
	}
	if _, ok := SpecialByName("Wanted"); ok {
		t.Fatal("lookup is case-sensitive")
	}
	if _, ok := SpecialByName(""); ok {
		t.Fatal("empty name should not resolve")
	}

	if SpecialLimit("all-pages") != SpecialPageSize || SpecialLimit("wanted") != SpecialListCap {
		t.Fatalf("limits all=%d other=%d", SpecialLimit("all-pages"), SpecialLimit("wanted"))
	}

	for _, p := range SpecialPages {
		_, isQuery := specialRunners[p.Name]
		switch p.Kind {
		case KindStats, KindRandom:
			if isQuery {
				t.Fatalf("%s should not be a table query", p.Name)
			}
		default:
			if !isQuery {
				t.Fatalf("no query for %s", p.Name)
			}
		}
	}
}

func TestSpecialDirectory(t *testing.T) {
	all := SpecialDirectory("")
	if len(all) != 5 {
		t.Fatalf("groups=%d", len(all))
	}
	n := 0
	for i, sec := range all {
		if sec.Group != SpecialGroupOrder[i] {
			t.Fatalf("section %d = %q", i, sec.Group)
		}
		n += len(sec.Pages)
	}
	if n != len(SpecialPages) {
		t.Fatalf("directory pages=%d", n)
	}
	if got := SpecialDirectory("   "); len(got) != 5 {
		t.Fatalf("blank query groups=%d", len(got))
	}

	found := SpecialDirectory("WANTED")
	if len(found) != 1 || len(found[0].Pages) != 1 || found[0].Pages[0].Name != "wanted" {
		t.Fatalf("wanted filter: %+v", found)
	}
	wikilinks := SpecialDirectory("wikilinks")
	if len(wikilinks) != 1 || len(wikilinks[0].Pages) != 1 || wikilinks[0].Pages[0].Name != "dead-end" {
		t.Fatalf("blurb filter: %+v", wikilinks)
	}
	if len(SpecialDirectory("no-such-report")) != 0 {
		t.Fatal("expected no matches")
	}
}

func TestSpecialCursor(t *testing.T) {
	tree, slug, ok := SplitPageCursor("clipping/ben-avery/2026-09-03")
	if !ok || tree != TreeClipping || slug != "ben-avery/2026-09-03" {
		t.Fatalf("cursor=%q %q ok=%v", tree, slug, ok)
	}
	for _, bad := range []string{"", "topic", "/slug", "lore/page", "topic/"} {
		if _, _, ok := SplitPageCursor(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	if cleanTree(" Creator ") != TreeCreator || cleanTree("lore") != "" {
		t.Fatal("cleanTree")
	}
}

func TestSpecialLikePrefix(t *testing.T) {
	if got := LikePrefixPattern(` 100%_a\b `); got != `100\%\_a\\b%` {
		t.Fatalf("pattern=%q", got)
	}
	if LikePrefixPattern("   ") != "" {
		t.Fatal("empty prefix")
	}
	if got := LikePrefixPattern("Ben-Avery/"); got != "ben-avery/%" {
		t.Fatalf("lower=%q", got)
	}
}
