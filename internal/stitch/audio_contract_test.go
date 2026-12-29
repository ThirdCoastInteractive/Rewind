package stitch

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestTrackLabelNamesLaneWhenTitleIsEmpty(t *testing.T) {
	doc := trackDoc()
	named, _, err := Apply(doc, []Operation{{Type: "add_track", Kind: TrackAudio, Label: "Bed"}})
	if err != nil || len(named.Tracks) != 1 || named.Tracks[0].Name != "Bed" {
		t.Fatalf("label name: %+v %v", named.Tracks, err)
	}
	both, _, err := Apply(doc, []Operation{{Type: "add_track", Kind: TrackAudio, Title: "Song", Label: "Bed"}})
	if err != nil || both.Tracks[0].Name != "Song" {
		t.Fatalf("title should win: %+v %v", both.Tracks, err)
	}
	renamed, _, err := Apply(named, []Operation{{Type: "set_track", TargetID: named.Tracks[0].ID, Label: "Score"}})
	if err != nil || renamed.Tracks[0].Name != "Score" {
		t.Fatalf("set_track label: %+v %v", renamed.Tracks, err)
	}
}

func TestEQGainDBRoundTripIncludesZero(t *testing.T) {
	doc := trackDoc()
	placed, _, err := Apply(doc, []Operation{{
		Type: "add_track_clip",
		Clip: &TrackClip{VideoID: "song", StartUS: 0, DurationUS: 4_000_000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	clipID := placed.Tracks[0].Clips[0].ID
	curved, _, err := Apply(placed, []Operation{{
		Type: "set_automation", TargetID: clipID, Parameter: "eq:1",
		Points: []AutomationPoint{{TimeUS: 0, Value: 3}, {TimeUS: 4_000_000, Value: -3}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var op Operation
	raw := `{"type":"set_eq","target_id":"` + clipID + `","parameter":"eq:1","eq":{"gain_db":-6}}`
	if err := json.Unmarshal([]byte(raw), &op); err != nil {
		t.Fatal(err)
	}
	cut, _, err := Apply(curved, []Operation{op})
	if err != nil {
		t.Fatal(err)
	}
	band := cut.Tracks[0].Clips[0].EQ.Bands[1]
	if band.RestGain() != -6 || len(band.Gain) != 0 {
		t.Fatalf("eq.gain_db: %+v", band)
	}
	var zero Operation
	if err := json.Unmarshal([]byte(`{"type":"set_eq","target_id":"`+clipID+`","parameter":"eq:1","eq":{"gain_db":0}}`), &zero); err != nil {
		t.Fatal(err)
	}
	flat, _, err := Apply(cut, []Operation{zero})
	if err != nil {
		t.Fatal(err)
	}
	got := flat.Tracks[0].Clips[0].EQ.Bands[1]
	if got.GainDB == nil || *got.GainDB != 0 || len(got.Gain) != 0 {
		t.Fatalf("explicit 0: %+v", got)
	}
	encoded, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(encoded), `"gain_db":0`) {
		t.Fatalf("zero gain dropped from JSON: %s %v", encoded, err)
	}
}

func TestAutomationAcceptsProjectTimes(t *testing.T) {
	doc := trackDoc()
	placed, _, err := Apply(doc, []Operation{{
		Type: "add_track_clip",
		Clip: &TrackClip{VideoID: "song", StartUS: 25_000_000, DurationUS: 4_000_000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	clipID := placed.Tracks[0].Clips[0].ID
	moved, _, err := Apply(placed, []Operation{{
		Type: "set_automation", TargetID: clipID, Parameter: "volume",
		Points: []AutomationPoint{{TimeUS: 25_000_000, Value: -12}, {TimeUS: 29_000_000, Value: 0}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	volume := moved.Tracks[0].Clips[0].Volume
	if len(volume) != 2 || volume[0].TimeUS != 0 || volume[1].TimeUS != 4_000_000 {
		t.Fatalf("timeline times were not rebased: %+v", volume)
	}
	if _, _, err := Apply(placed, []Operation{{
		Type: "set_automation", TargetID: clipID, Parameter: "volume",
		Points: []AutomationPoint{{TimeUS: 0, Value: -12}, {TimeUS: 25_000_000, Value: 0}},
	}}); err == nil || !strings.Contains(err.Error(), "project times") {
		t.Fatalf("mixed bases: %v", err)
	}
}

func TestNestedSegmentGainIsStored(t *testing.T) {
	doc := trackDoc()
	var op Operation
	if err := json.Unmarshal([]byte(`{"type":"update_segment","target_id":"talk","segment":{"gain_db":-6}}`), &op); err != nil {
		t.Fatal(err)
	}
	next, _, err := Apply(doc, []Operation{op})
	if err != nil || next.Segments[0].GainDB != -6 {
		t.Fatalf("nested gain: %+v %v", next.Segments, err)
	}
	var zero Operation
	if err := json.Unmarshal([]byte(`{"type":"update_segment","target_id":"talk","segment":{"gain_db":0}}`), &zero); err != nil {
		t.Fatal(err)
	}
	if zero.GainDB == nil || *zero.GainDB != 0 {
		t.Fatalf("explicit 0 was dropped: %+v", zero.GainDB)
	}
	cleared, _, err := Apply(next, []Operation{zero})
	if err != nil || cleared.Segments[0].GainDB != 0 {
		t.Fatalf("unity gain: %+v %v", cleared.Segments, err)
	}
}

func TestNormalizeTrackAndSnapAndMarkers(t *testing.T) {
	doc := trackDoc()
	placed, _, err := Apply(doc, []Operation{{
		Type: "add_track", Kind: TrackAudio, Title: "Music", TargetID: "music",
	}, {
		Type: "add_track_clip", TrackID: "music",
		Clip: &TrackClip{ID: "bed", VideoID: "song", StartUS: 1_000_000, SourceInUS: 5_000_000, DurationUS: 2_000_000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	measured := -20.0
	normalized, _, err := Apply(placed, []Operation{{Type: "normalize_track", TargetID: "music", MeasuredLUFS: &measured}})
	if err != nil || normalized.Tracks[0].GainDB != -14-measured {
		t.Fatalf("normalize track: %+v %v", normalized.Tracks, err)
	}
	explicit := -8.0
	clipped, _, err := Apply(normalized, []Operation{{Type: "normalize_track", TargetID: "bed", GainDB: &explicit}})
	if err != nil || clipped.Tracks[0].Clips[0].GainDB != -8 {
		t.Fatalf("normalize clip: %+v %v", clipped.Tracks, err)
	}
	marked, _, err := Apply(clipped, []Operation{{
		Type: "set_audio_markers",
		Markers: []AudioMarker{
			{Kind: MarkerBeat, TimeUS: 1_200_000},
			{Kind: MarkerSection, TimeUS: 0, Label: "intro"},
		},
	}})
	if err != nil || len(marked.AudioMarkers) != 2 || marked.AudioMarkers[0].ID == "" {
		t.Fatalf("markers: %+v %v", marked.AudioMarkers, err)
	}
	snapped, _, err := Apply(marked, []Operation{{
		Type: "snap_to_marker", TargetID: "bed", Parameter: "start", Kind: MarkerBeat,
	}})
	if err != nil {
		t.Fatal(err)
	}
	clip := snapped.Tracks[0].Clips[0]
	if clip.StartUS != 1_200_000 || clip.SourceInUS != 5_000_000 || clip.DurationUS != 2_000_000 {
		t.Fatalf("snap start: %+v", clip)
	}
	ended, _, err := Apply(snapped, []Operation{{
		Type: "set_audio_markers", Kind: MarkerHit,
		Markers: []AudioMarker{{Kind: MarkerHit, TimeUS: 3_000_000}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ended.AudioMarkers) != 3 {
		t.Fatalf("scope replace dropped other kinds: %+v", ended.AudioMarkers)
	}
	tail, _, err := Apply(ended, []Operation{{
		Type: "snap_to_marker", TargetID: "bed", Parameter: "end", Kind: MarkerHit, DeltaUS: 2_000_000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if tail.Tracks[0].Clips[0].StartUS != 1_200_000 || tail.Tracks[0].Clips[0].DurationUS != 1_800_000 {
		t.Fatalf("snap end: %+v", tail.Tracks[0].Clips[0])
	}
}

func TestDetectBeatMarkersOnClickTrain(t *testing.T) {
	const bucket = 0.01
	peaks := make([]int16, 800)
	for i := 0; i < len(peaks); i += 50 {
		peaks[i] = 30000
	}
	bpm, markers := DetectBeatMarkers(peaks, bucket, 0)
	if math.Abs(bpm-120) > 1 {
		t.Fatalf("bpm %v", bpm)
	}
	beats := 0
	for _, marker := range markers {
		if marker.Kind == MarkerBeat || marker.Kind == MarkerDownbeat {
			beats++
		}
		if marker.Kind == MarkerLoudness && marker.Value > 0 {
			t.Fatalf("loudness marker is not dBFS: %+v", marker)
		}
	}
	if beats < 8 {
		t.Fatalf("beats %d from %+v", beats, markers[:min(4, len(markers))])
	}
}

func TestMasterBusDefaultsAndPatch(t *testing.T) {
	doc := trackDoc()
	doc.Settings.Master = &MasterBus{}
	if err := Validate(doc); err != nil {
		t.Fatal(err)
	}
	doc.Settings.Master = &MasterBus{LoudnessI: -1}
	if err := Validate(doc); err == nil {
		t.Fatal("accepted loudness outside -24..-5")
	}
	patched, err := PatchSettings(Settings{}, []byte(`{"master":{"loudness_i":-16,"true_peak_db":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	if patched.Master == nil || patched.Master.LoudnessI != -16 || patched.Master.TruePeakDB != 0 || patched.Master.LoudnessLRA != 11 {
		t.Fatalf("master patch: %+v", patched.Master)
	}
	cleared, err := PatchSettings(patched, []byte(`{"master":null}`))
	if err != nil || cleared.Master != nil {
		t.Fatalf("clear master: %+v %v", cleared.Master, err)
	}
	if _, err := PatchSettings(Settings{}, []byte(`{"master":{"ratio":2}}`)); err == nil {
		t.Fatal("accepted an unknown master field")
	}
}

func TestDuckRejectsAnotherTrack(t *testing.T) {
	doc := trackDoc()
	placed, _, err := Apply(doc, []Operation{{Type: "add_track", Kind: TrackAudio, TargetID: "music", Title: "Music"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Apply(placed, []Operation{{
		Type: "set_track", TargetID: "music",
		Duck: &TrackDuck{From: "dialogue", ThresholdDB: -30, DepthDB: 12},
	}}); err == nil || !strings.Contains(err.Error(), "sequence") {
		t.Fatalf("duck from: %v", err)
	}
	ducked, _, err := Apply(placed, []Operation{{
		Type: "set_track", TargetID: "music",
		Duck: &TrackDuck{ThresholdDB: -30, DepthDB: 12},
	}})
	if err != nil || ducked.Tracks[0].Duck == nil || ducked.Tracks[0].Duck.From != "" {
		t.Fatalf("duck: %+v %v", ducked.Tracks, err)
	}
	resolved := ResolvedTrackDuck(*ducked.Tracks[0].Duck)
	if resolved.AttackMS != 10 || resolved.ReleaseMS != 200 || resolved.From != "sequence" {
		t.Fatalf("defaults: %+v", resolved)
	}
}
