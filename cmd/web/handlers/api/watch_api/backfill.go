package watch_api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// signalText accepts a DataStar string or number for a limit field.
type signalText string

func (s *signalText) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*s = ""
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = signalText(strings.TrimSpace(v))
		return nil
	}
	*s = signalText(b)
	return nil
}

const (
	backfillMaxVideos = 5000
	backfillMaxGB     = 100_000
)

// backfillLimits is the parsed first-scan bound for a new follow.
type backfillLimits struct {
	Videos *int32
	Bytes  *int64
	Since  pgtype.Timestamptz
}

// parseBackfillLimits reads the add-follow form. Blank fields are unset.
// backfill false ignores the fields. now is the follow's creation time, so
// "1 month ago" stays fixed for the first scan.
func parseBackfillLimits(backfill bool, ageRaw, ageUnit, videosRaw, storageRaw, storageUnit string, now time.Time) (backfillLimits, error) {
	if !backfill {
		return backfillLimits{}, nil
	}
	var out backfillLimits
	videos, err := parseWholeLimit(videosRaw, "Last videos")
	if err != nil {
		return backfillLimits{}, err
	}
	if videos > 0 {
		if videos > backfillMaxVideos {
			return backfillLimits{}, fmt.Errorf("Last videos cannot be more than %d", backfillMaxVideos)
		}
		n := int32(videos)
		out.Videos = &n
	}
	bytes, err := parseStorageLimit(storageRaw, storageUnit)
	if err != nil {
		return backfillLimits{}, err
	}
	out.Bytes = bytes
	since, err := parseSinceLimit(ageRaw, ageUnit, now)
	if err != nil {
		return backfillLimits{}, err
	}
	out.Since = since
	return out, nil
}

func parseWholeLimit(raw, label string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a whole number of at least 1, or blank", label)
	}
	return n, nil
}

func parseStorageLimit(raw, unit string) (*int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("Storage must be greater than 0, or blank")
	}
	var scale float64
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "mb":
		scale = 1024 * 1024
	case "", "gb":
		scale = 1024 * 1024 * 1024
	default:
		return nil, fmt.Errorf("Storage unit must be MB or GB")
	}
	maxBytes := float64(backfillMaxGB) * 1024 * 1024 * 1024
	if n*scale > maxBytes || n*scale >= float64(math.MaxInt64) {
		return nil, fmt.Errorf("Storage cannot be more than %d GB", backfillMaxGB)
	}
	bytes := int64(n * scale)
	if bytes < 1 {
		return nil, fmt.Errorf("Storage must be greater than 0, or blank")
	}
	return &bytes, nil
}

func parseSinceLimit(raw, unit string, now time.Time) (pgtype.Timestamptz, error) {
	n, err := parseWholeLimit(raw, "Since")
	if err != nil || n == 0 {
		return pgtype.Timestamptz{}, err
	}
	unit = strings.ToLower(strings.TrimSpace(unit))
	if (unit == "years" || unit == "year") && n > 100 {
		return pgtype.Timestamptz{}, fmt.Errorf("Since cannot be more than 100 years")
	}
	var since time.Time
	switch unit {
	case "days", "day":
		since = now.AddDate(0, 0, -n)
	case "weeks", "week":
		since = now.AddDate(0, 0, -7*n)
	case "", "months", "month":
		since = now.AddDate(0, -n, 0)
	case "years", "year":
		since = now.AddDate(-n, 0, 0)
	default:
		return pgtype.Timestamptz{}, fmt.Errorf("Since must be in days, weeks, months, or years")
	}
	return pgtype.Timestamptz{Time: since, Valid: true}, nil
}
