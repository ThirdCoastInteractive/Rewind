package stitch

import (
	"os"
	"testing"
)

func TestImportCaptionsBoundedAndDeduplicated(t *testing.T) {
	d := baseDoc()
	caps := make([]Caption, 101)
	for i := range caps {
		caps[i] = Caption{SegmentID: "a", Text: "cue", StartUS: int64(i) * 100000, EndUS: int64(i+1) * 100000, Language: "en", SourceVideoID: "video", SourceStartUS: int64(i) * 100000, SourceEndUS: int64(i+1) * 100000}
	}
	n, _, e := Apply(d, []Operation{{Type: "import_captions", TargetID: "a", Language: "en", Captions: caps}})
	if e != nil || len(n.Captions) != 102 {
		t.Fatalf("import: %v %d", e, len(n.Captions))
	}
	n, _, e = Apply(n, []Operation{{Type: "import_captions", TargetID: "a", Language: "en", Captions: caps}})
	if e != nil || len(n.Captions) != 102 {
		t.Fatalf("dedupe: %v %d", e, len(n.Captions))
	}
}
func TestImportCaptionsExtendsExistingTimingGroup(t *testing.T) {
	d := baseDoc()
	d.TimingLinks = []Group{{ID: "g", Members: []string{"a", "b"}}}
	c := Caption{SegmentID: "a", Text: "x", StartUS: 1, EndUS: 2, Language: "en", SourceVideoID: "v", SourceStartUS: 1, SourceEndUS: 2}
	n, _, e := Apply(d, []Operation{{Type: "import_captions", TargetID: "a", Captions: []Caption{c}}})
	if e != nil || len(n.TimingLinks) != 1 || !contains(n.TimingLinks[0].Members, n.Captions[1].ID) {
		t.Fatalf("group: %#v %v", n, e)
	}
}

func TestImportRollingYouTubeFixtureHasReadableNonoverlappingCues(t *testing.T) {
	raw, err := os.ReadFile("../../pkg/captions/testdata/youtube-auto.vtt")
	if err != nil {
		t.Fatal(err)
	}
	cues, err := parseImportCues(nil, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 2 {
		t.Fatalf("committed rolling lines changed: %+v", cues)
	}
	var previous float64
	for _, cue := range cues {
		if cue.End-cue.Start < 0.3 || cue.Start < previous {
			t.Fatalf("flash/overlap survived: %+v", cues)
		}
		previous = cue.End
	}
	if cues[0].Start != .24 || cues[0].End != 2.47 || cues[1].Start != 2.48 || cues[1].End != 3.83 {
		t.Fatalf("wrong spoken intervals: %+v", cues)
	}
	for i, count := range []int{4, 5} {
		words, ok := selectVerifiedImportWords(cues[i], 0, 4_000_000)
		if !ok || len(words) != count || *words[0].Start != cues[i].Start || *words[count-1].End != cues[i].End {
			t.Fatalf("lost inline word intervals: %+v", cues[i])
		}
	}
	seg := Segment{SourceInUS: 2500000, DurationUS: 2500000}
	for _, cue := range cues {
		start, end, ok := importCueBounds(cue, seg)
		if ok && (start < 2500000 || end > 5000000 || end-start < 300000) {
			t.Fatalf("invalid imported interval: %d-%d", start, end)
		}
	}
	if _, _, ok := importCueBounds(cues[1], Segment{SourceInUS: 3510000, DurationUS: 100000}); ok {
		t.Fatal("unreadable segment-edge fragment was imported")
	}
}

func TestImportFlashNormalizationSortsAndDoesNotSwallowOrdinaryRepeats(t *testing.T) {
	duplicate := normalizeSourceImportCues([]sourceImportCue{{Start: 0, End: 2, Text: "Repeated line"}, {Start: 2, End: 2.01, Text: "Repeated line"}, {Start: 2.01, End: 3, Text: "Next line"}})
	if len(duplicate) != 2 || duplicate[0].Start != 0 || duplicate[0].End != 2.01 || duplicate[1].Start != 2.01 {
		t.Fatalf("rolling flash duplicate remained: %+v", duplicate)
	}

	cues := normalizeSourceImportCues([]sourceImportCue{{Start: 4, End: 5, Text: "Again"}, {Start: 1, End: 2, Text: "Again"}, {Start: 6, End: 6.01, Text: "Flash"}, {Start: 8, End: 9, Text: "Next"}})
	if len(cues) != 4 || cues[0].Start != 1 || cues[1].Start != 4 || cues[2].End != 8 {
		t.Fatalf("normal repeats or ordering changed: %+v", cues)
	}
	sameStart := normalizeSourceImportCues([]sourceImportCue{{Start: 1, End: 1.01, Text: "unusable flash"}, {Start: 1, End: 2, Text: "complete caption"}})
	if len(sameStart) != 1 || sameStart[0].Text != "complete caption" || sameStart[0].End != 2 {
		t.Fatalf("equal-start flash invented overlap: %+v", sameStart)
	}
	capGap := normalizeSourceImportCues([]sourceImportCue{{Start: 1, End: 1.01, Text: "Short"}, {Start: 20, End: 21, Text: "Later"}})
	if capGap[0].End != 6 {
		t.Fatalf("flash exceeded five seconds: %+v", capGap)
	}
	closeNext := normalizeSourceImportCues([]sourceImportCue{{Start: 1, End: 1.01, Text: "unreadable"}, {Start: 1.1, End: 2, Text: "normal"}})
	if len(closeNext) != 1 || closeNext[0].Text != "normal" {
		t.Fatalf("short fragment overlapped next caption: %+v", closeNext)
	}
}

func TestImportFlashNormalizationPreservesVerifiedWordTimes(t *testing.T) {
	cue := sourceImportCue{Start: 1, End: 1.1, Text: "Yes", Words: []sourceImportWord{{Text: "Yes", Start: f64ptr(1), End: f64ptr(1.1)}}}
	got := normalizeSourceImportCues([]sourceImportCue{cue})
	if len(got) != 1 || got[0].Start != 1 || got[0].End != 1.1 || len(got[0].Words) != 1 {
		t.Fatalf("verified timing was expanded: %+v", got)
	}
	start, end, ok := importCueBounds(got[0], Segment{SourceInUS: 0, DurationUS: 2000000})
	if !ok || start != 1000000 || end != 1100000 {
		t.Fatalf("verified word lost: %d-%d %v", start, end, ok)
	}
}

func TestImportNormalizedWordJSON(t *testing.T) {
	const data = `[{"start":1,"end":1.25,"text":"Hi folks","words":[{"w":"Hi","start":1,"end":1.1},{"word":"folks","start":1.1,"end":1.25}]}]`
	for _, raw := range []string{data, `{"cues":` + data + `}`} {
		cues, err := parseImportCues([]byte(raw), "")
		if err != nil || len(cues) != 1 || cues[0].End != 1.25 {
			t.Fatalf("timed cue lost or expanded: %+v, err %v", cues, err)
		}
		words, ok := selectVerifiedImportWords(cues[0], 1000000, 1250000)
		if !ok || len(words) != 2 || words[0].Text != "Hi" || *words[0].End != 1.1 || words[1].Text != "folks" {
			t.Fatalf("stored word timings lost: %+v", words)
		}
	}
}

func TestSourceCaptionRateUsesProjectAndSourceClocks(t *testing.T) {
	seg := Segment{StartUS: 5_000_000, SourceInUS: 10_000_000, DurationUS: 2_000_000, Speed: 2}
	cue := sourceImportCue{Start: 12, End: 15, Text: "one two"}
	start, end, ok := importCueBounds(cue, seg)
	if !ok || start != 12_000_000 || end != 14_000_000 {
		t.Fatalf("fast cut clipped the second half of the source: %d-%d", start, end)
	}
	c := Caption{SourceStartUS: start, SourceEndUS: end, StartUS: importProjectTime(seg, start), EndUS: importProjectTime(seg, end)}
	if c.StartUS != 6_000_000 || c.EndUS != 7_000_000 {
		t.Fatalf("incorrect caption clock: %+v", c)
	}
	word := Word{StartUS: importProjectTime(seg, 12_500_000), EndUS: importProjectTime(seg, 13_000_000)}
	if word.StartUS != 6_250_000 || word.EndUS != 6_500_000 {
		t.Fatalf("incorrect word clock: %+v", word)
	}
	if a, b := sourceBoundsForWords(c, word, word); a != 12_500_000 || b != 13_000_000 {
		t.Fatalf("teaser lost source bounds: %d-%d", a, b)
	}
	seg.Speed = .5
	if _, _, ok := importCueBounds(sourceImportCue{Start: 11, End: 12}, seg); ok {
		t.Fatal("slow segment imported words outside the source window")
	}
}
