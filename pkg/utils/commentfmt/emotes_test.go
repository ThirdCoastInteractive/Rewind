package commentfmt

import "testing"

func TestNormalizeEmotesRepeatedKickEmoji(t *testing.T) {
	in := "[emote:6039839:kinocasinogamingmilomugshot][emote:6039839:kinocasinogamingmilomugshot][emote:6039839:kinocasinogamingmilomugshot]"
	got := NormalizeEmotes(in)
	want := "kinocasinogamingmilomugshot x3"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if again := NormalizeEmotes(got); again != got {
		t.Fatalf("not stable: %q", again)
	}
}

func TestNormalizeEmotesMixedAndAdjacent(t *testing.T) {
	if got := NormalizeEmotes("hey [emote:1:KEKW] there"); got != "hey KEKW there" {
		t.Fatalf("mixed: %q", got)
	}
	if got := NormalizeEmotes("Foo[emote:1:KEKW]Bar"); got != "Foo KEKW Bar" {
		t.Fatalf("adjacent: %q", got)
	}
	if got := NormalizeEmotes("[emote:1:A][emote:2:B]"); got != "A B" {
		t.Fatalf("pair: %q", got)
	}
	if got := NormalizeEmotes("([emote:37230:police])!"); got != "(police)!" {
		t.Fatalf("punct: %q", got)
	}
}

func TestNormalizeEmotesLeavesPlainText(t *testing.T) {
	in := "no codes, just a 1:23 timestamp"
	if got := NormalizeEmotes(in); got != in {
		t.Fatalf("got %q", got)
	}
}
