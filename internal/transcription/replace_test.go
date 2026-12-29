package transcription

import (
	"encoding/json"
	"math"
	"testing"

	xtlang "golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	rewindlang "thirdcoast.systems/rewind/pkg/utils/language"
)

func speechRow(source string, cues []captions.Cue, coverage []byte) *db.VideoTranscript {
	return &db.VideoTranscript{Text: "hello", Source: source, Cues: mustCuesNoT(cues), Coverage: coverage}
}

func mustCuesNoT(cues []captions.Cue) []byte {
	raw, err := json.Marshal(cues)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestTinyCueFractionAndSlivers(t *testing.T) {
	if TinyCueFraction(nil) != 0 || IsCaptionSlivers(nil) {
		t.Fatal("empty cues")
	}
	half := []captions.Cue{{Start: 0, End: 0.04, Text: "a"}, {Start: 1, End: 2, Text: "b"}}
	if math.Abs(TinyCueFraction(half)-0.5) > 1e-9 || IsCaptionSlivers(half) {
		t.Fatal("exactly half is not slivers")
	}
	over := []captions.Cue{{Start: 0, End: 0.04, Text: "a"}, {Start: 1, End: 1.04, Text: "b"}, {Start: 2, End: 4, Text: "c"}}
	if !IsCaptionSlivers(over) {
		t.Fatal("more than half")
	}
	if IsCaptionSliversJSON([]byte(`not json`)) || TinyCueFractionJSON([]byte(`not json`)) != 0 {
		t.Fatal("unparsed cues")
	}
	if !IsCaptionSliversJSON(mustCuesNoT(over)) {
		t.Fatal("json slivers")
	}
}

func TestPrimaryCaptionsClean(t *testing.T) {
	one := mustCuesNoT([]captions.Cue{{Start: 0, End: 2, Text: "hello"}})
	if !PrimaryCaptionsClean("hello", one) {
		t.Fatal("speech")
	}
	if PrimaryCaptionsClean("[no audio]", mustCuesNoT([]captions.Cue{{Start: 0, End: 2, Text: "[no audio]"}})) {
		t.Fatal("silence")
	}
	mixed := make([]captions.Cue, 21)
	mixed[0] = captions.Cue{Start: 0, End: 0.01, Text: "a"}
	for i := 1; i < len(mixed); i++ {
		mixed[i] = captions.Cue{Start: float64(i), End: float64(i) + 1, Text: "b"}
	}
	if !PrimaryCaptionsClean("hello", mustCuesNoT(mixed)) {
		t.Fatal("under 5 percent tiny")
	}
	dirty := make([]captions.Cue, 20)
	dirty[0] = captions.Cue{Start: 0, End: 0.01, Text: "a"}
	for i := 1; i < len(dirty); i++ {
		dirty[i] = captions.Cue{Start: float64(i), End: float64(i) + 1, Text: "b"}
	}
	if PrimaryCaptionsClean("hello", mustCuesNoT(dirty)) {
		t.Fatal("5 percent tiny is not clean")
	}
}

func TestMayReplaceBranches(t *testing.T) {
	if ok, reason := MayReplace(nil, SourceYTAuto, []captions.Cue{{Start: 0, End: 1, Text: "a"}}, 100, false); !ok || reason != "" {
		t.Fatalf("nil current: %v %s", ok, reason)
	}
	silent := &db.VideoTranscript{Text: "[no audio]", Cues: mustCuesNoT([]captions.Cue{{Start: 0, End: 10, Text: "[no audio]"}})}
	if ok, reason := MayReplace(silent, SourceYTAuto, []captions.Cue{{Start: 0, End: 1, Text: "a"}}, 100, false); !ok || reason != "" {
		t.Fatalf("no speech: %v %s", ok, reason)
	}

	finished := speechRow(SourceUnknown, []captions.Cue{{Start: 0, End: 100, Text: "hello"}}, nil)
	incoming := []captions.Cue{{Start: 0, End: 100, Text: "better"}}
	if ok, reason := MayReplace(finished, SourceWhisper, incoming, 100, false); ok || reason != "finished" {
		t.Fatalf("finished: %v %s", ok, reason)
	}
	if ok, reason := MayReplace(finished, SourceWhisper, incoming, 100, true); !ok || reason != "" {
		t.Fatalf("explicit whisper: %v %s", ok, reason)
	}
	if ok, reason := MayReplace(finished, SourceYTAuto, incoming, 100, true); ok || reason != "finished" {
		t.Fatalf("explicit non-whisper: %v %s", ok, reason)
	}

	current := speechRow(SourceUnknown, []captions.Cue{{Start: 0, End: 80, Text: "hello"}}, nil)
	shorter := []captions.Cue{{Start: 0, End: 50, Text: "hello"}}
	if ok, reason := MayReplace(current, SourceUnknown, shorter, 100, false); ok || reason != "coverage" {
		t.Fatalf("coverage: %v %s", ok, reason)
	}
	if ok, reason := MayReplace(current, SourceUnknown, shorter, 0, false); !ok || reason != "" {
		t.Fatalf("duration skip: %v %s", ok, reason)
	}

	whisper := speechRow(SourceWhisper, []captions.Cue{{Start: 0, End: 20, Text: "hello"}}, nil)
	better := []captions.Cue{{Start: 0, End: 80, Text: "hello"}}
	if ok, reason := MayReplace(whisper, SourceYTManual, better, 100, false); ok || reason != "whisper" {
		t.Fatalf("whisper: %v %s", ok, reason)
	}

	partial := speechRow(SourceUnknown, []captions.Cue{{Start: 0, End: 10, Text: "hello"}}, nil)
	slivers := make([]captions.Cue, 2250)
	for i := range slivers {
		start := float64(i) * 0.04
		slivers[i] = captions.Cue{Start: start, End: start + 0.04, Text: "a"}
	}
	if ok, reason := MayReplace(partial, SourceYTManual, slivers, 100, false); ok || reason != "caption_slivers" {
		t.Fatalf("slivers: %v %s", ok, reason)
	}

	allowIncoming := []captions.Cue{{Start: 0, End: 80, Text: "hello"}}
	early := speechRow(SourceUnknown, []captions.Cue{{Start: 0, End: 20, Text: "hello"}}, nil)
	if ok, reason := MayReplace(early, SourceWhisper, allowIncoming, 100, false); !ok || reason != "" {
		t.Fatalf("allow: %v %s", ok, reason)
	}
}

func TestReplacementCoverageAndPlan(t *testing.T) {
	cues := mustCuesNoT([]captions.Cue{{Start: 0, End: 20, Text: "hello"}})
	if ReplacementCoverage(SourceYTAuto, []byte(`[[0,300]]`), cues) != nil {
		t.Fatal("non-whisper")
	}
	if ReplacementCoverage(SourceWhisper, []byte(`[]`), cues) != nil {
		t.Fatal("empty coverage")
	}
	slivers := mustCuesNoT([]captions.Cue{{Start: 0, End: 0.01, Text: "a"}, {Start: 1, End: 1.01, Text: "b"}})
	if ReplacementCoverage(SourceWhisper, []byte(`[[0,300]]`), slivers) != nil {
		t.Fatal("sliver progress")
	}
	if string(ReplacementCoverage(SourceWhisper, []byte(`[[0,300]]`), cues)) != `[[0,300]]` {
		t.Fatal("whisper progress")
	}
	plan, err := ReplaceCaptionPlan(3600, 300, nil)
	if err != nil || plan.Mode != CaptionSlice || plan.Start != 0 || plan.End != 300 {
		t.Fatalf("from zero: %+v %v", plan, err)
	}
	plan, err = ReplaceCaptionPlan(3600, 300, []byte(`[[0,300]]`))
	if err != nil || plan.Mode != CaptionSlice || plan.Start != 300 {
		t.Fatalf("continue: %+v %v", plan, err)
	}
}

func TestMeasureQualityFlags(t *testing.T) {
	slivers := make([]captions.Cue, 3)
	for i := range slivers {
		slivers[i] = captions.Cue{Start: float64(i), End: float64(i) + 0.01, Text: "Speaker 1: a"}
	}
	got := MeasureQuality(mustCuesNoT(slivers), nil, 100, SourceYTAuto)
	if got.Flag != "caption_slivers" || got.CueCount != 3 || got.SpeakerPct != 100 || got.Source != SourceYTAuto {
		t.Fatalf("%+v", got)
	}
	low := MeasureQuality(mustCuesNoT([]captions.Cue{{Start: 0, End: 10, Text: "hello"}}), nil, 100, SourceWhisper)
	if low.Flag != "low_coverage" || low.CoveragePct >= 90 {
		t.Fatalf("%+v", low)
	}
	wordless := MeasureQuality(mustCuesNoT([]captions.Cue{{Start: 0, End: 95, Text: "hello"}}), nil, 100, SourceWhisper)
	if wordless.Flag != "missing_word_timings" || wordless.CoveragePct < 90 {
		t.Fatalf("%+v", wordless)
	}
	timed := MeasureQuality(mustCuesNoT([]captions.Cue{{
		Start: 0, End: 95, Text: "hello",
		Words: []captions.Word{{Text: "hello", Start: 0.1, End: 0.4}},
	}}), nil, 100, SourceWhisper)
	if timed.Flag != "ok" || timed.CoveragePct < 90 {
		t.Fatalf("%+v", timed)
	}
	omitted := MeasureQuality(mustCuesNoT([]captions.Cue{{
		Start: 0, End: 95, Text: "he fucking",
		Words: []captions.Word{{Text: "he", Start: 0.1, End: 0.3}},
	}}), nil, 100, SourceWhisper)
	if omitted.Flag != "ok" {
		t.Fatalf("an omitted token inside a nonempty word list is not an empty-array flag: %+v", omitted)
	}
}

func TestAutoLangTagRoundTrip(t *testing.T) {
	tag, err := xtlang.Parse("en-x-ytauto")
	if err != nil || tag.String() != "en-x-ytauto" || !IsAutoTrackLang(tag.String()) {
		t.Fatalf("parse %v %q", err, tag)
	}
	var stored rewindlang.Tag
	if err = stored.Scan("en-x-ytauto"); err != nil {
		t.Fatal(err)
	}
	value, err := stored.Value()
	if err != nil || value != "en-x-ytauto" {
		t.Fatalf("value %v %v", err, value)
	}
}
