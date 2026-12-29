package mcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/waveform"
	"thirdcoast.systems/rewind/pkg/captions"
)

const audioFixtureID = "11111111-1111-1111-1111-111111111111"

func writeAudioFixture(t *testing.T) {
	t.Helper()
	peaks := make([]int16, 100)
	for i := range peaks {
		peaks[i] = 4000
	}
	for i := 20; i < 25; i++ {
		peaks[i] = 0
	}
	peaks[40], peaks[41], peaks[42] = 20000, 24000, 18000
	dir := filepath.Join(t.TempDir(), audioFixtureID, "waveform")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(peaks)*2)
	for i, p := range peaks {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(p))
	}
	if err := os.WriteFile(filepath.Join(dir, "peaks.i16"), buf, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "waveform.json"), []byte(`{"bucket_ms":100}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REWIND_DOWNLOADS", filepath.Dir(filepath.Dir(dir)))
}

func TestAudioToolsRegisteredAndHiddenOnLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{"find_silences", "snap_cut", "get_audio_peaks", "find_loud_moments"} {
		if names[name] == "" {
			t.Fatalf("missing %s", name)
		}
	}
	if !strings.Contains(names["stitch_apply"], "snap_silence") {
		t.Fatalf("stitch_apply description %q", names["stitch_apply"])
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	for _, name := range []string{"find_silences", "snap_cut", "get_audio_peaks", "find_loud_moments"} {
		if _, ok := live[name]; ok {
			t.Fatalf("Live catalog exposed %s", name)
		}
	}
	if _, ok := live["stitch_apply"]; !ok {
		t.Fatal("Live catalog hid stitch_apply")
	}
}

func decodeTool(t *testing.T, res *mcpsdk.CallToolResult, dest any) {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("text %#v", res.Content[0])
	}
	if err := json.Unmarshal([]byte(text.Text), dest); err != nil {
		t.Fatal(err)
	}
}

func TestFindSilencesMatchesCutGap(t *testing.T) {
	writeAudioFixture(t)
	res, _, err := findSilences()(context.Background(), nil, &silenceArgs{VideoID: audioFixtureID, Start: 0, End: 10})
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ThresholdMode string `json:"threshold_mode"`
		Silences      []struct {
			Start  float64 `json:"start"`
			End    float64 `json:"end"`
			Center float64 `json:"center"`
		} `json:"silences"`
	}
	decodeTool(t, res, &body)
	if body.ThresholdMode != "editor" || len(body.Silences) != 1 {
		t.Fatalf("%+v", body)
	}
	g := body.Silences[0]
	if math.Abs(g.Start-2) > 1e-6 || math.Abs(g.End-2.5) > 1e-6 || math.Abs(g.Center-2.2) > 1e-6 {
		t.Fatalf("gap %+v", g)
	}
}

func TestAudioPeaksImageAndLoudMoments(t *testing.T) {
	writeAudioFixture(t)
	res, data, err := getAudioPeaks()(context.Background(), nil, &peaksArgs{VideoID: audioFixtureID, Start: 1, End: 2, Resolution: 8})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 2 {
		t.Fatalf("content %d", len(res.Content))
	}
	img, ok := res.Content[1].(*mcpsdk.ImageContent)
	if !ok || img.MIMEType != "image/png" {
		t.Fatalf("image %#v", res.Content[1])
	}
	decoded, err := png.Decode(bytes.NewReader(img.Data))
	if err != nil || decoded.Bounds().Dy() != 48 || decoded.Bounds().Dx() < 8 {
		t.Fatalf("png %v %v", decoded, err)
	}
	payload, _ := data.(map[string]any)
	samples, _ := payload["samples"].([]float64)
	if len(samples) != 8 {
		t.Fatalf("samples %#v", payload["samples"])
	}
	loudRes, _, err := findLoudMoments()(context.Background(), nil, &loudArgs{VideoID: audioFixtureID, Start: 0, End: 10, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Moments []waveform.LoudMoment `json:"moments"`
	}
	decodeTool(t, loudRes, &body)
	if len(body.Moments) != 1 || math.Abs(body.Moments[0].Start-4) > 1e-6 {
		t.Fatalf("moments %+v", body.Moments)
	}
}

func TestSnapCutUsesSilenceAndSaysWhy(t *testing.T) {
	writeAudioFixture(t)
	fn := snapCut(nil)
	var body struct {
		To      float64 `json:"to"`
		Shifted bool    `json:"shifted"`
		Reason  string  `json:"reason"`
		Kind    string  `json:"kind"`
	}
	moved, _, err := fn(context.Background(), nil, &snapCutArgs{VideoID: audioFixtureID, Time: jsnum.F(1.9), Direction: "later", MaxShift: 1})
	if err != nil {
		t.Fatal(err)
	}
	decodeTool(t, moved, &body)
	if !body.Shifted || body.Kind != "silence" || body.Reason != "silence" || math.Abs(body.To-2.2) > 1e-6 {
		t.Fatalf("moved %+v", body)
	}
	held, _, err := fn(context.Background(), nil, &snapCutArgs{VideoID: audioFixtureID, Time: 2.1})
	if err != nil {
		t.Fatal(err)
	}
	decodeTool(t, held, &body)
	if body.Shifted || body.Reason != "already_in_silence" {
		t.Fatalf("held %+v", body)
	}
	far, _, err := fn(context.Background(), nil, &snapCutArgs{VideoID: audioFixtureID, Time: 8, MaxShift: 0.2})
	if err != nil {
		t.Fatal(err)
	}
	decodeTool(t, far, &body)
	if body.Shifted || body.Reason != "none_in_reach" || body.To != 8 {
		t.Fatalf("far %+v", body)
	}
	if _, _, err := fn(context.Background(), nil, &snapCutArgs{VideoID: audioFixtureID, Time: 1, Direction: "sideways"}); err == nil {
		t.Fatal("accepted a bad direction")
	}
	limited, _, err := fn(context.Background(), nil, &snapCutArgs{VideoID: audioFixtureID, Time: jsnum.F(1.9), Direction: "later", MaxShift: 1, StopAtCue: true})
	if err != nil {
		t.Fatal(err)
	}
	decodeTool(t, limited, &body)
	if !body.Shifted || math.Abs(body.To-2.2) > 1e-6 {
		t.Fatalf("cue flag without cues %+v", body)
	}
	heldCue, _, err := fn(context.Background(), nil, &snapCutArgs{VideoID: audioFixtureID, Time: 2.1, StopAtCue: true})
	if err != nil {
		t.Fatal(err)
	}
	decodeTool(t, heldCue, &body)
	if body.Shifted || body.Reason != "already_in_silence" {
		t.Fatalf("cue flag inside silence %+v", body)
	}
}

func TestForwardShiftStopsAtCue(t *testing.T) {
	cues := []captions.Cue{{Start: 2, End: 3, Text: "next"}}
	if got := forwardShiftUntilCue(1, 1.9, cues); math.Abs(got-0.1) > 1e-9 {
		t.Fatalf("room %v", got)
	}
	if got := forwardShiftUntilCue(1, 1.9, nil); got != 1 {
		t.Fatalf("open %v", got)
	}
}

func TestSnapCutWithoutWaveformOrTurnsErrors(t *testing.T) {
	t.Setenv("REWIND_DOWNLOADS", t.TempDir())
	_, _, err := snapCut(nil)(context.Background(), nil, &snapCutArgs{VideoID: audioFixtureID, Time: 1})
	if err == nil || !strings.Contains(err.Error(), "waveform peaks are missing") {
		t.Fatal(err)
	}
}

func TestDecideSnapTiesSilenceOverSpeakerTurn(t *testing.T) {
	gaps := []waveform.Gap{{Start: 1.15, End: 1.25, Center: 1.2}}
	turns := []waveform.Marker{{Time: 1.0, Kind: "speaker_turn", Detail: "end of SPEAKER_00"}}
	to, kind, reason := decideSnap(1.1, 0.2, "nearest", gaps, turns)
	if kind != "silence" || reason != "silence" || math.Abs(to-1.2) > 1e-9 {
		t.Fatalf("%v %s %s", to, kind, reason)
	}
	to, kind, reason = decideSnap(1.1, 0.2, "earlier", nil, turns)
	if kind != "speaker_turn" || !strings.Contains(reason, "SPEAKER_00") || to != 1 {
		t.Fatalf("turn %v %s %s", to, kind, reason)
	}
}

func TestStitchSnapLandsTrimInTheGap(t *testing.T) {
	writeAudioFixture(t)
	doc := stitch.Document{Version: 1, FPS: 30, Segments: []stitch.Segment{{
		ID: "s1", Type: "clip", VideoID: audioFixtureID, SourceInUS: 0, StartUS: 0, DurationUS: 10_000_000,
	}}}
	ops := []stitch.Operation{{Type: "trim_segment", TargetID: "s1", StartUS: 1_900_000, EndUS: 5_000_000}}
	snapped, notes, err := snapStitchOperations(doc, ops, 1)
	if err != nil {
		t.Fatal(err)
	}
	if ops[0].StartUS != 1_900_000 {
		t.Fatalf("original op mutated: %d", ops[0].StartUS)
	}
	if snapped[0].StartUS != 2_200_000 || snapped[0].EndUS != 5_000_000 {
		t.Fatalf("trim %+v notes %+v", snapped[0], notes)
	}
	if len(notes) != 2 || notes[0].Reason != "silence" || notes[0].To != 2.2 || notes[1].Reason != "none_in_reach" {
		t.Fatalf("notes %+v", notes)
	}
	insert := []stitch.Operation{{Type: "insert_segment", Segment: &stitch.Segment{
		ID: "s2", Type: "clip", VideoID: audioFixtureID, SourceInUS: 1_900_000, DurationUS: 3_100_000,
	}}}
	snapped, notes, err = snapStitchOperations(doc, insert, 1)
	if err != nil {
		t.Fatal(err)
	}
	seg := snapped[0].Segment
	if seg.SourceInUS != 2_200_000 || seg.DurationUS != 2_800_000 {
		t.Fatalf("insert %+v %+v", seg, notes)
	}
	group := []stitch.Operation{{Type: "group_range_trim", IDs: []string{"s1"}, StartUS: 0, EndUS: 1_000_000}}
	_, notes, err = snapStitchOperations(doc, group, 0)
	if err != nil || len(notes) != 1 || !strings.Contains(notes[0].Reason, "group_range_trim is not snapped") {
		t.Fatalf("%v %+v", err, notes)
	}
	missing := []stitch.Operation{{Type: "trim_segment", TargetID: "s1", StartUS: 0, EndUS: 1_000_000}}
	doc.Segments[0].VideoID = "22222222-2222-2222-2222-222222222222"
	if _, _, err = snapStitchOperations(doc, missing, 1); err == nil || !strings.Contains(err.Error(), "waveform peaks are missing") {
		t.Fatal(err)
	}
}

func TestStitchSnapSkipsAnEdgeThatWouldCollapse(t *testing.T) {
	writeAudioFixture(t)
	doc := stitch.Document{Version: 1, Segments: []stitch.Segment{{
		ID: "s1", Type: "clip", VideoID: audioFixtureID, DurationUS: 10_000_000,
	}}}
	ops := []stitch.Operation{{Type: "trim_segment", TargetID: "s1", StartUS: 1_000_000, EndUS: 1_500_000}}
	snapped, notes, err := snapStitchOperations(doc, ops, 2)
	if err != nil {
		t.Fatal(err)
	}
	if snapped[0].StartUS != 1_000_000 || snapped[0].EndUS != 2_200_000 {
		t.Fatalf("trim %+v notes %+v", snapped[0], notes)
	}
	if notes[0].Reason != "snap would collapse the range" || notes[1].Reason != "silence" {
		t.Fatalf("notes %+v", notes)
	}
}
