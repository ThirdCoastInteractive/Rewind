package content

import "testing"

func TestPlanCommenterLookup(t *testing.T) {
	if _, ok := planCommenterLookup("a"); ok {
		t.Fatal("one rune should not search")
	}
	if _, ok := planCommenterLookup("  "); ok {
		t.Fatal("blank should not search")
	}
	look, ok := planCommenterLookup(`100%_ok\`)
	if !ok || look.nameLike != `100\%\_ok\\` || look.idPrefix != look.nameLike || look.urlExact != "" {
		t.Fatalf("%#v", look)
	}
	look, ok = planCommenterLookup("https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv")
	if !ok || look.urlExact != "https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv" || look.idPrefix != "UCabcdefghijklmnopqrstuv" || look.nameLike != "" {
		t.Fatalf("%#v", look)
	}
	look, ok = planCommenterLookup("https://x.com/someuser/status/99")
	if !ok || look.idPrefix != "someuser" || look.urlExact == "" {
		t.Fatalf("%#v", look)
	}
}
