package stitch

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestNormalizeYouTubeTrimAndEmpty(t *testing.T) {
	desc, tags, err := NormalizeYouTube("  hello  ", []string{"  a  ", "", "  "})
	if err != nil {
		t.Fatal(err)
	}
	if desc != "hello" {
		t.Fatalf("desc=%q", desc)
	}
	if len(tags) != 1 || tags[0] != "a" {
		t.Fatalf("tags=%v", tags)
	}
}

func TestNormalizeYouTubeDuplicateCollapse(t *testing.T) {
	_, tags, err := NormalizeYouTube("", []string{"Foo", "foo", "FOO", "Bar"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 2 || tags[0] != "Foo" || tags[1] != "Bar" {
		t.Fatalf("tags=%v", tags)
	}
}

func TestNormalizeYouTubeNilTags(t *testing.T) {
	_, tags, err := NormalizeYouTube("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if tags == nil || len(tags) != 0 {
		t.Fatalf("tags=%#v", tags)
	}
}

func TestNormalizeYouTubeMaxTags(t *testing.T) {
	in := make([]string, MaxYouTubeTags+1)
	for i := range in {
		in[i] = string(rune('a'+i%26)) + strings.Repeat("x", i/26+1)
	}
	if _, _, err := NormalizeYouTube("", in); err == nil {
		t.Fatal("expected max tags error")
	}
	in = in[:MaxYouTubeTags]
	if _, tags, err := NormalizeYouTube("", in); err != nil || len(tags) != MaxYouTubeTags {
		t.Fatalf("exact max: %v %d", err, len(tags))
	}
}

func TestNormalizeYouTubeMaxTagLen(t *testing.T) {
	ok := strings.Repeat("ä", MaxYouTubeTagLen)
	if _, tags, err := NormalizeYouTube("", []string{ok}); err != nil || len(tags) != 1 {
		t.Fatalf("exact max len: %v %v", err, tags)
	}
	if _, _, err := NormalizeYouTube("", []string{ok + "x"}); err == nil {
		t.Fatal("expected tag length error")
	}
}

func TestNormalizeYouTubeChapters(t *testing.T) {
	got, err := NormalizeYouTubeChapters([]YouTubeChapter{{Title: " Later ", StartSeconds: 12.5}, {Title: "Intro", StartSeconds: 0}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Title != "Intro" || got[0].StartSeconds != 0 || got[1].StartSeconds != 12.5 || got[1].Title != "Later" {
		t.Fatalf("chapters=%+v", got)
	}
	if _, err := NormalizeYouTubeChapters(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeYouTubeChapters([]YouTubeChapter{{Title: "Missing zero", StartSeconds: 5}}); err == nil {
		t.Fatal("expected first chapter to start at 0")
	}
	if _, err := NormalizeYouTubeChapters([]YouTubeChapter{{Title: "A", StartSeconds: 0}, {Title: "B", StartSeconds: 0}}); err == nil {
		t.Fatal("expected unique starts")
	}
	if _, err := NormalizeYouTubeChapters([]YouTubeChapter{{Title: " ", StartSeconds: 0}}); err == nil {
		t.Fatal("expected title error")
	}
	long := strings.Repeat("界", MaxYouTubeChapterTitle+1)
	if _, err := NormalizeYouTubeChapters([]YouTubeChapter{{Title: long, StartSeconds: 0}}); err == nil {
		t.Fatal("expected title length error")
	}
	if _, err := NormalizeYouTubeChapters([]YouTubeChapter{{Title: "Neg", StartSeconds: -1}}); err == nil {
		t.Fatal("expected negative start error")
	}
	if _, err := NormalizeYouTubeChapters([]YouTubeChapter{{Title: "Bad", StartSeconds: math.NaN()}}); err == nil {
		t.Fatal("expected non-finite start error")
	}
	tooMany := make([]YouTubeChapter, MaxYouTubeChapters+1)
	for i := range tooMany {
		tooMany[i] = YouTubeChapter{Title: "C", StartSeconds: float64(i)}
	}
	tooMany[0].StartSeconds = 0
	if _, err := NormalizeYouTubeChapters(tooMany); err == nil {
		t.Fatal("expected chapter count error")
	}
}

func TestNormalizeYouTubePlaylist(t *testing.T) {
	got, err := NormalizeYouTubePlaylist("  Show notes  ")
	if err != nil || got != "Show notes" {
		t.Fatalf("playlist=%q %v", got, err)
	}
	if _, err := NormalizeYouTubePlaylist(""); err != nil {
		t.Fatal(err)
	}
	ok := strings.Repeat("界", MaxYouTubePlaylist)
	if got, err := NormalizeYouTubePlaylist(ok); err != nil || got != ok {
		t.Fatalf("exact max: %v", err)
	}
	if _, err := NormalizeYouTubePlaylist(ok + "!"); err == nil {
		t.Fatal("expected playlist length error")
	}
}

func TestMarshalYouTubeExport(t *testing.T) {
	raw, err := MarshalYouTubeExport("  Title  ", " desc ", " Playlist ", []string{"A", "a"}, []YouTubeChapter{{Title: "Second", StartSeconds: 9}, {Title: "Open", StartSeconds: 0}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Title       string           `json:"title"`
		Description string           `json:"description"`
		Tags        []string         `json:"tags"`
		Playlist    string           `json:"playlist"`
		Chapters    []YouTubeChapter `json:"chapters"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Title != "Title" || got.Description != "desc" || got.Playlist != "Playlist" || len(got.Tags) != 1 || got.Tags[0] != "A" {
		t.Fatalf("export=%s", raw)
	}
	if len(got.Chapters) != 2 || got.Chapters[0].StartSeconds != 0 || got.Chapters[0].Title != "Open" || got.Chapters[1].Title != "Second" {
		t.Fatalf("chapters=%+v", got.Chapters)
	}
	if _, err := MarshalYouTubeExport("T", "", "", nil, []YouTubeChapter{{Title: "Late", StartSeconds: 4}}); err == nil {
		t.Fatal("expected export to reject chapters that do not start at 0")
	}
	empty, err := MarshalYouTubeExport("T", "", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(empty), `"chapters":[]`) || !strings.Contains(string(empty), `"tags":[]`) || !strings.Contains(string(empty), `"playlist":""`) {
		t.Fatalf("empty export=%s", empty)
	}
}

func TestNormalizeYouTubeMaxDescription(t *testing.T) {
	ok := strings.Repeat("界", MaxYouTubeDescription)
	if desc, _, err := NormalizeYouTube(ok, nil); err != nil || desc != ok {
		t.Fatalf("exact max desc: %v", err)
	}
	if _, _, err := NormalizeYouTube(ok+"!", nil); err == nil {
		t.Fatal("expected description length error")
	}
}
