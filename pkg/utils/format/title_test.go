package format

import "testing"

func TestPlainTitleDecodesEntitiesOnce(t *testing.T) {
	if got := PlainTitle("Dungeons &amp; Dragons"); got != "Dungeons & Dragons" {
		t.Fatal(got)
	}
	if got := PlainTitle("A &amp;amp; B"); got != "A & B" {
		t.Fatal(got)
	}
	if got := PlainTitle("Already & fine"); got != "Already & fine" {
		t.Fatal(got)
	}
}
