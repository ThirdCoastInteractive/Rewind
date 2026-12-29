package analyzer

import (
	"math"
	"time"

	"thirdcoast.systems/rewind/internal/analyze"
)

// MinVerdictUploads is the smallest sample in each comparison window.
// A check under it returns status insufficient and is not a verdict.
const MinVerdictUploads = 10

// VerdictCheck is one comparison of the previous 6 finished months
// with the 6 months before those.
type VerdictCheck struct {
	Status     string `json:"status"`
	Verdict    string `json:"verdict,omitempty"`
	Sentence   string `json:"sentence"`
	Category   string `json:"category"`
	NOld       int    `json:"n_old"`
	NRecent    int    `json:"n_recent"`
	Confidence int    `json:"confidence,omitempty"`
}

// Checks scores long-form, shorts, and all uploads. minEach below 1 uses
// MinVerdictUploads. The current month is left out of both windows.
func Checks(months []MonthPoint, now time.Time, minEach int) []VerdictCheck {
	if minEach < 1 {
		minEach = MinVerdictUploads
	}
	current := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	recentStart := current.AddDate(0, -6, 0)
	oldStart := current.AddDate(0, -12, 0)
	by := map[string]MonthPoint{}
	for _, month := range months {
		by[month.Month] = month
	}
	return []VerdictCheck{
		checkWindow("long-form", by, oldStart, recentStart, current, minEach, true),
		checkWindow("shorts", by, oldStart, recentStart, current, minEach, false),
		checkWindow("uploads", by, oldStart, recentStart, current, minEach, false),
	}
}

// VisibleVerdicts drops checks the UI must not render as verdicts.
func VisibleVerdicts(checks []VerdictCheck) []VerdictCheck {
	out := make([]VerdictCheck, 0, len(checks))
	for _, check := range checks {
		if check.Status == "ok" {
			out = append(out, check)
		}
	}
	return out
}

// CheckSignals maps checks onto the existing signal list.
// Insufficient checks keep the "insufficient " prefix so the page
// can file them under hidden checks instead of rendering a verdict.
func CheckSignals(checks []VerdictCheck) []analyze.Signal {
	out := make([]analyze.Signal, 0, len(checks))
	for _, check := range checks {
		text := check.Sentence
		level := "info"
		if check.Status != "ok" {
			if len(text) < 13 || text[:13] != "insufficient " {
				text = "insufficient " + text
			}
		} else {
			switch check.Verdict {
			case "Declining":
				level = "bad"
			case "Flat":
				level = "warning"
			}
		}
		out = append(out, analyze.Signal{Level: level, Format: check.Category, Text: text})
	}
	return out
}

// CheckStatus is empty when no check cleared the threshold.
// Declining wins over any other ok check.
func CheckStatus(checks []VerdictCheck) string {
	status := ""
	for _, check := range checks {
		if check.Status != "ok" {
			continue
		}
		if check.Verdict == "Declining" {
			return "dying"
		}
		if status == "" {
			status = "fine"
		}
	}
	return status
}

func checkWindow(category string, months map[string]MonthPoint, oldStart, recentStart, recentEnd time.Time, minEach int, long bool) VerdictCheck {
	oldN, oldViews := sumWindow(months, oldStart, recentStart, long, category == "uploads")
	recentN, recentViews := sumWindow(months, recentStart, recentEnd, long, category == "uploads")
	check := VerdictCheck{
		Status:   "insufficient",
		Category: category,
		NOld:     oldN,
		NRecent:  recentN,
		Sentence: "needs " + itoa(int64(minEach)) + " uploads in each window, have " + itoa(int64(oldN)) + " then " + itoa(int64(recentN)),
	}
	if oldN < minEach || recentN < minEach {
		return check
	}
	ratio, ok := viewRatio(recentViews, oldViews)
	if !ok {
		ratio, ok = viewRatio(int64(recentN), int64(oldN))
	}
	if !ok {
		check.Sentence = "needs a baseline in both windows, have " + itoa(int64(oldN)) + " then " + itoa(int64(recentN))
		return check
	}
	verdict := "Flat"
	switch {
	case ratio < 0.85:
		verdict = "Declining"
	case ratio > 1.15:
		verdict = "Growing"
	}
	check.Status = "ok"
	check.Verdict = verdict
	check.Confidence = confidence(oldN, recentN, ratio)
	check.Sentence = verdict + " " + category + ": " + itoa(int64(oldN)) + " uploads then " + itoa(int64(recentN))
	return check
}

func sumWindow(months map[string]MonthPoint, start, end time.Time, long, all bool) (int, int64) {
	var n int
	var views int64
	for t := start; t.Before(end); t = t.AddDate(0, 1, 0) {
		point, ok := months[t.Format("2006-01")]
		if !ok {
			continue
		}
		switch {
		case all:
			n += int(point.Uploads)
			views += point.LongViews + point.ShortViews
		case long:
			n += int(point.LongUploads)
			views += point.LongViews
		default:
			n += int(point.ShortUploads)
			views += point.ShortViews
		}
	}
	return n, views
}

func viewRatio(recent, old int64) (float64, bool) {
	if old <= 0 {
		return 0, false
	}
	return float64(recent) / float64(old), true
}

func confidence(nOld, nRecent int, ratio float64) int {
	n := nOld
	if nRecent < n {
		n = nRecent
	}
	sample := 1
	switch {
	case n >= 160:
		sample = 5
	case n >= 80:
		sample = 4
	case n >= 40:
		sample = 3
	case n >= 20:
		sample = 2
	}
	effect := math.Abs(ratio - 1)
	ev := 1
	switch {
	case effect >= 0.75:
		ev = 5
	case effect >= 0.5:
		ev = 4
	case effect >= 0.25:
		ev = 3
	case effect >= 0.1:
		ev = 2
	}
	if ev < sample {
		return ev
	}
	return sample
}
