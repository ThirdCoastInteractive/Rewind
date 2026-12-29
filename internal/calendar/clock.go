package calendar

import "time"

// chicagoLoc is America/Chicago. A missing zone database falls back to CST.
func chicagoLoc() *time.Location {
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.FixedZone("CT", -6*3600)
	}
	return loc
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(chicagoLoc()).Format(time.RFC3339)
}

func sameMinute(a, b time.Time) bool {
	loc := chicagoLoc()
	aa, bb := a.In(loc).Truncate(time.Minute), b.In(loc).Truncate(time.Minute)
	return aa.Equal(bb)
}

// quotaReset is the next 02:00 America/Chicago, and day is the date that window opened.
func quotaReset(now time.Time) (day time.Time, reset time.Time) {
	loc := chicagoLoc()
	ct := now.In(loc)
	reset = time.Date(ct.Year(), ct.Month(), ct.Day(), 2, 0, 0, 0, loc)
	if !ct.Before(reset) {
		reset = reset.Add(24 * time.Hour)
	}
	start := reset.Add(-24 * time.Hour)
	day = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	return day, reset
}

func isoWeekday(t time.Time) int {
	w := int(t.In(chicagoLoc()).Weekday())
	if w == 0 {
		return 7
	}
	return w
}

func clockOn(day time.Time, hhmm string) time.Time {
	loc := chicagoLoc()
	day = day.In(loc)
	h, m, _ := parseClock(hhmm)
	return time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
}

func parseClock(v string) (int, int, int) {
	if v == "" {
		return 0, 0, 0
	}
	t, err := time.Parse("15:04:05", v)
	if err != nil {
		t, err = time.Parse("15:04", v)
		if err != nil {
			return 0, 0, 0
		}
	}
	return t.Hour(), t.Minute(), t.Second()
}

func formatClock(v string) string {
	h, m, _ := parseClock(v)
	return time.Date(0, 1, 1, h, m, 0, 0, time.UTC).Format("15:04:05")
}
