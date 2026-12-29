package censor

import "testing"

func TestListsDoNotOverlap(t *testing.T) {
	seen := map[string]string{}
	check := func(list string, words []string) {
		for _, w := range words {
			if prev, ok := seen[w]; ok {
				t.Fatalf("%q is in %s and %s", w, prev, list)
			}
			seen[w] = list
		}
	}
	check("strong", strongList)
	check("moderate", moderateList)
	check("slur", slurList)
	check("mild", mildList)
}

func TestCatalogShowsShitAndRemoval(t *testing.T) {
	extra, allow, err := EditLexicon("", "", "remove", "shit")
	if err != nil || extra != "" || allow != "shit" {
		t.Fatalf("extra=%q allow=%q err=%v", extra, allow, err)
	}
	o := Options{Enabled: true, Allow: allow, Extra: extra}
	if got := MaskText("oh shit", o); got != "oh shit" {
		t.Fatalf("removed word still masked: %q", got)
	}
	if got := MaskText("oh fuck", o); got == "oh fuck" {
		t.Fatal("fuck should still be masked")
	}
	var shit Entry
	found := false
	for _, e := range Catalog(o) {
		if e.Word == "shit" {
			shit = e
			found = true
		}
		if e.Word == "class" || e.Word == "cocktail" {
			t.Fatalf("clean word listed: %+v", e)
		}
	}
	if !found || shit.List != "moderate" || shit.Active || !shit.Removed {
		t.Fatalf("shit entry %+v found=%v", shit, found)
	}
	extra, allow, err = EditLexicon(extra, allow, "add", "Shit")
	if err != nil || extra != "shit" || allow != "" {
		t.Fatalf("restore extra=%q allow=%q err=%v", extra, allow, err)
	}
	if got := MaskText("oh shit", Options{Enabled: true, Allow: allow, Extra: extra}); got == "oh shit" {
		t.Fatal("restored word was not masked")
	}
}

func TestEditLexiconAddsAndDropsCustomWords(t *testing.T) {
	extra, allow, err := EditLexicon("", "", "add", "Yeet")
	if err != nil || extra != "yeet" || allow != "" {
		t.Fatalf("add extra=%q allow=%q err=%v", extra, allow, err)
	}
	if got := MaskText("yeet", Options{Enabled: true, Extra: extra}); got != "****" {
		t.Fatalf("added word mask %q", got)
	}
	extra, allow, err = EditLexicon(extra, allow, "remove", "yeet")
	if err != nil || extra != "" || allow != "" {
		t.Fatalf("drop extra=%q allow=%q err=%v", extra, allow, err)
	}
	if _, _, err = EditLexicon("", "", "remove", "yeet"); err == nil {
		t.Fatal("removing an unknown word succeeded")
	}
	if _, _, err = EditLexicon("", "", "add", "a"); err == nil {
		t.Fatal("short word accepted")
	}
	extra, allow, err = EditLexicon("shit, zoinks", "fuck", "add", "fuck")
	if err != nil || extra != "shit, zoinks" || allow != "" {
		t.Fatalf("optional override lost extra=%q allow=%q err=%v", extra, allow, err)
	}
}

func TestCatalogMildStaysOffUntilAsked(t *testing.T) {
	off := Catalog(Options{})
	on := Catalog(Options{Mild: true})
	var offHell, onHell Entry
	for _, e := range off {
		if e.Word == "hell" {
			offHell = e
		}
	}
	for _, e := range on {
		if e.Word == "hell" {
			onHell = e
		}
	}
	if offHell.List != "mild" || offHell.Active || offHell.Removed {
		t.Fatalf("mild off: %+v", offHell)
	}
	if !onHell.Active || onHell.Removed {
		t.Fatalf("mild on: %+v", onHell)
	}
}

func TestOrderedFoldedMatchesParseList(t *testing.T) {
	for _, sample := range []string{"Dick, shit", "  yeet   zoinks ", "a, yo", "fuuuuck", "shit, shit"} {
		got := orderedFolded(sample)
		want := parseList(sample)
		if len(got) != len(want) {
			t.Fatalf("%q got %v want %v", sample, got, want)
		}
		for _, w := range got {
			if _, ok := want[w]; !ok {
				t.Fatalf("%q missing %q", sample, w)
			}
		}
	}
}
