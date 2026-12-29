package stitch

import "strings"
import "testing"

func TestParentWatchLine(t *testing.T) {
	const id = "abcdefghijk"
	url := "https://youtu.be/" + id
	if got := ParentWatchLine("Hello", id, false); got != "Hello" {
		t.Fatalf("landscape = %q", got)
	}
	if got := ParentWatchLine("Hello", "", true); got != "Hello" {
		t.Fatalf("missing parent = %q", got)
	}
	got := ParentWatchLine("  Hello  ", id, true)
	if got != "Hello\n\nFull video: "+url {
		t.Fatalf("appended = %q", got)
	}
	again := ParentWatchLine(got, id, true)
	if again != got {
		t.Fatalf("second pass = %q", again)
	}
	full := strings.Repeat("a", 4990)
	if got := ParentWatchLine(full, id, true); got != full {
		t.Fatalf("over limit changed the description to %d runes", len([]rune(got)))
	}
	room := strings.Repeat("b", 4950)
	with := ParentWatchLine(room, id, true)
	if !strings.HasSuffix(with, url) || len([]rune(with)) > 5000 {
		t.Fatalf("fit = %d %q", len([]rune(with)), with[len(with)-40:])
	}
}
