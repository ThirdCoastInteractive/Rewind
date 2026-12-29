package thumbvariety

import "testing"

func TestPickPrefersGroupLayoutsAndSkipsRecent(t *testing.T) {
	candidates := []Candidate{
		{Key: "minimal", Tags: []string{"minimal", "face"}},
		{Key: "giant_face", Tags: []string{"face", "reaction"}},
		{Key: "vs_split", Tags: []string{"vs", "split"}},
		{Key: "scoreboard", Tags: []string{"game"}},
	}
	got, err := Pick(nil, 2, []string{"vs_split"}, 8, candidates)
	if err != nil {
		t.Fatal(err)
	}
	if got != "scoreboard" {
		t.Fatalf("two people should skip the recent vs template and take the other group tag, got %s", got)
	}
	got, err = Pick(nil, 1, nil, 8, candidates)
	if err != nil {
		t.Fatal(err)
	}
	if got != "minimal" {
		t.Fatalf("one person should keep catalog order among preferred tags, got %s", got)
	}
	got, err = Pick([]string{"vs_split"}, 1, []string{"vs_split"}, 8, candidates)
	if err != nil || got != "vs_split" {
		t.Fatalf("a fully used allow-list still returns a template, got %s %v", got, err)
	}
	if _, err = Pick([]string{"missing"}, 1, nil, 8, candidates); err == nil {
		t.Fatal("an allow-list with no candidate should fail")
	}
}
