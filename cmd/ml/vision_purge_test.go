package main

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestFaceSourcePurging(t *testing.T) {
	guard := &pgconn.PgError{Code: "23514", ConstraintName: "storage_video_purge_claimed"}
	if !faceSourcePurging(fmt.Errorf("record asset check: %w", guard)) {
		t.Fatal("wrapped purge guard should skip the video")
	}
	if faceSourcePurging(&pgconn.PgError{Code: "23514", ConstraintName: "other"}) ||
		faceSourcePurging(&pgconn.PgError{Code: "23503", ConstraintName: guard.ConstraintName}) ||
		faceSourcePurging(fmt.Errorf("storage_video_purge_claimed")) {
		t.Fatal("unrelated failures must still stop the batch")
	}
}
