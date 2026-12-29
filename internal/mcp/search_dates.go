package mcp

import (
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func parseOptionalUploadDate(field, raw string) (pgtype.Date, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pgtype.Date{}, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return pgtype.Date{}, fmt.Errorf("%s must be YYYY-MM-DD", field)
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

func parseUploadDateBounds(fromRaw, toRaw string) (pgtype.Date, pgtype.Date, error) {
	from, err := parseOptionalUploadDate("date_from", fromRaw)
	if err != nil {
		return pgtype.Date{}, pgtype.Date{}, err
	}
	to, err := parseOptionalUploadDate("date_to", toRaw)
	if err != nil {
		return pgtype.Date{}, pgtype.Date{}, err
	}
	return from, to, nil
}

// publishedDateType selects videos.upload_date. Nil when both bounds are empty
// so the SQL filter is omitted.
func publishedDateType(from, to pgtype.Date) *string {
	if !from.Valid && !to.Valid {
		return nil
	}
	kind := "published"
	return &kind
}

// formatUploadDate renders videos.upload_date as YYYY-MM-DD, or nil when unset.
func formatUploadDate(d pgtype.Date) any {
	if !d.Valid {
		return nil
	}
	t := d.Time
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

// uploadDateAllowed reports whether an upload date is inside an inclusive
// YYYY-MM-DD range. An empty bound is omitted. A missing upload date is kept
// only when both bounds are empty, matching `upload_date >= from AND upload_date <= to`.
func uploadDateAllowed(d, from, to pgtype.Date) bool {
	if !from.Valid && !to.Valid {
		return true
	}
	if !d.Valid {
		return false
	}
	day := dateOnly(d.Time)
	if from.Valid && day.Before(dateOnly(from.Time)) {
		return false
	}
	if to.Valid && day.After(dateOnly(to.Time)) {
		return false
	}
	return true
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
