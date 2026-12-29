package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestCreatorEpisodesShowLinkSourceAndPagination(t *testing.T) {
	var out bytes.Buffer
	rows := []CreatorEpisode{{VideoID: "video-id", Title: "Episode title", Channel: "Channel A", Link: "manual", EpisodeNumber: "209"}}
	channels := []*db.Channel{{}}
	if err := CreatorEpisodes("creator-id", rows, 2, true, channels, CreatorEpisodeLink{}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	for _, want := range []string{`id="creator-episodes"`, "Episodes", "Episode title", "Channel A", "manual", "#creator-episodes", "episodes_page=1", "episodes_page=3", "Preview matches", "episodeTitleRegex"} {
		if !strings.Contains(body, want) {
			t.Errorf("episodes view missing %q", want)
		}
	}
}

func TestCreatorEpisodesPreviewRendersOnlyActionableApply(t *testing.T) {
	link := CreatorEpisodeLink{Preview: []CreatorEpisodeMatch{{VideoID: "vid", Title: "Show title", Status: "Already linked · #7"}}}
	for _, changes := range []int{0, 1} {
		link.NewLinks = changes
		if changes > 0 {
			link.Preview = append(link.Preview, CreatorEpisodeMatch{VideoID: "new", Title: "New episode", Status: "New link"})
		}
		var out bytes.Buffer
		if err := CreatorEpisodes("creator-id", nil, 1, false, []*db.Channel{{}}, link).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "Already linked · #7") || strings.Contains(out.String(), "Link new matches") != (changes > 0) {
			t.Fatalf("incorrect preview actions for %d new matches", changes)
		}
	}
}
