package content

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestDecodeStitchLibraryCursor(t *testing.T) {
	stamp := time.Date(2026, 10, 22, 12, 34, 56, 789, time.UTC)
	id := "123e4567-e89b-12d3-a456-426614174000"
	raw := base64.StdEncoding.EncodeToString([]byte(stamp.Format(time.RFC3339Nano) + "|" + id))
	at, gotID, err := decodeStitchLibraryCursor(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !at.Valid || !at.Time.Equal(stamp) {
		t.Fatalf("timestamp = %v, want %v", at, stamp)
	}
	var wantID pgtype.UUID
	if err := wantID.Scan(id); err != nil {
		t.Fatal(err)
	}
	if !gotID.Valid || gotID != wantID {
		t.Fatalf("id = %v, want %v", gotID, wantID)
	}
	if _, _, err := decodeStitchLibraryCursor("not-base64!"); err == nil {
		t.Fatal("expected malformed cursor to fail")
	}
}
