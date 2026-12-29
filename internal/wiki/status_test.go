package wiki

import (
	"strings"
	"testing"
)

func TestClassifyEllaLangleyWindows(t *testing.T) {
	cases := []struct {
		title string
		score float64
		label string
	}{
		{"Ella Langley & Alex Burton", 0.92, ""},
		{"Racism, Censorship, and Social Media Algorithms", 0.75, ""},
		{"Casey Musgraves Calls Columbus a Loser", 0.35, "Casey Musgraves"},
		{"Casey Musgraves & The Woke Concert Debate", 0.35, "Casey Musgraves"},
	}
	confident := 0
	for _, tc := range cases {
		score, _, label := ClassifyTitle("Ella Langley", tc.title, "")
		if score != tc.score || label != tc.label {
			t.Fatalf("%q score=%v label=%q", tc.title, score, label)
		}
		if score >= ConfidentScore {
			confident++
		}
	}
	if confident != 2 {
		t.Fatalf("confident = %d", confident)
	}
}

func TestNextStatus(t *testing.T) {
	if got := NextStatus(StatusArchived, "wrote it", "user:1"); got != StatusArchived {
		t.Fatal(got)
	}
	if got := NextStatus(StatusStub, "a person wrote this", "user:1"); got != StatusReal {
		t.Fatal(got)
	}
	if got := NextStatus(StatusThin, "", "system"); got != StatusThin {
		t.Fatal(got)
	}
	if got := NextStatus("", "", "system"); got != StatusStub {
		t.Fatal(got)
	}
}

func TestNumberLedSortsAfterLetters(t *testing.T) {
	if !NumberLed("12-gauge") || !NumberLed("1 Corinthians 5:11") {
		t.Fatal("digits")
	}
	if NumberLed("Comedy") || TitleLetter("Comedy") != "C" {
		t.Fatal("letter")
	}
	if TitleLetter("12-gauge") != "#" {
		t.Fatal("hash")
	}
}

func TestBodyStatsCountsGuideMarks(t *testing.T) {
	body := "# Title\n\n### Night one\n\n### Night two\n\nSee [[clipping/kinocasinogaming]] and [[clipping/kinocasinogaming|again]] at 1:02:03.\n\n[cut](/stitch/abc)\n"
	nights, stitches, stamps, links := BodyStats(body)
	if nights != 2 || stitches != 1 || stamps != 1 || links != 1 {
		t.Fatalf("nights=%d stitches=%d stamps=%d links=%d", nights, stitches, stamps, links)
	}
}

func TestGuideHTMLSeeksTheEarlierVideo(t *testing.T) {
	html := `<h1>DSP</h1><p>Watch <a href="/videos/11111111-1111-1111-1111-111111111111">the show</a> at 1:02:03.</p><p><a href="/stitch/abc">project</a></p>`
	out := GuideHTML(html)
	if strings.Contains(out, "<h1") {
		t.Fatal(out)
	}
	if !strings.Contains(out, `href="/videos/11111111-1111-1111-1111-111111111111?t=3723"`) {
		t.Fatal(out)
	}
	if !strings.Contains(out, `class="wiki-stitch"`) {
		t.Fatal(out)
	}
}

func TestGuideHTMLSeeksFromShortVideoCode(t *testing.T) {
	html := `<p>10-10 <code>e4717f46</code> 5:54:06. DSP blames his wife.</p><h3>10-10 (e4717f46-9e87-5558-9e42-2cac3be73c51)</h3>`
	out := GuideHTML(html)
	want := `href="/videos/e4717f46-9e87-5558-9e42-2cac3be73c51?t=21246"`
	if !strings.Contains(out, want) {
		t.Fatal(out)
	}
}
