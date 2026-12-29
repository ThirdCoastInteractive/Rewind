package templates

import (
	"html"
	"net/url"
	"strconv"
	"strings"

	"github.com/dustin/go-humanize"
	"thirdcoast.systems/rewind/internal/wiki"
)

// WikiNav is the shared tab row under the site nav.
// PersonColors maps tree/slug to a stored people.color swatch.
type WikiNav struct {
	Active       string
	Q            string
	Counts       map[string]int
	PersonColors map[string]string
}

// WikiHomeTile is one tree on the wiki home.
type WikiHomeTile struct {
	Tree   string
	Label  string
	Count  int
	Blurb  string
	Detail string
	Href   string
}

// WikiHomeView is the wiki landing page.
type WikiHomeView struct {
	Nav        WikiNav
	Total      int
	Coverage   int
	TopicCount int
	Tiles      []WikiHomeTile
	Recent     []wiki.Page
	Covered    []wiki.Page
	MaxWindows int
	Roots      []wiki.RootCount
	StubCount  int
	ThinCount  int
	Weak       []wiki.Page
	WeakTotal  int
	Hits       []wiki.SearchHit
	Q          string
}

// WikiJump is one sticky jump-bar target.
type WikiJump struct {
	Label   string
	Count   int
	Anchor  string
	Enabled bool
}

// WikiTopicGroup is one coverage bucket or letter.
type WikiTopicGroup struct {
	Label  string
	Anchor string
	Count  int
	Pages  []wiki.Page
}

// WikiTopicIndexView is the chip index at /wiki/topic.
type WikiTopicIndexView struct {
	Nav         WikiNav
	Q           string
	Sort        string
	View        string
	Stubs       bool
	Weak        bool
	Admin       bool
	Shown       int
	Real        int
	StubCount   int
	MaxWindows  int
	NextCursor  int
	Top         []wiki.Page
	Jumps       []WikiJump
	Groups      []WikiTopicGroup
	Examples    []string
	URLCovered  string
	URLRecent   string
	URLAz       string
	URLChips    string
	URLCards    string
	URLStubsOn  string
	URLStubsOff string
	URLMore     string
	Statuses    []string
}

// WikiMomentRow is one playable topic moment.
type WikiMomentRow struct {
	Title   string
	Meta    string
	Dur     string
	Poster  string
	WebPath string
}

// WikiMomentGroup is one channel or one day of moments.
type WikiMomentGroup struct {
	Uploader   string
	Initials   string
	Count      int
	VideoTitle string
	Weak       bool
	Flag       string
	Moments    []WikiMomentRow
}

// WikiWeakBanner is the amber Move/Keep prompt.
type WikiWeakBanner struct {
	Show      bool
	Text      string
	ToSlug    string
	ToLabel   string
	WindowIDs []string
	Slug      string
}

// WikiTopicPageView is one topic.
type WikiTopicPageView struct {
	Nav        WikiNav
	Page       wiki.Page
	When       string
	Author     string
	Runtime    string
	Related    []WikiRelatedTopic
	Groups     []WikiMomentGroup
	Banner     WikiWeakBanner
	Showing    string
	HiddenWeak int
	StrongOnly bool
	Group      string
	URLChannel string
	URLDate    string
	URLStrong  string
	URLAll     string
	Cross      []WikiCrossClip
	BodyHTML   string
}

// WikiGuideSibling is one page in the clipping or creator tree.
type WikiGuideSibling struct {
	Title   string
	Href    string
	Tree    string
	Slug    string
	Current bool
}

// WikiGuideView is the three-column clipping or creator page.
type WikiGuideView struct {
	Nav       WikiNav
	Page      wiki.Page
	When      string
	Author    string
	Kicker    string
	HTML      string
	TOC       []wiki.Heading
	Siblings  []WikiGuideSibling
	RootLabel string
	Links     []wiki.Link
}

// WikiBulkConfirmView is the dry-run page. Confirming posts the same filter again.
type WikiBulkConfirmView struct {
	Nav         WikiNav
	Action      string
	Count       int
	Sample      []string
	Tree        string
	Slugs       []string
	Status      []string
	Q           string
	Prefix      string
	Author      string
	Weak        bool
	MinWindows  int
	MinChannels int
}

// WikiPlain unescapes titles that were stored with HTML entities.
func WikiPlain(s string) string {
	return html.UnescapeString(strings.TrimSpace(s))
}

// WikiCountNoun is "1 moment" or "4 moments".
func WikiCountNoun(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// WikiChipClass dims stubs.
func WikiChipClass(status string) string {
	if status == wiki.StatusStub {
		return "wiki-chip wiki-chip-dim"
	}
	return "wiki-chip"
}

// WikiBarStyle is the coverage bar width relative to the fullest topic.
func WikiBarStyle(n, max int) string {
	if max <= 0 || n <= 0 {
		return "width:0"
	}
	pct := n * 100 / max
	if pct < 4 {
		pct = 4
	}
	if pct > 100 {
		pct = 100
	}
	return "width:" + strconv.Itoa(pct) + "%"
}

// WikiStubFlag marks a checkbox that "select stubs" should toggle.
func WikiStubFlag(status string) string {
	if status == wiki.StatusStub {
		return "1"
	}
	return "0"
}

// WikiTabClass marks the open tree.
func WikiTabClass(active, name string) string {
	if active == name {
		return "wiki-tab is-on"
	}
	return "wiki-tab"
}

// WikiLinkLabel drops the tree prefix from a wikilink chip.
func WikiLinkLabel(l wiki.Link) string {
	label := strings.TrimSpace(l.Label)
	if label == "" {
		label = l.Slug
	}
	if i := strings.LastIndex(label, "/"); i >= 0 {
		label = label[i+1:]
	}
	label = strings.ReplaceAll(label, "-", " ")
	if label == "" {
		return l.Slug
	}
	return label
}

// WikiChipTip is the hover line: top channel and sample titles.
func WikiChipTip(p wiki.Page) string {
	parts := make([]string, 0, 4)
	if p.TopChannel != "" {
		parts = append(parts, p.TopChannel)
	}
	for _, s := range p.SampleTitles {
		if t := WikiPlain(s); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " · ")
}

// WikiSegClass marks the active sort, view, or grouping control.
func WikiSegClass(current, name string) string {
	if current == name || (name == "windows" && (current == "" || current == "windows")) || (name == "chips" && (current == "" || current == "chips")) {
		return "is-on"
	}
	return ""
}

// WikiTOCClass indents h3 entries.
func WikiTOCClass(level int) string {
	if level >= 3 {
		return "is-h3"
	}
	return ""
}

// WikiTreeTagClass colors a tree chip on rich rows.
func WikiTreeTagClass(tree string) string {
	switch tree {
	case wiki.TreeClipping, wiki.TreeCreator, wiki.TreeTopic, wiki.TreeChannel:
		return "wiki-tag wiki-tag-" + tree
	default:
		return "wiki-tag"
	}
}

// WikiMomentClass flags a weak channel group.
func WikiMomentClass(weak bool) string {
	if weak {
		return "wiki-moment-group is-weak"
	}
	return "wiki-moment-group"
}

// WikiFilterPlaceholder is the topic-index search hint.
func WikiFilterPlaceholder(n int) string {
	if n < 0 {
		n = 0
	}
	return "Filter " + humanize.Comma(int64(n)) + " topics"
}

// WikiBucketLabel spells coverage groups the way the jump bar reads them.
func WikiBucketLabel(label string) string {
	label = strings.TrimSpace(label)
	if label == "" || label == "#" || strings.Contains(strings.ToLower(label), "moment") || strings.Contains(strings.ToLower(label), "updated") {
		return label
	}
	if len([]rune(label)) == 1 {
		return label
	}
	for _, r := range label {
		if r >= '0' && r <= '9' {
			return label + " moments"
		}
	}
	return label
}

// WikiTopicQuery builds a topic-index URL.
func WikiTopicQuery(q, sort, view string, stubs, weak bool, status []string, cursor int) string {
	v := url.Values{}
	if strings.TrimSpace(q) != "" {
		v.Set("q", strings.TrimSpace(q))
	}
	switch sort {
	case "recent", "az", "updated":
		v.Set("sort", sort)
	}
	if view == "cards" {
		v.Set("view", "cards")
	}
	if stubs {
		v.Set("stubs", "1")
	}
	if weak {
		v.Set("weak", "1")
	}
	for _, st := range status {
		if st != "" {
			v.Add("status", st)
		}
	}
	if cursor > 0 {
		v.Set("cursor", strconv.Itoa(cursor))
	}
	if enc := v.Encode(); enc != "" {
		return "/wiki/topic?" + enc
	}
	return "/wiki/topic"
}
