package content

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/videoshows"
)

func TestMatchShowTitlesUsesEpisodeCapture(t *testing.T) {
	rows := []showTitleRow{{ID: pgtype.UUID{Valid: true}, Title: "Show Name #209"}, {Title: "other"}}
	got, err := matchShowTitles(rows, `Show Name #(\d+)`, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Episode == nil || *got[0].Episode != 209 || got[0].Title != "Show Name #209" {
		t.Fatalf("matches = %+v", got)
	}
	if _, err = matchShowTitles(rows, `Show`, `Episode`); err == nil {
		t.Fatal("episode regex without a capture group should fail")
	}
	if _, err = matchShowTitles([]showTitleRow{{Title: "Ep 12 extra"}}, `Ep`, `missing-(\d+)-end`); err == nil {
		t.Fatal("episode regex that misses a matching title should fail")
	}
	if _, err = matchShowTitles([]showTitleRow{{Title: "Ep nope"}}, `Ep (.*)`, ""); err == nil {
		t.Fatal("non-numeric capture should fail")
	}
	plain, err := matchShowTitles([]showTitleRow{{Title: "Pilot"}}, `Pilot`, "")
	if err != nil || len(plain) != 1 || plain[0].Episode != nil {
		t.Fatalf("title without a capture = %+v err=%v", plain, err)
	}
}

func TestEpisodePreviewUsesProtectedLinkDecision(t *testing.T) {
	n, saved := int32(90), int32(7)
	matches := []showTitleMatch{{Title: "already", Episode: &n}, {Title: "conflict", Episode: &n}, {Title: "new", Episode: &n}}
	results := []videoshows.MutationResult{{Action: "already_linked", EpisodeNumber: &saved}, {Action: "other_show"}, {Action: "upsert", Changed: true, EpisodeNumber: &n}}
	rows, changes := episodePreview(matches, results)
	if changes != 1 || rows[0].Status != "Already linked · #7" || rows[1].Status != "Assigned to another show" || rows[2].Status != "New link · #90" {
		t.Fatalf("preview=%+v changes=%d", rows, changes)
	}
}

func TestWholePriorityRange(t *testing.T) {
	got, err := wholePriority(40)
	if err != nil || got != 40 {
		t.Fatalf("priority = %d err=%v", got, err)
	}
	if _, err = wholePriority(0); err == nil {
		t.Fatal("0 should be rejected")
	}
	if _, err = wholePriority(1001); err == nil {
		t.Fatal("1001 should be rejected")
	}
	if _, err = wholePriority(40.5); err == nil {
		t.Fatal("fractional priority should be rejected")
	}
}

func TestSignalPageClamps(t *testing.T) {
	if signalPage(0) != 1 || signalPage(2) != 2 || signalPage(100000) != 100000 || signalPage(100001) != 100000 {
		t.Fatalf("pages = %d %d %d %d", signalPage(0), signalPage(2), signalPage(100000), signalPage(100001))
	}
}
