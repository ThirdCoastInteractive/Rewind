package creative

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func boardFixture() Project {
	p := Project{Name: "Film", Revision: 3, Items: map[string]Item{}}
	add := func(key, kind string, data map[string]any) {
		p.Items[key] = Item{ID: key, Name: key, Kind: kind, Status: "approved", Data: data}
	}
	add("set", "location", map[string]any{})
	add("actor", "character", map[string]any{})
	add("skin", "skin", map[string]any{"character_id": "actor"})
	add("still", "reference", map[string]any{})
	add("face", "reference", map[string]any{})
	add("line", "lyric", map[string]any{"text": "Line one", "start_us": 1_500_000, "end_us": 2_500_000, "words": []stitch.Word{{Text: "Line", StartUS: 1_500_000, EndUS: 2_000_000}, {Text: "one", StartUS: 2_000_000, EndUS: 2_500_000}}})
	add("map", "audio_map", map[string]any{"markers": []storyPoint{{Time: 1_850_000, Kind: "beat", Confidence: 0.9}, {Time: 1_780_000, Kind: "downbeat", Confidence: 0.7}}})
	add("song", "music_take", map[string]any{"video_id": "song-video", "duration_us": 4_000_000})
	add("first", "shot", map[string]any{"start_frame_id": "still", "end_frame_id": "face", "lighting": "day", "duration_us": 2_000_000, "location_id": "set", "cast": []map[string]any{{"character_id": "actor", "skin_id": "skin", "position": "left"}}, "dialogue": "A test", "transition_out": "fade"})
	add("second", "shot", map[string]any{"video_id": "footage", "lighting": "night", "location_id": "set", "duration_us": 2_000_000, "cast": []map[string]any{{"character_id": "actor", "position": "right"}}, "lyric_ids": []string{"line"}, "kinetic_text": "A title", "text_keyframes": []stitch.OverlayKeyframe{{AtUS: 0, X: 10, Y: 20}, {AtUS: 100_000, X: 30, Y: 20}}})
	add("film", "storyboard", map[string]any{"shot_ids": []string{"first", "second"}, "map_id": "map", "music_id": "song", "duck_db": 8})
	return p
}

func TestStoryResolutionAndConform(t *testing.T) {
	p := boardFixture()
	p.Items["second"].Data["take_id"] = "selected"
	result, err := storyPlan(context.Background(), Service{}, p, map[string]any{"board_id": "film", "near_us": 1_800_000, "modes": []string{"beat"}})
	if err != nil {
		t.Fatal(err)
	}
	q := result.Value.(storySequence)
	if !q.Approved || q.Duration != 3_750_000 || len(q.Shots) != 2 || q.Shots[1].Start != 1_750_000 || len(q.Snap) != 2 || q.Snap[0].Kind != "downbeat" {
		t.Fatalf("bad resolution %+v", q)
	}
	for _, field := range []string{"timing", "lighting", "skin", "screen position", "uncovered"} {
		found := false
		for _, n := range q.Notes {
			if strings.Contains(n.Field, field) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s not detected: %+v", field, q.Notes)
		}
	}
	if len(q.Ducking) < 2 || q.Ducking[0].Value != -8 {
		t.Fatalf("missing ducking %+v", q.Ducking)
	}
	d, err := storyDocument(p, "film", q)
	if err != nil {
		t.Fatal(err)
	}
	if d.Tracks[0].Clips[0].VideoID != "song-video" || len(d.Captions) != 2 || d.Captions[1].Alignment != "valid" || len(d.Overlays) != 4 || len(d.AudioMarkers) != 4 || d.Overlays[3].StartUS != 1_850_000 {
		t.Fatalf("unexpected Stitch mapping: %+v", d)
	}
	d.TimingLinks = []stitch.Group{{ID: "move-all", Members: []string{"first", "caption~first"}}}
	d.Captions[0].Text = "Manual edit"
	replace := stitch.Operation{Type: "conform_shot", Kind: "separate_audio", TargetID: "first", Segment: &stitch.Segment{VideoID: "take", SourceInUS: 500_000}}
	next, _, err := stitch.Apply(d, []stitch.Operation{replace})
	if err != nil {
		t.Fatal(err)
	}
	if next.Segments[0].VideoID != "take" || next.Segments[0].GainDB != -60 || stitch.DocumentEndUS(next) != q.Duration || len(next.Overlays) != 2 || len(next.Tracks) != 3 || !reflect.DeepEqual(next.Captions, d.Captions) || !reflect.DeepEqual(next.TimingLinks, d.TimingLinks) {
		t.Fatalf("replacement lost edits: %+v", next)
	}
	if d.Segments[0].VideoID != "" || d.Overlays[0].AssetID != "still" {
		t.Fatal("source mutated")
	}
	d.Overlays[0].Locked = true
	if _, _, err = stitch.Apply(d, []stitch.Operation{replace}); err == nil {
		t.Fatal("locked guide deleted")
	}
}

func TestStoryArchiveSoundAndReplacement(t *testing.T) {
	p := boardFixture()
	first := p.Items["first"].Data
	first["video_id"] = "footage"
	first["source_in_us"] = 10_000_000
	delete(first, "transition_out")
	p.Items["second"].Data["source_in_us"] = 12_000_000
	q, err := resolveStory(p, "film")
	if err != nil {
		t.Fatal(err)
	}
	d, err := storyDocument(p, "film", q)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Tracks) != 1 || len(d.Tracks[0].Clips[0].Volume) == 0 || len(d.Segments) != 2 {
		t.Fatalf("expected only the ducked score on a separate track: %+v", d.Tracks)
	}
	for n, seg := range d.Segments {
		if seg.VideoID != "footage" || seg.GainDB != 0 || seg.SourceInUS != 10_000_000+seg.StartUS || seg.StartUS != int64(n)*2_000_000 {
			t.Fatalf("archive audio was detached or mistimed: %+v", seg)
		}
	}
	d.Segments[1].GainDB = -4
	op := stitch.Operation{Type: "conform_shot", TargetID: "second", Segment: &stitch.Segment{VideoID: "alternate"}}
	native, _, err := stitch.Apply(d, []stitch.Operation{op})
	if err != nil || len(native.Tracks) != 1 || native.Segments[1].GainDB != -4 {
		t.Fatalf("native replacement changed audio routing or gain: %v, %+v", err, native)
	}
	op.Kind = "separate_audio"
	split, _, err := stitch.Apply(native, []stitch.Operation{op})
	if err != nil || len(split.Tracks) != 2 || split.Segments[1].GainDB != -60 || split.Tracks[1].Clips[0].GainDB != -4 {
		t.Fatalf("split did not transfer gain to a single lane: %v, %+v", err, split)
	}
	split.Tracks[1].Mute = true
	split.Tracks[1].Clips[0].Volume = []stitch.AutomationPoint{{TimeUS: 0, Value: -6}}
	op.Kind = ""
	op.Segment.VideoID = "final"
	replaced, _, err := stitch.Apply(split, []stitch.Operation{op})
	if err != nil || len(replaced.Tracks) != 2 || !replaced.Tracks[1].Mute || replaced.Segments[1].GainDB != -60 {
		t.Fatalf("existing split was lost: %v, %+v", err, replaced)
	}
	want := split.Tracks[1].Clips[0]
	want.VideoID = "final"
	if !reflect.DeepEqual(want, replaced.Tracks[1].Clips[0]) || !reflect.DeepEqual(d.Tracks[0], replaced.Tracks[0]) {
		t.Fatalf("replacement changed automation: %+v", replaced.Tracks)
	}
}

func TestStoryChecksAndNesting(t *testing.T) {
	p := boardFixture()
	p.Items["first"].Data["cast"] = []map[string]any{{"character_id": "actor", "skin_id": "missing"}}
	if validateStories(p) == nil {
		t.Fatal("unknown skin")
	}
	p = boardFixture()
	p.Items["film"].Data["shot_ids"] = []string{"film"}
	if validateStories(p) == nil {
		t.Fatal("cycle accepted")
	}
	p = boardFixture()
	p.Items["second"].Data["transition_us"] = 2_000_000
	if _, err := resolveStory(p, "film"); err == nil {
		t.Fatal("bad overlap accepted")
	}
	p = boardFixture()
	p.Items["alt"] = Item{ID: "alt", Name: "Alt", Kind: "storyboard", Status: "draft", Data: map[string]any{"shot_ids": []string{"film", "film"}}}
	q, err := resolveStory(p, "alt")
	if err != nil {
		t.Fatal(err)
	}
	if q.Approved || q.Shots[2].SegmentID != "first~2" {
		t.Fatalf("unexpected nesting %+v", q)
	}
	if _, err = storyDocument(p, "alt", q); err != nil {
		t.Fatal(err)
	}
	diff, err := storyPlan(context.Background(), Service{}, p, map[string]any{"board_id": "alt", "compare_id": "film"})
	if err != nil || len(diff.Value.(storySequence).Changes) == 0 {
		t.Fatal(err)
	}
	if _, err = storyStitch(context.Background(), Service{}, p, map[string]any{"board_id": "alt", "expected_revision": 3}); err == nil {
		t.Fatal("draft created final")
	}
	if _, err = storyStitch(context.Background(), Service{}, p, map[string]any{"board_id": "film", "expected_revision": 2}); err != ErrConflict {
		t.Fatalf("stale revision %v", err)
	}
}

func TestStoryTemplateAndCueMapping(t *testing.T) {
	p := boardFixture()
	p.Items["second"].Data["separate_audio"] = true
	p.Items["first"].Data["sound_id"] = "song"
	p.Items["first"].Data["protect_music"] = true
	q, err := resolveStory(p, "film")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Ducking) != 0 {
		t.Fatalf("protected music was ducked: %+v", q.Ducking)
	}
	d, err := storyDocument(p, "film", q)
	if err != nil {
		t.Fatal(err)
	}
	if d.Tracks[1].Clips[0].VideoID != "song-video" {
		t.Fatal("cue missing")
	}
	if err = applyStoryTemplate(&d, p, map[string]string{"second": "replacement", "score~film": "new-song"}, map[string]string{"type~second~0": "new title"}); err != nil {
		t.Fatal(err)
	}
	if d.Overlays[2].Text != "new title" || d.Tracks[0].Clips[0].VideoID != "new-song" || d.Segments[1].VideoID != "replacement" || d.Tracks[2].Clips[0].VideoID != "replacement" {
		t.Fatal("template did not apply")
	}
	if err = applyStoryTemplate(&d, p, map[string]string{"wrong": "invalid"}, nil); err == nil {
		t.Fatal("missing replacement target accepted")
	}
}

func TestStoryPatchPreviewAndValidation(t *testing.T) {
	p := boardFixture()
	args := map[string]any{"board_id": "film", "expected_revision": 3, "updates": []map[string]any{
		{"id": "second", "data": map[string]any{"lighting": "day", "duration_us": 3_000_000}},
		{"id": "film", "data": map[string]any{"shot_ids": []string{"second", "first"}, "envelope": []map[string]any{{"time_us": 0, "value": -3}}}},
	}}
	r, err := storyPatch(context.Background(), Service{}, p, args)
	if err != nil {
		t.Fatal(err)
	}
	q := r.Value.(map[string]any)["plan"].(storySequence)
	if q.Approved || q.Shots[0].Duration != 3000000 || q.Shots[0].ID != "second" || q.Shots[0].shot.Video != "footage" || p.Items["second"].Data["lighting"] != "night" || q.Ducking[0].Value != -3 {
		t.Fatalf("unexpected patch: %+v", q)
	}
	args["expected_revision"] = 2
	if _, err = storyPatch(context.Background(), Service{}, p, args); err != ErrConflict {
		t.Fatal(err)
	}
	args["expected_revision"] = 3
	args["updates"] = []map[string]any{{"id": "second", "data": map[string]any{"duration_us": nil}}}
	if _, err = storyPatch(context.Background(), Service{}, p, args); err == nil {
		t.Fatal("duration cleared without error")
	}
}
