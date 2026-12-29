package db

import (
	"strings"
	"testing"
)

// SearchTranscripts binds page_offset/page_limit before phrase_texts.
// Both arms must LIMIT before ts_rank_cd so a common phrase does not rank every hit.
func TestSearchTranscriptsLimitBeforeRank(t *testing.T) {
	sql := strings.ToLower(searchTranscripts)
	if strings.Contains(sql, "count(*) over") {
		t.Fatal("COUNT(*) OVER() forces every hit to be counted before LIMIT")
	}
	// sqlc binds page_offset/page_limit as $10/$11 after the preceding
	// optional filters and phrase_texts parameter.
	if strings.Count(sql, "limit $11 offset $10") != 2 {
		t.Fatal("tsquery and phrase arms must each LIMIT page_limit before page_offset")
	}
	limitAt := strings.LastIndex(sql, "limit $11 offset $10")
	rankAt := strings.LastIndex(sql, "ts_rank_cd")
	if limitAt < 0 || rankAt < 0 || rankAt < limitAt {
		t.Fatalf("LIMIT must bound candidates before ts_rank_cd; limit=%d rank=%d", limitAt, rankAt)
	}
	if !strings.Contains(sql, "search @@") {
		t.Fatal("tsquery arm must match video_transcripts.search with @@")
	}
	if !strings.Contains(sql, "cross join lateral") {
		t.Fatal("unused phrase or tsquery arm must be a gated lateral, not a scan of every transcript")
	}
}
