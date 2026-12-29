package wiki

import "strings"

const (
	SpecialListCap  = 200
	SpecialPageSize = 100
)

const (
	GroupMaintenance = "Maintenance reports"
	GroupLists       = "Lists of pages"
	GroupRecent      = "Recent changes and logs"
	GroupTools       = "Page tools"
	GroupData        = "Data and tools"
)

// SpecialGroupOrder is the directory order.
var SpecialGroupOrder = []string{
	GroupMaintenance,
	GroupLists,
	GroupRecent,
	GroupTools,
	GroupData,
}

// SpecialKind is how a special page is rendered.
type SpecialKind string

const (
	KindReport SpecialKind = "report"
	KindStats  SpecialKind = "stats"
	KindRandom SpecialKind = "random"
	KindLookup SpecialKind = "lookup"
)

// SpecialForm is the filter form a report shows. Empty means no form.
type SpecialForm string

const (
	FormNone   SpecialForm = ""
	FormTree   SpecialForm = "tree"
	FormPrefix SpecialForm = "prefix"
	FormActor  SpecialForm = "actor"
	FormTarget SpecialForm = "target"
)

// SpecialPage is one entry in the special-pages directory.
type SpecialPage struct {
	Name        string
	Title       string
	Group       string
	Blurb       string
	Kind        SpecialKind
	Form        SpecialForm
	MetricLabel string
	DetailLabel string
}

// SpecialPages is the catalog, in directory order.
var SpecialPages = []SpecialPage{
	{Name: "empty", Title: "Empty pages", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Updated",
		Blurb: "Pages whose trimmed body is empty."},
	{Name: "short", Title: "Short pages", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Characters",
		Blurb: "Non-empty pages under 400 characters, shortest first."},
	{Name: "long", Title: "Long pages", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Characters",
		Blurb: "Pages ordered by the longest body."},
	{Name: "dead-end", Title: "Dead-end pages", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Updated",
		Blurb: "Pages with no outgoing wikilinks."},
	{Name: "orphaned", Title: "Orphaned pages", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Updated",
		Blurb: "Pages with no incoming link from another page."},
	{Name: "wanted", Title: "Wanted pages", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Links",
		Blurb: "Linked targets that have no page yet, most linked first."},
	{Name: "fewest-revisions", Title: "Fewest revisions", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Revisions", DetailLabel: "Updated",
		Blurb: "Pages ordered by the smallest revision number."},
	{Name: "stale", Title: "Stale pages", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Updated", DetailLabel: "Revision",
		Blurb: "Pages that have gone the longest without an update."},
	{Name: "no-topic-link", Title: "Pages without a topic link", Group: GroupMaintenance, Kind: KindReport, MetricLabel: "Updated",
		Blurb: "Pages outside the topic tree with no outgoing topic link."},

	{Name: "all-pages", Title: "All pages", Group: GroupLists, Kind: KindReport, Form: FormTree, MetricLabel: "Revision", DetailLabel: "Updated",
		Blurb: "Every page, ordered by tree and slug."},
	{Name: "prefix", Title: "All pages with prefix", Group: GroupLists, Kind: KindLookup, Form: FormPrefix, MetricLabel: "Revision", DetailLabel: "Updated",
		Blurb: "Pages whose slug starts with a prefix."},
	{Name: "most-linked", Title: "Most linked pages", Group: GroupLists, Kind: KindReport, MetricLabel: "Incoming", DetailLabel: "Updated",
		Blurb: "Pages with the most incoming links from other pages."},
	{Name: "new-pages", Title: "New pages", Group: GroupLists, Kind: KindReport, MetricLabel: "Created", DetailLabel: "Revision",
		Blurb: "Pages ordered by when they were created."},

	{Name: "recent-changes", Title: "Recent changes", Group: GroupRecent, Kind: KindReport, MetricLabel: "When", DetailLabel: "Change",
		Blurb: "The latest revisions across the vault."},
	{Name: "contributions", Title: "User contributions", Group: GroupRecent, Kind: KindLookup, Form: FormActor, MetricLabel: "When", DetailLabel: "Change",
		Blurb: "Revisions filtered by actor id. An empty filter lists recent revisions."},

	{Name: "random", Title: "Random page", Group: GroupTools, Kind: KindRandom,
		Blurb: "Open a random existing page."},
	{Name: "what-links-here", Title: "What links here", Group: GroupTools, Kind: KindLookup, Form: FormTarget, MetricLabel: "Revision", DetailLabel: "Updated",
		Blurb: "Pages that link to a target, including targets that have no page yet."},

	{Name: "statistics", Title: "Statistics", Group: GroupData, Kind: KindStats,
		Blurb: "Counts of pages, links, and revisions."},
}

// SpecialSection is one directory group after filtering.
type SpecialSection struct {
	Group string
	Pages []SpecialPage
}

// SpecialByName returns the catalog entry. Unknown names are not found.
func SpecialByName(name string) (SpecialPage, bool) {
	for _, p := range SpecialPages {
		if p.Name == name {
			return p, true
		}
	}
	return SpecialPage{}, false
}

// SpecialURL is the path for a special page. An empty name is the directory.
func SpecialURL(name string) string {
	if name == "" {
		return "/wiki/special"
	}
	return "/wiki/special/" + name
}

// SpecialLimit is the row cap. All pages is paged; every other list is capped.
func SpecialLimit(name string) int {
	if name == "all-pages" {
		return SpecialPageSize
	}
	return SpecialListCap
}

// SpecialDirectory filters the catalog by title and blurb. An empty query returns every group.
func SpecialDirectory(q string) []SpecialSection {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]SpecialSection, 0, len(SpecialGroupOrder))
	for _, g := range SpecialGroupOrder {
		sec := SpecialSection{Group: g}
		for _, p := range SpecialPages {
			if p.Group != g {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(p.Title), q) && !strings.Contains(strings.ToLower(p.Blurb), q) {
				continue
			}
			sec.Pages = append(sec.Pages, p)
		}
		if len(sec.Pages) > 0 {
			out = append(out, sec)
		}
	}
	return out
}

// SplitPageCursor parses a keyset cursor of tree + "/" + slug. Slugs may contain slashes.
func SplitPageCursor(from string) (tree, slug string, ok bool) {
	from = strings.TrimSpace(from)
	i := strings.Index(from, "/")
	if i <= 0 || i >= len(from)-1 {
		return "", "", false
	}
	tree, slug = from[:i], from[i+1:]
	if !ValidTree(tree) || strings.TrimSpace(slug) == "" {
		return "", "", false
	}
	return tree, slug, true
}

// LikePrefixPattern escapes LIKE wildcards and matches slug prefix. Empty input returns empty.
func LikePrefixPattern(prefix string) string {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if prefix == "" {
		return ""
	}
	return escapeLike(prefix) + "%"
}

func escapeLike(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func cleanTree(tree string) string {
	tree = strings.ToLower(strings.TrimSpace(tree))
	if ValidTree(tree) {
		return tree
	}
	return ""
}
