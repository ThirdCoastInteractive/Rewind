package templates

import (
	"bytes"
	"context"
	"golang.org/x/net/html"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
)

func TestNavigationAreas(t *testing.T) {
	if navigationCurrent("/review", "/stitch") || !navigationCurrent("/review", "/review") || !navigationCurrent("/review/queue", "/review") || !navigationCurrent("/review/approved", "/review") || navigationCurrent("/stitch/00000000-0000-0000-0000-000000000001", "/review") || !navigationCurrent("/stitch/00000000-0000-0000-0000-000000000001", "/stitch") {
		t.Fatal("review and the stitch editor do not keep separate current links")
	}
	for path, want := range map[string]string{"/creators/123": "library", "/channels/123": "library", "/channels/analyze": "research", "/channels/analyze/123": "research", "/videos/123/cut": "studio", "/videos/123": "", "/clips": "studio", "/review": "", "/review/queue": "", "/show-notes/123": "studio", "/jobs/123": "activity", "/exports": "activity", "/agents": "activity", "/calendar": "studio", "/timeline": "research", "/admin/processing": "admin", "/admin/youtube": "admin", "/admin/exports": "admin", "/admin/transcription-backfill": "admin", "/settings": "account"} {
		if got := navigationArea(path); got != want {
			t.Errorf("%s area=%s, want %s", path, got, want)
		}
	}
}

func TestSingleNavigationAccessAndInitialSelection(t *testing.T) {
	for _, tc := range []struct {
		access, path, area string
		live               bool
		present, absent    []string
	}{
		{"user", "/jobs", "activity", false, []string{`href="/exports"`, `>Downloads</a>`, `aria-current="page"`}, []string{`href="/admin/processing"`}},
		{"admin", "/admin/processing", "admin", false, []string{`href="/admin/processing"`, `href="/admin/storage"`}, nil},
		{"user", "/videos", "library", true, []string{`>Library</a>`, `href="/wiki"`, `href="/exports"`, `href="/live"`}, []string{`>Creators</a>`, `>Follows</a>`, `>Downloads</a>`, `data-nav-area="research"`}},
		{"user", "/settings", "account", false, []string{`href="/settings"`}, []string{`href="/admin/storage"`}},
		{"unauthenticated", "/videos", "", false, []string{`href="/login"`}, []string{`name="site-navigation"`, `id="site-nav-menu"`}},
	} {
		ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, tc.access)
		ctx = context.WithValue(ctx, ctxkeys.CurrentPath, tc.path)
		ctx = context.WithValue(ctx, ctxkeys.LiveProduct, tc.live)
		var out bytes.Buffer
		if err := Navbar("Test user").Render(ctx, &out); err != nil {
			t.Fatal(err)
		}
		markup := out.String()
		if strings.Count(markup, "<nav ") != 1 {
			t.Errorf("%s must render one navigation bar", tc.path)
		}
		if strings.Contains(markup, `data-area-navigation`) || strings.Contains(markup, `class="area-nav"`) {
			t.Errorf("%s contains stacked area navigation", tc.path)
		}
		if tc.area != "" && !tc.live && !activeNavigationDisclosure(markup, tc.area) {
			t.Errorf("%s missing initial active disclosure %s", tc.path, tc.area)
		}
		if tc.access != "unauthenticated" && !currentPageLink(markup, tc.path) {
			t.Errorf("%s missing current page link", tc.path)
		}
		for _, want := range tc.present {
			if !strings.Contains(markup, want) {
				t.Errorf("%s missing %s", tc.path, want)
			}
		}
		for _, forbidden := range tc.absent {
			if strings.Contains(markup, forbidden) {
				t.Errorf("%s unexpected %s", tc.path, forbidden)
			}
		}
	}
}

func TestPrimaryNavigationGroupsAndUpload(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, "admin")
	ctx = context.WithValue(ctx, ctxkeys.CurrentPath, "/videos")
	var out bytes.Buffer
	if err := Navbar("Test user").Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	markup := out.String()
	for _, label := range []string{"Library", "Projects", "Review", "Channel analyzer", "Downloads", "Processing"} {
		if strings.Count(markup, ">"+label+"</a>") != 1 {
			t.Errorf("expected a single %s destination", label)
		}
	}
	for _, area := range []string{"library", "research", "studio", "activity"} {
		if strings.Count(markup, `data-nav-area="`+area+`"`) != 1 {
			t.Errorf("expected one %s menu", area)
		}
	}
	for _, href := range []string{"/creators", "/follows", "/visual", "/network", "/investigate", "/channels/analyze", "/timeline", "/wiki", "/clips", "/stitch", "/calendar", "/show-notes", "/jobs", "/exports", "/agents", "/admin/processing", "/admin/youtube", "/settings"} {
		inside, found := linkInsideDetails(markup, href)
		if !found || !inside || strings.Count(markup, `href="`+href+`"`) != 1 {
			t.Errorf("%s should appear once in a menu", href)
		}
	}
	for _, href := range []string{"/videos", "/review", "/upload"} {
		if inside, found := linkInsideDetails(markup, href); inside || !found || strings.Count(markup, `href="`+href+`"`) != 1 {
			t.Errorf("%s should appear once outside the menus", href)
		}
	}
	if strings.Contains(markup, `href="/chat"`) {
		t.Error("retired shared Chat is still linked")
	}
}

func currentPageLink(markup, path string) bool {
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return false
	}
	var visit func(*html.Node) bool
	visit = func(node *html.Node) bool {
		if node.Type == html.ElementNode && node.Data == "a" {
			attrs := map[string]string{}
			for _, attr := range node.Attr {
				attrs[attr.Key] = attr.Val
			}
			if attrs["aria-current"] == "page" && navigationCurrent(path, attrs["href"]) {
				return true
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if visit(child) {
				return true
			}
		}
		return false
	}
	return visit(doc)
}

func linkInsideDetails(markup, href string) (inside, found bool) {
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return false, false
	}
	var visit func(*html.Node, bool)
	visit = func(node *html.Node, inDetails bool) {
		if node.Type == html.ElementNode && node.Data == "details" {
			inDetails = true
		}
		if node.Type == html.ElementNode && node.Data == "a" {
			for _, attr := range node.Attr {
				if attr.Key == "href" && attr.Val == href {
					found = true
					inside = inside || inDetails
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child, inDetails)
		}
	}
	visit(doc, false)
	return inside, found
}

func activeNavigationDisclosure(markup, area string) bool {
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return false
	}
	var visit func(*html.Node) bool
	visit = func(node *html.Node) bool {
		if node.Type == html.ElementNode && node.Data == "summary" {
			attrs := map[string]string{}
			for _, attr := range node.Attr {
				attrs[attr.Key] = attr.Val
			}
			if attrs["data-nav-area"] == area && attrs["aria-current"] == "true" {
				return true
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if visit(child) {
				return true
			}
		}
		return false
	}
	return visit(doc)
}

func TestAdminDestinationsMatchDashboardAndMenu(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, "admin")
	var dashboard, menu bytes.Buffer
	if err := Navbar("admin").Render(ctx, &menu); err != nil {
		t.Fatal(err)
	}
	if err := AdminHomeContent("", "", DashboardMetrics{}, nil, "").Render(ctx, &dashboard); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/admin/processing", "/admin/webhooks", "/admin/settings", "/admin/storage", "/admin/database", "/admin/users", "/admin/youtube", "/admin/asset-health", "/admin/transcription-backfill", "/admin/exports"} {
		key := `href="` + path + `"`
		if strings.Count(menu.String(), key) != 1 || strings.Count(dashboard.String(), key) != 1 {
			t.Errorf("%s should appear once in both the menu and dashboard", path)
		}
	}
	if !navigationCurrent("/channels/view", "/creators") || navigationCurrent("/channels/analyze", "/creators") || !navigationCurrent("/videos/123/cut/", "/clips") {
		t.Fatal("nested destination highlights the wrong area")
	}
}
