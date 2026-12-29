package alignment

import "testing"

func TestSpellAlignmentSaysNumbersTheWayTheyAreSpoken(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"500 million on the fucking game", "five hundred million on the fucking game"},
		{"cope. That's like next that's level 99 cope. Oh, shit. New.", "cope That's like next that's level ninety nine cope Oh shit New"},
		{"for 10, 20, 30 fucking years that step out on marriage.", "for ten twenty thirty fucking years that step out on marriage"},
		{"costing, you know, 10, 10,000 fucking boxes", "costing you know ten ten thousand fucking boxes"},
		{"B-Dubs isn't Domino's.", "B Dubs isn't Domino's"},
		{"h3 podcast", "h3 podcast"},
		{"the 1st and 21st fucking time in the 90s", "the first and twenty first fucking time in the nineties"},
		{"back in the 80's for the 100th time", "back in the eighties for the one hundredth time"},
		{"don\u2019t say ' fuck '", "don't say fuck"},
	} {
		got, items := spellAlignment(tc.in)
		if got != tc.want {
			t.Fatalf("spell %q = %q, want %q", tc.in, got, tc.want)
		}
		spoken := 0
		for _, item := range items {
			spoken += item.spoken
		}
		if spoken != len(splitWords(got)) {
			t.Fatalf("plan for %q covers %d words, text has %d", tc.in, spoken, len(splitWords(got)))
		}
	}
}

func TestCollapseSpelledNumberKeepsOriginalTokens(t *testing.T) {
	_, items := spellAlignment("500 million on the fucking game")
	words := []spellWord{
		{Text: "five", Start: floatPtr(1), End: floatPtr(1.2)},
		{Text: "hundred", Start: floatPtr(1.2), End: floatPtr(1.5)},
		{Text: "million", Start: floatPtr(1.5), End: floatPtr(1.8)},
		{Text: "on", Start: floatPtr(1.9), End: floatPtr(2)},
		{Text: "the", Start: floatPtr(2), End: floatPtr(2.1)},
		{Text: "fucking", Start: floatPtr(2.2), End: floatPtr(2.5)},
		{Text: "game", Start: floatPtr(2.5), End: floatPtr(2.8)},
	}
	got, err := collapseSpelled(words, items)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 || got[0].Text != "500" || *got[0].Start != 1 || *got[0].End != 1.5 {
		t.Fatalf("collapsed %#v", got)
	}
	if got[4].Text != "fucking" || *got[4].Start != 2.2 {
		t.Fatalf("swear moved: %#v", got[4])
	}

	_, grouped := spellAlignment("10,000 boxes")
	groupedWords := []spellWord{
		{Text: "ten", Start: floatPtr(3), End: floatPtr(3.2)},
		{Text: "thousand", Start: floatPtr(3.2), End: floatPtr(3.6)},
		{Text: "boxes", Start: floatPtr(3.7), End: floatPtr(4)},
	}
	got, err = collapseSpelled(groupedWords, grouped)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Text != "10" || *got[0].End != 3.2 || got[1].Text != "000" || *got[1].Start != 3.2 {
		t.Fatalf("grouped %#v", got)
	}
}

func splitWords(s string) []string {
	if s == "" {
		return nil
	}
	return tokenPattern.FindAllString(s, -1)
}
