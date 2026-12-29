package calendar

import (
	"testing"
	"time"
)

func TestExpandFridaySix(t *testing.T) {
	loc := chicagoLoc()
	from := time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
	to := from.Add(14 * 24 * time.Hour)
	got := Expand("FREQ=WEEKLY;BYDAY=FR;BYHOUR=18;BYMINUTE=0", nil, from, to)
	if len(got) != 2 {
		t.Fatalf("fridays=%d %#v", len(got), got)
	}
	if got[0].Weekday() != time.Friday || got[0].Hour() != 18 || got[0].In(loc).Day() != 6 {
		t.Fatalf("first=%s", got[0])
	}
	if got[1].In(loc).Day() != 13 {
		t.Fatalf("second=%s", got[1])
	}
}

func TestExpandShortWindow(t *testing.T) {
	loc := chicagoLoc()
	from := time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
	to := from.Add(24 * time.Hour)
	filter := map[string]any{"window_start": "08:00", "window_end": "23:00", "interval_min": float64(90)}
	got := Expand("FREQ=WEEKLY;BYDAY=TU,TH,SA,SU", filter, from, to)
	if len(got) == 0 || got[0].Hour() != 8 {
		t.Fatalf("window=%#v", got)
	}
	if !got[len(got)-1].Equal(time.Date(2026, 11, 3, 23, 0, 0, 0, loc)) {
		t.Fatalf("end=%s", got[len(got)-1])
	}
}

func TestOverlapFraction(t *testing.T) {
	if OverlapFraction(0, 10, 5, 15) < 0.5 {
		t.Fatal("expected half overlap")
	}
	if OverlapFraction(0, 10, 10, 20) != 0 {
		t.Fatal("touching ranges do not overlap")
	}
}

func TestQuotaReset(t *testing.T) {
	loc := chicagoLoc()
	now := time.Date(2026, 11, 3, 15, 0, 0, 0, loc)
	_, reset := quotaReset(now)
	want := time.Date(2026, 11, 4, 2, 0, 0, 0, loc)
	if !reset.Equal(want) {
		t.Fatalf("reset=%s", reset)
	}
	early := time.Date(2026, 11, 3, 1, 0, 0, 0, loc)
	_, reset = quotaReset(early)
	if !reset.Equal(time.Date(2026, 11, 3, 2, 0, 0, 0, loc)) {
		t.Fatalf("early reset=%s", reset)
	}
}

func TestSuppressCadence(t *testing.T) {
	at := time.Date(2026, 11, 6, 18, 0, 0, 0, chicagoLoc())
	slots := []OpenSlot{{Kind: "long", at: at}, {Kind: "long", at: at.Add(3 * time.Hour)}}
	got := SuppressCadence(slots, []time.Time{at})
	if len(got) != 1 || !got[0].at.Equal(at.Add(3*time.Hour)) {
		t.Fatalf("%#v", got)
	}
}
