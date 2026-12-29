package stitch_api

import (
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestParseYouTubeChapterLines(t *testing.T) {
	chapters, err := parseYouTubeChapterLines("00:00 Intro\n01:12.5 Next\n1:02:03 Finale")
	if err != nil {
		t.Fatal(err)
	}
	want := []stitch.YouTubeChapter{{Title: "Intro", StartSeconds: 0}, {Title: "Next", StartSeconds: 72.5}, {Title: "Finale", StartSeconds: 3723}}
	if len(chapters) != len(want) {
		t.Fatalf("got %d chapters, want %d", len(chapters), len(want))
	}
	for i := range want {
		if chapters[i] != want[i] {
			t.Errorf("chapter %d = %#v, want %#v", i, chapters[i], want[i])
		}
	}
	if _, err = parseYouTubeChapterLines("0:00"); err == nil {
		t.Fatal("chapter without a title was accepted")
	}
}
