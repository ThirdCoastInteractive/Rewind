package calendar

import (
	"strings"
	"time"
)

// Expand returns occurrence instants in [from, to) for an RFC 5545 subset.
// filter may add window_start, window_end, and interval_min for a stepped daytime window.
func Expand(rule string, filter map[string]any, from, to time.Time) []time.Time {
	loc := chicagoLoc()
	from, to = from.In(loc), to.In(loc)
	if !to.After(from) {
		return nil
	}
	parts := map[string]string{}
	for _, raw := range strings.Split(rule, ";") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		k, v, ok := strings.Cut(raw, "=")
		if !ok {
			continue
		}
		parts[strings.ToUpper(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	freq := parts["FREQ"]
	if freq == "" {
		freq = "WEEKLY"
	}
	days := parseByDay(parts["BYDAY"])
	hours := parseInts(parts["BYHOUR"])
	minutes := parseInts(parts["BYMINUTE"])
	if len(minutes) == 0 {
		minutes = []int{0}
	}
	if len(hours) == 0 && windowStep(filter) == 0 {
		hours = []int{0}
	}
	step := windowStep(filter)
	wStart, wEnd := windowClock(filter, "window_start"), windowClock(filter, "window_end")
	var until time.Time
	if raw := parts["UNTIL"]; raw != "" {
		until, _ = time.Parse("20060102T150405Z", raw)
	}
	count := 0
	if raw := parts["COUNT"]; raw != "" {
		for _, c := range raw {
			if c < '0' || c > '9' {
				count = 0
				break
			}
			count = count*10 + int(c-'0')
		}
	}
	interval := 1
	if raw := parts["INTERVAL"]; raw != "" {
		interval = 0
		for _, c := range raw {
			if c < '0' || c > '9' {
				interval = 1
				break
			}
			interval = interval*10 + int(c-'0')
		}
		if interval < 1 {
			interval = 1
		}
	}
	var out []time.Time
	startDay := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	for day := startDay; day.Before(to); day = day.AddDate(0, 0, 1) {
		if !dayAllowed(day, freq, days, interval, startDay) {
			continue
		}
		var times []time.Time
		if step > 0 && wStart != "" {
			cur := clockOn(day, wStart)
			end := clockOn(day, wEnd)
			for !cur.After(end) {
				times = append(times, cur)
				cur = cur.Add(time.Duration(step) * time.Minute)
			}
		} else {
			for _, h := range hours {
				for _, m := range minutes {
					times = append(times, time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc))
				}
			}
		}
		for _, t := range times {
			if t.Before(from) || !t.Before(to) {
				continue
			}
			if !until.IsZero() && t.After(until) {
				continue
			}
			out = append(out, t)
			if count > 0 && len(out) >= count {
				return out
			}
		}
	}
	return out
}

func dayAllowed(day time.Time, freq string, days []int, interval int, origin time.Time) bool {
	iso := isoWeekday(day)
	if freq == "DAILY" {
		if len(days) > 0 && !containsInt(days, iso) {
			return false
		}
		if interval <= 1 {
			return true
		}
		return int(day.Sub(origin).Hours()/24)%interval == 0
	}
	if len(days) > 0 && !containsInt(days, iso) {
		return false
	}
	if len(days) == 0 && iso != isoWeekday(origin) && freq == "WEEKLY" {
		return false
	}
	if interval <= 1 {
		return true
	}
	_, w1 := day.ISOWeek()
	_, w0 := origin.ISOWeek()
	return (w1-w0)%interval == 0
}

func parseByDay(raw string) []int {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []int
	for _, part := range strings.Split(raw, ",") {
		switch strings.ToUpper(strings.TrimSpace(part)) {
		case "MO":
			out = append(out, 1)
		case "TU":
			out = append(out, 2)
		case "WE":
			out = append(out, 3)
		case "TH":
			out = append(out, 4)
		case "FR":
			out = append(out, 5)
		case "SA":
			out = append(out, 6)
		case "SU":
			out = append(out, 7)
		}
	}
	return out
}

func parseInts(raw string) []int {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []int
	for _, part := range strings.Split(raw, ",") {
		n := 0
		ok := false
		for _, c := range strings.TrimSpace(part) {
			if c < '0' || c > '9' {
				ok = false
				break
			}
			ok = true
			n = n*10 + int(c-'0')
		}
		if ok {
			out = append(out, n)
		}
	}
	return out
}

func containsInt(xs []int, n int) bool {
	for _, x := range xs {
		if x == n {
			return true
		}
	}
	return false
}

func windowStep(filter map[string]any) int {
	if filter == nil {
		return 0
	}
	switch v := filter["interval_min"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func windowClock(filter map[string]any, key string) string {
	if filter == nil {
		return ""
	}
	s, _ := filter[key].(string)
	return s
}

// OverlapFraction is the shared span divided by the shorter span.
func OverlapFraction(a0, a1, b0, b1 float64) float64 {
	if a1 <= a0 || b1 <= b0 {
		return 0
	}
	lo := a0
	if b0 > lo {
		lo = b0
	}
	hi := a1
	if b1 < hi {
		hi = b1
	}
	if hi <= lo {
		return 0
	}
	shorter := a1 - a0
	if b1-b0 < shorter {
		shorter = b1 - b0
	}
	return (hi - lo) / shorter
}

// SuppressCadence drops generic slots that share a minute with a series occurrence.
func SuppressCadence(slots []OpenSlot, taken []time.Time) []OpenSlot {
	out := make([]OpenSlot, 0, len(slots))
	for _, slot := range slots {
		if slot.Kind == "series" {
			out = append(out, slot)
			continue
		}
		skip := false
		for _, t := range taken {
			if sameMinute(slot.at, t) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, slot)
		}
	}
	return out
}
