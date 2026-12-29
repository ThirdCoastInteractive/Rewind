package calendar

import "testing"

func TestCandidateScoreParentAndWarning(t *testing.T) {
	if got := candidateScore("short", "", "", false, true) - candidateScore("short", "", "", false, false); got != 80 {
		t.Fatalf("parent boost = %d, want 80", got)
	}
	if got := candidateScore("long", "Kino", "Kino Casino", true, true); got != 90 {
		t.Fatalf("long score = %d, want 90", got)
	}
	if got := candidateScore("short", "Kino", "Kino Casino", true, true); got != 180 {
		t.Fatalf("short score = %d, want 180", got)
	}
	warn := FootageOverlap{ProjectID: "posted", OverlapUS: 90_000_000, Fraction: 0.2}
	project := Unscheduled{ProjectID: "b", Title: "Short", Show: "Kino", DurationS: 40, FootageOverlap: &warn}
	item := candidateFrom(project, parentLink{id: "parent", title: "Episode", youtube: "abc"}, 120)
	if item.FootageOverlap == nil || item.FootageOverlap.Blocks || item.FootageOverlap.ProjectID != "posted" {
		t.Fatalf("overlap = %+v", item.FootageOverlap)
	}
	if item.ParentProjectID != "parent" || item.ParentTitle != "Episode" || item.ParentYouTubeID != "abc" {
		t.Fatalf("parent = %+v", item)
	}
	warn.Blocks = true
	if item.FootageOverlap.Blocks {
		t.Fatal("candidate kept a live pointer to the warning")
	}
}

func TestRankCandidatesSortsBeforeLimit(t *testing.T) {
	ranked := rankCandidates([]Candidate{
		{ProjectID: "c", Score: 40},
		{ProjectID: "a", Score: 120},
		{ProjectID: "b", Score: 120},
		{ProjectID: "d", Score: 90},
	}, 2)
	if len(ranked) != 2 || ranked[0].ProjectID != "a" || ranked[1].ProjectID != "b" {
		t.Fatalf("ranked = %+v", ranked)
	}
}
