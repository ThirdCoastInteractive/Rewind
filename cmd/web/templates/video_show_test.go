package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestVideoShowEditorRendersMultipleLinksAndDatastarSearch(t *testing.T) {
	video := VideoDetail{ID: "video-1", Show: VideoShowForm{
		Loaded: true,
		Links: []VideoShowLink{{ID: "show-1", Name: "The Show", Source: "manual", EpisodeNumber: "209", EpisodeDate: "2026-10-15"}, {ID: "show-2", Name: "Lemon Party", Source: "auto", Confidence: "0.82"}},
		Options: []VideoShowOption{{ID: "show-1", Name: "The Show"}},
	}}
	var out bytes.Buffer
	if err := videoShowForm(video).Render(context.Background(), &out); err != nil { t.Fatal(err) }
	body := out.String()
	for _, want := range []string{`id="video-shows"`, "The Show", "Lemon Party", "#209", "2026-10-15", "0.82", `id="video-show-options"`, "max-h-32", "/videos/video-1/show-options?q=", "/videos/video-1/shows/remove", "/videos/video-1/shows"} {
		if !strings.Contains(body, want) { t.Errorf("video show editor missing %q", want) }
	}
	if strings.Contains(body, "Type a show name.") {
		t.Errorf("populated options should list matches, not the empty prompt")
	}
}

func TestVideoShowEditorLabelsChannelFallback(t *testing.T) {
	component := VideoShowEditor("video-2", VideoShowForm{Loaded: true, ChannelName: "Ben Avery (x.com)"})
	var out bytes.Buffer
	if err := component.Render(context.Background(), &out); err != nil { t.Fatal(err) }
	body := out.String()
	if !strings.Contains(body, "Channel default: Ben Avery (x.com)") || !strings.Contains(body, "Used only while no show is linked") {
		t.Fatalf("fallback wasn't clearly identified: %s", body)
	}
	if strings.Contains(body, `type="radio"`) || !strings.Contains(body, "Type a show name.") || !strings.Contains(body, "max-h-32") {
		t.Fatalf("empty options dumped a catalog instead of a short prompt: %s", body)
	}
}
