package content

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/calendar"
)

func TestPlaceCalendarBlocksSharesLanes(t *testing.T) {
	loc := chicagoLoc()
	day := time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
	at := func(h, m int) time.Time {
		return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
	}
	out := placeCalendarBlocks([]timedBlock{
		{at: at(9, 0), block: templates.CalendarBlock{Title: "A"}},
		{at: at(9, 15), block: templates.CalendarBlock{Title: "B"}},
		{at: at(11, 0), block: templates.CalendarBlock{Title: "C"}},
	}, "/calendar?view=day", 4, false)
	if len(out) != 3 {
		t.Fatalf("blocks: got %d", len(out))
	}
	byTitle := map[string]string{}
	for _, block := range out {
		byTitle[block.Title] = block.Style
	}
	if !strings.Contains(byTitle["A"], "top:37.5000%") || !strings.Contains(byTitle["A"], "left:0.4000%") {
		t.Fatalf("A style: %s", byTitle["A"])
	}
	if !strings.Contains(byTitle["B"], "left:50.4000%") {
		t.Fatalf("B style: %s", byTitle["B"])
	}
	if !strings.Contains(byTitle["C"], "top:45.8333%") || !strings.Contains(byTitle["C"], "width:99.2000%") {
		t.Fatalf("C style: %s", byTitle["C"])
	}
}

func TestPlaceCalendarBlocksPacksDensePile(t *testing.T) {
	loc := chicagoLoc()
	day := time.Date(2026, 11, 3, 0, 0, 0, 0, loc)
	rows := make([]timedBlock, 0, 8)
	for i := 0; i < 8; i++ {
		rows = append(rows, timedBlock{
			at:    day.Add(14*time.Hour + time.Duration(i)*time.Minute),
			block: templates.CalendarBlock{Title: "E" + strconv.Itoa(i)},
		})
	}
	out := placeCalendarBlocks(rows, "/calendar?view=day&date=2026-11-03", 3, false)
	more := 0
	narrow := 0
	for _, block := range out {
		if block.MoreHref != "" {
			more++
			if block.Title != "3 more" && block.Title != "4 more" && block.Title != "2 more" && block.Title != "5 more" {
				t.Fatalf("more label: %s", block.Title)
			}
		}
		if strings.Contains(block.Style, "width:2.") {
			narrow++
		}
	}
	if more != 1 || narrow != 0 {
		t.Fatalf("more=%d narrow=%d blocks=%d", more, narrow, len(out))
	}
}

func TestAirBandsSplitOvernight(t *testing.T) {
	loc := chicagoLoc()
	start := time.Date(2026, 11, 3, 20, 0, 0, 0, loc)
	end := time.Date(2026, 11, 4, 7, 0, 0, 0, loc)
	ev := calendar.AirEvent{
		Show:      "Kino Casino",
		Start:     start.Format(time.RFC3339),
		EndLatest: end.Format(time.RFC3339),
	}
	tuesday := airBands(start, []calendar.AirEvent{ev})
	if len(tuesday) != 1 || !strings.Contains(tuesday[0].Style, "top:83.3333%") || !strings.Contains(tuesday[0].Style, "height:16.6667%") {
		t.Fatalf("tuesday: %+v", tuesday)
	}
	wednesday := airBands(start.AddDate(0, 0, 1), []calendar.AirEvent{ev})
	if len(wednesday) != 1 || !strings.Contains(wednesday[0].Style, "top:0.0000%") || !strings.Contains(wednesday[0].Style, "height:29.1667%") {
		t.Fatalf("wednesday: %+v", wednesday)
	}
}

func TestCalendarWeekLabelUsesThursdayMonth(t *testing.T) {
	loc := chicagoLoc()
	// Monday Nov 2 2026 belongs to November. Monday Dec 28 2026 belongs to December
	// because Thursday is Dec 31.
	nov := calendarLabel("week", time.Date(2026, 11, 2, 0, 0, 0, 0, loc))
	if nov != "November 2026" {
		t.Fatalf("november week: %s", nov)
	}
	dec := calendarLabel("week", time.Date(2026, 12, 28, 0, 0, 0, 0, loc))
	if dec != "December 2026" {
		t.Fatalf("december week: %s", dec)
	}
}
