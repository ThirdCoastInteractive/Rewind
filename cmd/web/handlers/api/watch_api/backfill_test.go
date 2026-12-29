package watch_api

import (
	"testing"
	"time"
)

func TestParseBackfillLimits(t *testing.T) {
	now := time.Date(2026, 10, 28, 15, 0, 0, 0, time.UTC)
	off, err := parseBackfillLimits(false, "1", "months", "10", "5", "gb", now)
	if err != nil || off.Videos != nil || off.Bytes != nil || off.Since.Valid {
		t.Fatalf("unchecked follow stored limits: %+v %v", off, err)
	}

	blank, err := parseBackfillLimits(true, "", "months", "", "", "gb", now)
	if err != nil || blank.Videos != nil || blank.Bytes != nil || blank.Since.Valid {
		t.Fatalf("blank limits = whole catalog: %+v %v", blank, err)
	}

	got, err := parseBackfillLimits(true, "1", "months", "25", "1.5", "gb", now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Videos == nil || *got.Videos != 25 {
		t.Fatalf("videos %+v", got.Videos)
	}
	wantBytes := int64(1.5 * 1024 * 1024 * 1024)
	if got.Bytes == nil || *got.Bytes != wantBytes {
		t.Fatalf("bytes %v want %d", got.Bytes, wantBytes)
	}
	if !got.Since.Valid || !got.Since.Time.Equal(now.AddDate(0, -1, 0)) {
		t.Fatalf("since %v", got.Since.Time)
	}

	if _, err = parseBackfillLimits(true, "0", "days", "", "", "gb", now); err == nil {
		t.Fatal("zero since was accepted")
	}
	if _, err = parseBackfillLimits(true, "", "months", "1.5", "", "gb", now); err == nil {
		t.Fatal("fractional video count was accepted")
	}
	if _, err = parseBackfillLimits(true, "", "months", "5001", "", "gb", now); err == nil {
		t.Fatal("video count above the catalog cap was accepted")
	}
	if _, err = parseBackfillLimits(true, "", "months", "", "100001", "gb", now); err == nil {
		t.Fatal("storage above 100000 GB was accepted")
	}
	if _, err = parseBackfillLimits(true, "", "months", "", "102400001", "mb", now); err == nil {
		t.Fatal("storage above 100000 GB in MB was accepted")
	}
	atCap, err := parseBackfillLimits(true, "", "months", "", "100000", "gb", now)
	if err != nil || atCap.Bytes == nil || *atCap.Bytes != 100_000*(1024*1024*1024) {
		t.Fatalf("100000 GB should be the cap: %+v %v", atCap.Bytes, err)
	}
}
