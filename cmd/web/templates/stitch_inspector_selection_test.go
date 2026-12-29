package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchInspectorMarksOnlySelectedLayoutOptions(t *testing.T) {
	snapshot := stitch.Snapshot{Revision: 7, Document: stitch.Document{Segments: []stitch.Segment{{
		ID: "seg-1", Type: "video", DurationUS: 2_000_000,
		Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutScreenHosts, Split: "60/40", Crops: []stitch.TeaserCrop{{X: .1, Y: .2, Width: .3, Height: .4}, {X: .2, Y: .4, Width: .3, Height: .4}, {X: .5, Y: .4, Width: .3, Height: .4}}},
	}}}}
	var output bytes.Buffer
	if err := StitchEditorInspector("project-1", snapshot.Revision, snapshot, "seg-1", false).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if strings.Count(markup, ` selected`) != 2 {
		t.Fatalf("expected exactly one selected mode and split option; markup: %s", markup)
	}
	if strings.Contains(markup, `value="two_speakers" selected`) || strings.Contains(markup, `value="50/50" selected`) {
		t.Fatalf("unselected options must not carry selected attribute: %s", markup)
	}
}

func TestStitchInspectorRendersSplitEditsAndBleeps(t *testing.T) {
	segment := stitch.Segment{
		ID: "seg-1", Type: "video", StartUS: 2_000_000, SourceInUS: 5_000_000, DurationUS: 3_000_000,
		AudioSplit: true, AudioInUS: 1_000_000, AudioOutUS: 4_000_000,
	}
	var output bytes.Buffer
	if err := StitchInspectorSegment("project-1", 7, segment, false).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	for _, want := range []string{
		`value="set_audio_range"`, `value="1.000"`, `value="4.000"`,
		`value="lock_audio"`, `value="split_edit_j"`, `value="split_edit_l"`,
		`value="slip_segment"`, `value="roll_edit"`, `value="slide_segment"`,
		`value="upsert_censor_mark"`, `value="2.000"`, `value="5.000"`, `value="bleep"`,
		`value="delete_censor_mark"`,
	} {
		if !strings.Contains(markup, want) {
			t.Errorf("inspector missing %q", want)
		}
	}
	output.Reset()
	title := stitch.Segment{ID: "card", Type: "title", Text: "Hello", DurationUS: 1_000_000}
	if err := StitchInspectorSegment("project-1", 7, title, false).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "split_edit_j") {
		t.Fatal("title cards must not offer a split edit")
	}
}
