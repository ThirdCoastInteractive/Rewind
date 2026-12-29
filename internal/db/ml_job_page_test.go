package db

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestMergeMLJobPageKeepsOpenSibling(t *testing.T) {
	running := &ListRecentMLJobsRow{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Kind: "transcribe", Status: "processing"}
	done := &ListRecentMLJobsRow{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}, Kind: "audio_events", Status: "succeeded"}
	again := &ListRecentMLJobsRow{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Kind: "transcribe", Status: "processing"}
	got := mergeMLJobPage([]*ListRecentMLJobsRow{running}, []*ListRecentMLJobsRow{again, done})
	if len(got) != 2 || got[0] != running || got[1] != done {
		t.Fatalf("merged %#v", got)
	}
}
