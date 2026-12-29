package stitch

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCaptionStylePositionPresenceSurvivesJSONRoundTrip(t *testing.T) {
	style := CaptionStyle{X: 0, Y: 0, PositionSet: false}
	raw, err := json.Marshal(style)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"position_set":false`) {
		t.Fatalf("false position marker omitted from public JSON: %s", raw)
	}
	var roundTrip CaptionStyle
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.PositionSet || roundTrip.X != 0 || roundTrip.Y != 0 {
		t.Fatalf("position style changed across JSON round-trip: %+v", roundTrip)
	}
}
