package templates

import (
	"bytes"
	"context"
	"html"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/search"
)

func TestVideoDurationOnRecentLibraryAndPersonCards(t *testing.T) {
	seconds := int32(3723)
	for _, duration := range []*int32{&seconds, nil, new(int32)} {
		var out bytes.Buffer
		if err := RecentVideoCard(&db.Video{DurationSeconds: duration}).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if err := VideoCard(&db.ListVideosPaginatedRow{DurationSeconds: duration}, false).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		view := PersonHub{Videos: []PersonVideo{{ID: "video", Title: "Episode", DurationSeconds: duration}}, Page: 1, RefPage: 1}
		if err := PersonHubPage(view, "viewer").Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		want := 0
		if duration == &seconds {
			want = 3
		}
		if strings.Count(out.String(), "video-duration") != want || strings.Count(out.String(), "1:02:03") != want {
			t.Fatalf("expected %d duration badges on the three cards, got %d", want, strings.Count(out.String(), "video-duration"))
		}
	}
}

func TestLiveRecordingsAreTheWorkspace(t *testing.T) {
	for _, live := range []bool{false, true} {
		ctx := context.WithValue(context.Background(), ctxkeys.LiveProduct, live)
		var out bytes.Buffer
		if err := VideosContent(nil, nil, nil).Render(ctx, &out); err != nil {
			t.Fatal(err)
		}
		body := html.UnescapeString(out.String())
		if live {
			if strings.Contains(body, "Shared library") || strings.Contains(body, "Save to Mine") {
				t.Fatal("live recordings still expose the personal library")
			}
			if !strings.Contains(body, `"scope":"all"`) {
				t.Fatal("live recordings did not default to the workspace list")
			}
			continue
		}
		if !strings.Contains(body, "Shared library") || !strings.Contains(body, `"scope":"mine"`) {
			t.Fatal("oss library lost Mine and the shared catalog")
		}
		if !strings.Contains(body, "$scopeChosen = true") || !strings.Contains(body, "scopeChosen") {
			t.Fatal("choosing Mine or Shared does not record the choice")
		}
	}
}

func TestVideoLibrarySignalsRestoreTheQuery(t *testing.T) {
	ctx := context.Background()
	var out bytes.Buffer
	filters := map[string]string{
		"scope": "all", "q": "quartering", "search_in": "transcript", "sort": "published-newest",
		"creator_id": "kino", "duration": "long", "uploader": "KinoCasinoGaming",
		"uploaderExcluded": "true", "tags": "saved,live", "tagIds": "tag-1",
		"dateType": "published", "dateFrom": "2026-08-01", "hasClips": "true",
		"requiredAssets": "context", "page": "2", "pageSize": "24",
	}
	if err := VideosContent(nil, nil, filters).Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	body := html.UnescapeString(out.String())
	for _, want := range []string{
		`"scope":"all"`, `"q":"quartering"`, `"searchIn":"transcript"`, `"sort":"published-newest"`,
		`"creatorId":"kino"`, `"duration":"long"`, `"uploader":"KinoCasinoGaming"`,
		`"uploaderExcluded":true`, `"tagsText":"saved, live"`, `"page":2`, `"pageSize":24`,
		`"hasClips":true`, `"dateType":"published"`, `"dateFrom":"2026-08-01"`, `"context":true`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("restored signals missing %s", want)
		}
	}
	if strings.Contains(body, "history.replaceState(null, '', u)") {
		t.Fatal("scope buttons still replace the URL with scope alone")
	}
	if !strings.Contains(body, "window.syncVideoListUrl?.()") {
		t.Fatal("library refresh does not write the filter URL")
	}
	if !strings.Contains(body, `id="video-search-source"`) || !strings.Contains(body, `value="transcript" selected`) ||
		!strings.Contains(body, `placeholder="Words spoken in a video"`) || !strings.Contains(body, "scope|scopeChosen|searchIn|") {
		t.Fatal("the restored source is not visible or sent with the DataStar requests")
	}
	if !strings.Contains(body, `id="videos-catalog-refresh"`) || strings.Count(body, "@get('/api/videos/catalog'") != 1 ||
		!strings.Contains(body, "Search catalog") {
		t.Fatal("catalog lookup must have an explicit request owner")
	}
}

func TestVideoSearchEvidenceOpensTheMatchingWatchPane(t *testing.T) {
	for _, tt := range []struct {
		source string
		pane   string
	}{
		{"transcript", "transcript"},
		{"context_window", "context"},
		{"comment", "comments"},
	} {
		t.Run(tt.source, func(t *testing.T) {
			row := &db.ListVideosPaginatedRow{
				Title: "Recording", SearchMatchSnippet: "Matching words", SearchMatchSnippetSource: tt.source,
				SearchMatchTranscript: tt.source == "transcript", SearchMatchContextWindow: tt.source == "context_window",
				SearchMatchComment: tt.source == "comment",
			}
			var card, watch bytes.Buffer
			if err := VideoCard(row, false).Render(context.Background(), &card); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(card.String(), "?section="+tt.pane+"#watch-explore") {
				t.Fatalf("search card did not link to the %s pane", tt.pane)
			}
			ctx := context.WithValue(context.Background(), ctxkeys.UISection, tt.pane)
			if err := videoTranscriptAndClips(VideoDetail{}, nil).Render(ctx, &watch); err != nil {
				t.Fatal(err)
			}
			body := html.UnescapeString(watch.String())
			if !strings.Contains(body, `id="watch-explore"`) || !strings.Contains(body, `videoPanelTab: "`+tt.pane+`"`) {
				t.Fatal("watch page did not open the requested evidence pane")
			}
		})
	}
}

func TestVideoFiltersRemainDiscoverable(t *testing.T) {
	var out bytes.Buffer
	if err := VideosContent(nil, nil, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	body := html.UnescapeString(out.String())
	_, panel, found := strings.Cut(body, `id="video-filters"`)
	if !found {
		t.Fatal("missing filter panel")
	}
	for _, key := range []string{"dateFrom", "dateTo", "dateType", "pageSize"} {
		if !strings.Contains(panel, `data-bind="`+key+`"`) {
			t.Errorf("missing filter control %s", key)
		}
	}
	if strings.Contains(panel, `data-bind="readyToClip"`) || !strings.Contains(body, `data-bind="readyToClip"`) {
		t.Fatal("ready-to-clip filter should be visible without opening the panel")
	}
	if !strings.Contains(body, "$videoFilterSummary") {
		t.Fatal("filtered queries need a persistent summary")
	}
}

func TestVideoSearchMarksEscapedMatches(t *testing.T) {
	var out bytes.Buffer
	row := &db.ListVideosPaginatedRow{Title: "Summer <episode>", SearchMatchTitle: true,
		SearchMatchSnippetSource: "description", SearchMatchDescription: true, SearchMatchSnippet: "<script>summer break</script>"}
	if err := VideoSearchGrid([]*db.ListVideosPaginatedRow{row}, search.ParseLibrary("summ").General).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	if !strings.Contains(body, "<mark>Summer</mark> &lt;episode&gt;") || !strings.Contains(body, "&lt;script&gt;<mark>summer</mark> break&lt;/script&gt;") {
		t.Errorf("wrong highlighted text: %s", body)
	}
}
