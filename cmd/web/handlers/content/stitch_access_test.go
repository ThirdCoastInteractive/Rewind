package content

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func stitchTestID(n byte) pgtype.UUID {
	var id pgtype.UUID
	id.Valid = true
	id.Bytes[15] = n
	return id
}

func stitchTestRow(n byte, updated time.Time) *db.ListStitchProjectsRow {
	return &db.ListStitchProjectsRow{
		ID:        stitchTestID(n),
		UpdatedAt: pgtype.Timestamptz{Time: updated, Valid: true},
		Title:     string(rune('A' + n)),
	}
}

func TestStitchOpenResponseStates(t *testing.T) {
	e := echo.New()
	open := func(rowExists bool, err error) (int, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodGet, "/stitch/project", nil), rec)
		if writeErr := stitchOpenResponse(c, rowExists, err); writeErr != nil {
			t.Fatal(writeErr)
		}
		return rec.Code, rec.Body.String()
	}
	code, body := open(false, pgx.ErrNoRows)
	if code != http.StatusNotFound || !strings.Contains(body, "missing") || strings.Contains(body, "stitch project not found") {
		t.Fatalf("missing row: %d %s", code, body)
	}
	code, body = open(true, stitch.ErrNotFound)
	if code != http.StatusNotFound || !strings.Contains(body, "do not have access") || strings.Contains(body, "missing") || strings.Contains(body, "stitch project not found") {
		t.Fatalf("view denied: %d %s", code, body)
	}
	code, body = open(true, echo.NewHTTPError(http.StatusNotFound, "stitch source unavailable"))
	if code != http.StatusNotFound || !strings.Contains(body, "stitch source unavailable") || strings.Contains(body, "stitch project not found") {
		t.Fatalf("source error: %d %s", code, body)
	}
	code, body = open(false, &pgconn.PgError{Code: "08006", Message: "connection refused at 10.0.0.1"})
	if code != http.StatusInternalServerError || !strings.Contains(body, "could not be loaded") || strings.Contains(body, "10.0.0.1") || strings.Contains(body, "stitch project not found") {
		t.Fatalf("database error: %d %s", code, body)
	}
	code, body = open(true, errors.New("clip abc is unavailable"))
	if code != http.StatusInternalServerError || !strings.Contains(body, "clip abc is unavailable") {
		t.Fatalf("safe detail: %d %s", code, body)
	}
}

func TestMergeStitchLibraryPage(t *testing.T) {
	now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	owned := []*db.ListStitchProjectsRow{
		stitchTestRow(2, now),
		stitchTestRow(4, now.Add(-time.Hour)),
	}
	shared := []*db.ListStitchProjectsRow{
		stitchTestRow(1, now.Add(time.Minute)),
		stitchTestRow(2, now),
		stitchTestRow(3, now.Add(-time.Minute)),
	}
	page, hasNext := mergeStitchLibraryPage(owned, shared, 0, 3)
	if !hasNext {
		t.Fatal("expected another page")
	}
	if len(page) != 3 {
		t.Fatalf("len %d", len(page))
	}
	want := []byte{1, 2, 3}
	for i, n := range want {
		if page[i].ID.Bytes[15] != n {
			t.Fatalf("index %d id %d", i, page[i].ID.Bytes[15])
		}
	}
	if page[1].Title != owned[0].Title {
		t.Fatal("owned row was replaced by the duplicate grant")
	}
	next, hasNext := mergeStitchLibraryPage(owned, shared, 3, 3)
	if hasNext || len(next) != 1 || next[0].ID.Bytes[15] != 4 {
		t.Fatalf("second page %+v hasNext %v", next, hasNext)
	}
}
