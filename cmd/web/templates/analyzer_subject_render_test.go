package templates

import (
	"context"
	"strings"
	"testing"
)

func TestAnalyzerSubjectRender(t *testing.T) {
	var buf strings.Builder
	err := AnalyzerSubject(AnalyzerSubjectView{
		Name:      "TheQuartering",
		ChannelID: "ch-1",
		Widen:     false,
		Links:     []AnalyzerChannelLink{{Name: "Other", Platform: "youtube", Href: "/channels/view?name=Other"}},
		ChapterHits: []AnalyzerChapterHit{{
			VideoID: "vid-1", VideoTitle: "Episode",
			Chapters: []AnalyzerChapter{{Title: "Intro", Summary: "hello", Start: 65}},
		}},
		CanEnqueue: true,
	}).Render(context.Background(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`action="/channels/analyze"`,
		`name="widen" value="1"`,
		"Include this creator's other channels",
		"Other",
		"youtube",
		"Episode",
		"1:05",
		"Intro",
		"hello",
		`action="/channels/analyze/chapters"`,
		`name="video_id" value="vid-1"`,
		`name="name" value="TheQuartering"`,
		"Make chapters for these results",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q\n%s", want, html)
		}
	}
	if strings.Contains(html, " checked") {
		t.Fatalf("default widen must be unchecked:\n%s", html)
	}
	buf.Reset()
	err = AnalyzerSubject(AnalyzerSubjectView{Name: "Pat", Widen: true}).Render(context.Background(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), " checked") {
		t.Fatalf("widen checked missing:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "Make chapters") {
		t.Fatal("enqueue form should be absent")
	}
}
