package db

import (
	"strings"
	"testing"
)

func TestFaceKNNQueriesUseIterativeIndexScan(t *testing.T) {
	for _, name := range []string{"FacePersonCandidates", "FaceSupportCount"} {
		sql, err := NamedQuery(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, needle := range []string{
			"MATERIALIZED",
			"hnsw.iterative_scan",
			"strict_order",
			"hnsw.ef_search",
			"set_id = ANY",
			"ORDER BY f.embedding <=>",
			"sqlc.arg(match_limit)",
		} {
			if !strings.Contains(sql, needle) {
				t.Fatalf("%s must keep %q so the HNSW scan can finish the limit:\n%s", name, needle, sql)
			}
		}
	}
	support, err := NamedQuery("FaceSupportCount")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(support, "f.person_id IS NULL") || !strings.Contains(support, "f.assignment = 'unassigned'") {
		t.Fatal("support count must stay on unassigned faces")
	}
}
