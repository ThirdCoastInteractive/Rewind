package main

import (
	"testing"

	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/deadzone"
)

func TestEventsOutsideClipsAndDrops(t *testing.T) {
	t.Parallel()
	zones := []deadzone.Span{{Start: 10, End: 20}}
	got := eventsOutside([]audioevents.Event{
		{Start: 12, End: 18, Kind: "laughter"},
		{Start: 8, End: 14, Kind: "applause"},
		{Start: 0, End: 5, Kind: "speech"},
	}, zones)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0].Kind != "applause" || got[0].Start != 8 || got[0].End != 10 {
		t.Fatalf("%+v", got[0])
	}
	if got[1].Kind != "speech" || got[1].Start != 0 || got[1].End != 5 {
		t.Fatalf("%+v", got[1])
	}
	if same := eventsOutside(got, nil); len(same) != 2 {
		t.Fatalf("%+v", same)
	}
}
