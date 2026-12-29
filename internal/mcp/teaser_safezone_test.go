package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestSafeZoneGeometryIsItsOwnIssue(t *testing.T) {
	zone := formatTeaserSafeZone(stitch.SafeReport{OK: false, Shots: []stitch.SafeHit{{
		ShotIndex: 2,
		Start:     1,
		End:       4,
		OK:        false,
		Problems:  []stitch.SafeProblem{{Layer: "caption", Kind: "bottom", Box: [4]float64{10, 20, 30, 40}}},
	}}}, false)
	issues := safeZoneGeometryIssues(zone)
	if len(issues) != 1 || issues[0]["kind"] != "safe_zone" || issues[0]["severity"] != "error" {
		t.Fatalf("issues %#v", issues)
	}
	if issues[0]["message"] != "caption enters the bottom no-go" || issues[0]["action"] == "" {
		t.Fatalf("issue %#v", issues[0])
	}
	all := append([]map[string]any{{"kind": "timing", "severity": "warning", "message": "long"}}, issues...)
	if teaserStructureStatus(all) != "passed" {
		t.Fatal("geometry marked structure failed")
	}
	all = append(all, map[string]any{"kind": "media", "severity": "error", "message": "missing"})
	if teaserStructureStatus(all) != "failed" {
		t.Fatal("structural error was ignored")
	}
}

func TestCheckTeaserSafeZoneFlag(t *testing.T) {
	var a checkTeaserArgs
	if err := json.Unmarshal([]byte(`{"project_id":"x","safe_zone":true}`), &a); err != nil || !a.SafeZone {
		t.Fatalf("flag: %v %+v", err, a)
	}
	a = checkTeaserArgs{}
	if err := json.Unmarshal([]byte(`{"project_id":"x"}`), &a); err != nil || a.SafeZone {
		t.Fatalf("default: %v %+v", err, a)
	}
}

func TestFormatTeaserSafeZoneFacesDoNotFail(t *testing.T) {
	unchecked := formatTeaserSafeZone(stitch.SafeReport{OK: false, Shots: []stitch.SafeHit{{ShotIndex: 0, Start: 0, End: 4, OK: true}}}, false)
	if unchecked["ok"] != true || !containsString(unchecked["warnings"].([]string), "faces_unchecked") {
		t.Fatalf("faces_unchecked made ok false: %#v", unchecked)
	}
	bad := formatTeaserSafeZone(stitch.SafeReport{OK: false, Shots: []stitch.SafeHit{{
		ShotIndex: 1,
		Start:     1.5,
		End:       3,
		OK:        false,
		Problems:  []stitch.SafeProblem{{Layer: "caption", Kind: "outside", Box: [4]float64{0, 1, 2, 3}}},
	}}}, false)
	if bad["ok"] != false {
		t.Fatalf("geometry stayed ok: %#v", bad)
	}
	shots := bad["shots"].([]map[string]any)
	if len(shots) != 1 || shots[0]["shot_index"] != 1 || shots[0]["start"] != 1.5 || shots[0]["end"] != 3.0 || shots[0]["ok"] != false {
		t.Fatalf("shot: %#v", shots)
	}
	problems := shots[0]["problems"].([]map[string]any)
	box := problems[0]["box"].([4]float64)
	if problems[0]["layer"] != "caption" || problems[0]["kind"] != "outside" || box != [4]float64{0, 1, 2, 3} {
		t.Fatalf("problem: %#v", problems[0])
	}
}

func TestTeaserSafeZoneStubDocument(t *testing.T) {
	doc := stitch.Document{
		Version: 1, Title: "stub", FPS: 30, Width: 1080, Height: 1920,
		Segments: []stitch.Segment{{
			ID: "teaser-segment-1", Type: "video", VideoID: "33333333-3333-3333-3333-333333333333",
			StartUS: 0, SourceInUS: 0, DurationUS: 5_000_000,
		}},
	}
	if checked, boxes := teaserCachedFaceBoxes(context.Background(), nil, doc); checked || boxes != nil {
		t.Fatalf("nil db checked faces: %v %#v", checked, boxes)
	}
	got := teaserSafeZoneResult(doc, false, nil)
	ok, isBool := got["ok"].(bool)
	warnings, warnOK := got["warnings"].([]string)
	shots, shotOK := got["shots"].([]map[string]any)
	if !isBool || !warnOK || !shotOK || !containsString(warnings, "faces_unchecked") {
		t.Fatalf("report: %#v", got)
	}
	problems := 0
	for _, sh := range shots {
		if listed, _ := sh["problems"].([]map[string]any); len(listed) > 0 {
			problems += len(listed)
		}
	}
	if problems == 0 && !ok {
		t.Fatalf("faces_unchecked made ok false: %#v", got)
	}
	if problems > 0 && ok {
		t.Fatalf("geometry left ok true: %#v", got)
	}
}

func containsString(vals []string, v string) bool {
	for _, s := range vals {
		if s == v {
			return true
		}
	}
	return false
}
