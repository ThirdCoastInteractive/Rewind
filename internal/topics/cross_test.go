package topics

import "testing"

func TestPickCrossClipsAlternatesSources(t *testing.T) {
	in := []CrossClip{
		{VideoID: "a1", ChannelKey: "ben", Start: 10, End: 28, Title: "one"},
		{VideoID: "a1", ChannelKey: "ben", Start: 40, End: 55, Title: "dup"},
		{VideoID: "a2", ChannelKey: "ben", Start: 10, End: 22, Title: "two"},
		{VideoID: "b1", ChannelKey: "ross", Start: 8, End: 20, Title: "council"},
		{VideoID: "c1", ChannelKey: "berwyn", Start: 12, End: 30, Title: "dais"},
		{VideoID: "short", ChannelKey: "x", Start: 1, End: 3, Title: "too short"},
	}
	got := PickCrossClips(in, 4)
	if len(got) != 4 {
		t.Fatalf("len %d", len(got))
	}
	if got[0].VideoID != "a1" || got[1].VideoID != "b1" || got[2].VideoID != "c1" || got[3].VideoID != "a2" {
		t.Fatalf("order %s %s %s %s", got[0].VideoID, got[1].VideoID, got[2].VideoID, got[3].VideoID)
	}
}

func TestPickCrossClipsNeedsTwoVideos(t *testing.T) {
	got := PickCrossClips([]CrossClip{
		{VideoID: "a", ChannelKey: "ben", Start: 10, End: 20},
		{VideoID: "a", ChannelKey: "ben", Start: 30, End: 42},
	}, 6)
	if got != nil {
		t.Fatalf("single video should not be a cross-video track: %+v", got)
	}
}
