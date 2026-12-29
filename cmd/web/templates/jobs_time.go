package templates

import (
	"time"
	_ "time/tzdata"
)

// archiveLocation is America/Chicago, the zone this archive displays.
func archiveLocation() *time.Location {
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.FixedZone("CST", -6*60*60)
	}
	return loc
}

// archiveTimeLabel renders a clock time with its zone abbreviation, e.g. "Oct 16 · 5:47 PM CDT".
func archiveTimeLabel(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(archiveLocation()).Format("Jan 2 · 3:04 PM MST")
}

// archiveTimeTitle is the absolute tooltip, including the zone name.
func archiveTimeTitle(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(archiveLocation()).Format("Monday, Jan 2, 2006, 3:04:05 PM MST")
}
