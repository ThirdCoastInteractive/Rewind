package analyzer

import (
	"testing"
	"time"
)

func TestVerdictInsufficientIsNotShown(t *testing.T) {
	now := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	thin := monthsWithUploads(now, 1, 10, 100)
	checks := Checks(thin, now, MinVerdictUploads)
	if len(checks) != 3 {
		t.Fatalf("%d checks", len(checks))
	}
	for _, check := range checks {
		if check.Status != "insufficient" {
			t.Fatalf("%+v", check)
		}
		if check.NOld >= MinVerdictUploads && check.NRecent >= MinVerdictUploads {
			t.Fatalf("threshold %+v", check)
		}
	}
	if len(VisibleVerdicts(checks)) != 0 {
		t.Fatal("insufficient checks rendered as verdicts")
	}
	for _, sig := range CheckSignals(checks) {
		if len(sig.Text) < 13 || sig.Text[:13] != "insufficient " {
			t.Fatalf("signal %q", sig.Text)
		}
	}
	if CheckStatus(checks) != "" {
		t.Fatal(CheckStatus(checks))
	}

	enough := monthsWithUploads(now, 2, 1000, 100)
	ok := Checks(enough, now, MinVerdictUploads)
	visible := VisibleVerdicts(ok)
	if len(visible) == 0 {
		t.Fatalf("no ok check %+v", ok)
	}
	for _, check := range visible {
		if check.Status != "ok" || check.Verdict != "Declining" || check.Confidence < 1 || check.Confidence > 5 {
			t.Fatalf("%+v", check)
		}
	}
	if CheckStatus(ok) != "dying" {
		t.Fatal(CheckStatus(ok))
	}
}

func monthsWithUploads(now time.Time, perMonth int, oldViews, recentViews int64) []MonthPoint {
	current := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	start := current.AddDate(0, -12, 0)
	out := make([]MonthPoint, 0, 12)
	for i := 0; i < 12; i++ {
		month := start.AddDate(0, i, 0)
		views := oldViews
		if !month.Before(current.AddDate(0, -6, 0)) {
			views = recentViews
		}
		out = append(out, MonthPoint{
			Month:       month.Format("2006-01"),
			Uploads:     int64(perMonth),
			LongUploads: int64(perMonth),
			LongViews:   views,
			HasViews:    true,
		})
	}
	return out
}
