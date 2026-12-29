package download

import (
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/ytdlp"
)

func backfillCand(id string, ts int64, seconds float64) playlistCandidate {
	var stamp *int64
	var dur *float64
	if ts > 0 {
		stamp = &ts
	}
	if seconds > 0 {
		dur = &seconds
	}
	return playlistCandidate{URL: "https://www.youtube.com/watch?v=" + id, Entry: ytdlp.FlatEntry{ID: id, Timestamp: stamp, Duration: dur}}
}

func ids(cands []playlistCandidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.Entry.ID
	}
	return out
}

func TestSelectBackfill(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	newest := now.AddDate(0, 0, -1).Unix()
	month := now.AddDate(0, 0, -20).Unix()
	old := now.AddDate(0, -2, 0).Unix()
	// Listing order is oldest-first here so the timestamp sort has to work.
	cands := []playlistCandidate{
		backfillCand("oldvideo111", old, 60),
		backfillCand("midvideo111", month, 60),
		backfillCand("newvideo111", newest, 60),
	}

	keep, drop := selectBackfill(cands, BackfillLimits{})
	if len(drop) != 0 || len(keep) != 3 {
		t.Fatalf("unset limits keep=%v drop=%v", ids(keep), ids(drop))
	}

	keep, drop = selectBackfill(cands, BackfillLimits{MaxVideos: 2})
	if got, want := ids(keep), []string{"newvideo111", "midvideo111"}; !sameIDs(got, want) {
		t.Fatalf("last 2 keep=%v want=%v drop=%v", got, want, ids(drop))
	}
	if got, want := ids(drop), []string{"oldvideo111"}; !sameIDs(got, want) {
		t.Fatalf("last 2 drop=%v", got)
	}

	keep, drop = selectBackfill(cands, BackfillLimits{Since: now.AddDate(0, -1, 0)})
	if got := ids(keep); !sameIDs(got, []string{"newvideo111", "midvideo111"}) || !sameIDs(ids(drop), []string{"oldvideo111"}) {
		t.Fatalf("since keep=%v drop=%v", ids(keep), ids(drop))
	}

	undated := backfillCand("nodatevideo", 0, 60)
	keep, _ = selectBackfill(append(cands, undated), BackfillLimits{Since: now.AddDate(0, -1, 0), MaxVideos: 10})
	for _, id := range ids(keep) {
		if id == "nodatevideo" || id == "oldvideo111" {
			t.Fatalf("undated or old video kept: %v", ids(keep))
		}
	}

	// 60s at 8 Mbps is 60_000_000 bytes. Two fit in 130_000_000; the third does not.
	keep, drop = selectBackfill(cands, BackfillLimits{MaxBytes: 130_000_000})
	if !sameIDs(ids(keep), []string{"newvideo111", "midvideo111"}) {
		t.Fatalf("storage keep=%v drop=%v", ids(keep), ids(drop))
	}
	if !sameIDs(ids(drop), []string{"oldvideo111"}) {
		t.Fatalf("storage drop=%v", ids(drop))
	}

	huge := backfillCand("hugevideo11", newest+10, 3600)
	keep, drop = selectBackfill([]playlistCandidate{huge, cands[2], cands[1]}, BackfillLimits{MaxBytes: 100_000_000})
	if len(keep) != 0 {
		t.Fatalf("oversized newest video should stop the fill, keep=%v drop=%v", ids(keep), ids(drop))
	}
	if len(drop) != 3 {
		t.Fatalf("oversized fill drop=%v", ids(drop))
	}
}

func sameIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
