package video_api

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPurgeCutoff(t *testing.T) {
	now := time.Date(2026, 10, 4, 15, 4, 0, 0, time.UTC)
	got, err := purgeCutoff(now, 10, "days")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 9, 24, 15, 4, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("days cutoff %s, want %s", got, want)
	}
	got, err = purgeCutoff(now, 6, "months")
	if err != nil {
		t.Fatal(err)
	}
	want = time.Date(2026, 4, 4, 15, 4, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("months cutoff %s, want %s", got, want)
	}
	// Go normalizes Jan 31 minus one month onto March 2 or 3 in non-leap years.
	// A later cutoff keeps more videos, which is the safe direction.
	leapEdge := time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC)
	got, err = purgeCutoff(leapEdge, 1, "months")
	if err != nil {
		t.Fatal(err)
	}
	if got.Before(time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("month normalization moved backward past February: %s", got)
	}

	if _, err := purgeCutoff(now, 0, "days"); err == nil {
		t.Fatal("expected amount 0 to fail")
	}
	if _, err := purgeCutoff(now, 3651, "days"); err == nil {
		t.Fatal("expected 3651 days to fail")
	}
	if _, err := purgeCutoff(now, 241, "months"); err == nil {
		t.Fatal("expected 241 months to fail")
	}
	if _, err := purgeCutoff(now, 1, "weeks"); err == nil {
		t.Fatal("expected unknown unit to fail")
	}
}

func TestParsePurgeAmount(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{`6`, 6, true},
		{`6.0`, 6, true},
		{`"12"`, 12, true},
		{`" 3 "`, 3, true},
		{`0`, 0, true},
		{`6.5`, 0, false},
		{`""`, 0, false},
		{`null`, 0, false},
		{`"nope"`, 0, false},
	}
	for _, tc := range cases {
		got, err := parsePurgeAmount(json.RawMessage(tc.raw))
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("%s: got %d err %v, want %d", tc.raw, got, err, tc.want)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: expected error, got %d", tc.raw, got)
		}
	}
	if _, err := parsePurgeAmount(nil); err == nil {
		t.Fatal("expected empty amount to fail")
	}
}

func TestPlanPurgeBasis(t *testing.T) {
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	sig := purgeSignals{PurgeAmount: json.RawMessage(`30`), PurgeUnit: "days", PurgeBasis: "archived"}
	plan, err := planPurge(sig, now)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Cutoff.Equal(now.AddDate(0, 0, -30)) {
		t.Fatalf("cutoff %s", plan.Cutoff)
	}
	if plan.UploadedBefore.Time.Format("2006-01-02") != "2026-09-04" {
		t.Fatalf("upload date %s", plan.UploadedBefore.Time)
	}
	sig.PurgeBasis = "published"
	if _, err := planPurge(sig, now); err == nil {
		t.Fatal("expected published basis to fail")
	}
}
