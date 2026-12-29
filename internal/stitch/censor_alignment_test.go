package stitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

type testCueAligner struct {
	result      alignment.Result
	err         error
	knownCounts []int
	requestText []string
}

func (a *testCueAligner) Align(_ context.Context, request alignment.Request) (alignment.Result, error) {
	a.knownCounts = append(a.knownCounts, len(request.Known))
	a.requestText = append(a.requestText, request.Text)
	return a.result, a.err
}

func TestCensorAlignmentRepairsProductionMissingWordCue(t *testing.T) {
	const original = `[{"start":25420.16,"end":25422.58,"text":"But any shit you get there also, this is why I really","speaker":"speaker-a","words":[{"text":"But","start":25420.16,"end":25420.25},{"text":"any","start":25420.25,"end":25420.36},{"text":"you","start":25420.40,"end":25420.54},{"text":"get","start":25420.54,"end":25420.7},{"text":"there","start":25420.7,"end":25420.9},{"text":"also","start":25420.9,"end":25421.08},{"text":"this","start":25421.08,"end":25421.2},{"text":"is","start":25421.2,"end":25421.28},{"text":"why","start":25421.28,"end":25421.42},{"text":"I","start":25421.42,"end":25421.52},{"text":"really","start":25421.52,"end":25421.75}]}]`
	cues, err := censor.LoadRich([]byte(original))
	if err != nil {
		t.Fatal(err)
	}
	opts := censor.Options{Enabled: true, Moderate: true, Mode: "silence", Mask: "asterisks", PadMS: 0}
	cut := censor.Cut{SegmentID: "cut", VideoID: "abddd4f8-cffd-526b-b723-a661f4ce1aea", SourceStart: 25245.3, ExportStart: 0, Duration: 240.4}
	before, err := ResolveCensorCut(cues, opts, cut)
	if err != nil || len(before.Unaligned) != 1 || before.Unaligned[0].Word != "shit" {
		t.Fatalf("expected production missing-word failure, got %#v, %v", before, err)
	}
	words := []alignment.Word{
		{Text: "But", StartUS: 25_420_160_000, EndUS: 25_420_250_000},
		{Text: "any", StartUS: 25_420_250_000, EndUS: 25_420_360_000},
		{Text: "shit", StartUS: 25_420_360_000, EndUS: 25_420_400_000},
		{Text: "you", StartUS: 25_420_400_000, EndUS: 25_420_540_000},
		{Text: "get", StartUS: 25_420_540_000, EndUS: 25_420_700_000},
		{Text: "there", StartUS: 25_420_700_000, EndUS: 25_420_900_000},
		{Text: "also", StartUS: 25_420_900_000, EndUS: 25_421_080_000},
		{Text: "this", StartUS: 25_421_080_000, EndUS: 25_421_200_000},
		{Text: "is", StartUS: 25_421_200_000, EndUS: 25_421_280_000},
		{Text: "why", StartUS: 25_421_280_000, EndUS: 25_421_420_000},
		{Text: "I", StartUS: 25_421_420_000, EndUS: 25_421_520_000},
		{Text: "really", StartUS: 25_421_520_000, EndUS: 25_421_750_000},
	}
	updated, err := replaceCueWords([]byte(original), 0, words)
	if err != nil {
		t.Fatal(err)
	}
	updated, err = mergeCueWords([]byte(original), updated, map[int]struct{}{0: {}})
	if err != nil {
		t.Fatal(err)
	}
	var preserved struct {
		Speaker string `json:"speaker"`
	}
	var decoded []map[string]json.RawMessage
	if err := json.Unmarshal(updated, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(decoded[0]["speaker"], &preserved.Speaker); err != nil || preserved.Speaker != "speaker-a" {
		t.Fatalf("cue metadata was lost: %q, %v", preserved.Speaker, err)
	}
	afterCues, err := censor.LoadRich(updated)
	if err != nil {
		t.Fatal(err)
	}
	after, err := ResolveCensorCut(afterCues, opts, cut)
	if err != nil || len(after.Unaligned) != 0 || len(after.Intervals) != 1 {
		t.Fatalf("aligned production cue did not resolve a beep: %#v, %v", after, err)
	}
}

func TestCensorAlignmentFailsClosedWithoutPersistableResult(t *testing.T) {
	const original = `[{"start":10,"end":11,"text":"fuck you"}]`
	cues, err := censor.LoadRich([]byte(original))
	if err != nil {
		t.Fatal(err)
	}
	transcript := &alignmentTranscript{
		videoID: "video", path: "/downloads/video/source.mp4", lang: "en",
		baseRaw: []byte(original), cues: cues, align: map[int]struct{}{0: {}},
	}
	if err := alignTranscriptCues(context.Background(), &testCueAligner{err: errors.New("alignment unavailable")}, transcript, censor.Options{Enabled: true}); err == nil {
		t.Fatal("missing forced alignment should reject the export")
	}
	if len(transcript.aligned) != 0 || string(transcript.baseRaw) != original {
		t.Fatalf("failed alignment produced persisted data: aligned=%q base=%q", transcript.aligned, transcript.baseRaw)
	}
}

func TestCensorAlignmentCanonicalizesObfuscatedTokenAndRestoresSourceSurface(t *testing.T) {
	const original = `[{"start":10,"end":11,"text":"we said f*ck today","speaker":"speaker-a"}]`
	cues, err := censor.LoadRich([]byte(original))
	if err != nil {
		t.Fatal(err)
	}
	transcript := &alignmentTranscript{
		videoID: "video", path: "/downloads/video/source.mp4", lang: "en",
		baseRaw: []byte(original), cues: cues, align: map[int]struct{}{0: {}},
	}
	opts := censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 0}
	aligner := &testCueAligner{result: alignment.Result{Words: []alignment.Word{
		{Text: "we", StartUS: 10_050_000, EndUS: 10_150_000},
		{Text: "said", StartUS: 10_160_000, EndUS: 10_300_000},
		{Text: "fuck", StartUS: 10_310_000, EndUS: 10_550_000},
		{Text: "today", StartUS: 10_560_000, EndUS: 10_850_000},
	}}}
	if err := alignTranscriptCues(context.Background(), aligner, transcript, opts); err != nil {
		t.Fatal(err)
	}
	if len(aligner.requestText) != 1 || aligner.requestText[0] != "we said fuck today" {
		t.Fatalf("aligner text = %v", aligner.requestText)
	}
	merged, err := mergeCueWords(transcript.baseRaw, transcript.aligned, transcript.align)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := censor.LoadRich(merged)
	if err != nil {
		t.Fatal(err)
	}
	if got := recovered[0].Words[2].Text; got != "f*ck" {
		t.Fatalf("stored surface = %q; want f*ck", got)
	}
	resolved, err := ResolveCensorCut(recovered, opts, censor.Cut{SegmentID: "cut", VideoID: "video", SourceStart: 10, Duration: 1})
	if err != nil || len(resolved.Unaligned) != 0 || len(resolved.Intervals) != 1 {
		t.Fatalf("canonicalized source token did not resolve with its aligned time: %#v, %v", resolved, err)
	}
}

func TestCensorRecoveryUsesFrameResolvedSourceBoundary(t *testing.T) {
	const cueStart, cueEnd = 15477.04, 15482.08
	cues := []censor.RichCue{{Start: cueStart, End: cueEnd, Text: "f*ck"}}
	opts := censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 60}
	doc := Document{
		FPS: 30,
		Segments: []Segment{{
			ID: "after-omitted-cue", Type: "video", VideoID: "source",
			StartUS: 0, SourceInUS: 15_482_080_000, DurationUS: 1_000_000,
		}},
	}

	raw := censor.Cut{SegmentID: "after-omitted-cue", VideoID: "source", SourceStart: 15_482.08, Duration: 1}
	beforeSnap, err := ResolveCensorCut(cues, opts, raw)
	if err != nil || len(beforeSnap.Unaligned) != 0 {
		t.Fatalf("raw cut unexpectedly overlaps boundary cue: %#v, %v", beforeSnap, err)
	}

	cuts := resolvedCensorCuts(doc)
	if len(cuts) != 1 || cuts[0].SourceStart >= cueEnd {
		t.Fatalf("expected frame snapping to move the cut into the boundary cue: %#v", cuts)
	}
	afterSnap, err := ResolveCensorCut(cues, opts, cuts[0])
	if err != nil || len(afterSnap.Unaligned) != 1 || afterSnap.Unaligned[0].Word != "f*ck" {
		t.Fatalf("resolved cut did not expose the untimed boundary word for recovery: %#v, %v", afterSnap, err)
	}
}

func TestCensorCutsUseSplitAudioInsteadOfPicture(t *testing.T) {
	doc := Document{FPS: 30, Segments: []Segment{{
		ID: "cold-open", Type: "video", VideoID: "source",
		StartUS: 2_000_000, SourceInUS: 10_000_000, DurationUS: 7_300_000,
		AudioSplit: true, AudioInUS: 9_500_000, AudioOutUS: 16_500_000,
	}}}
	cuts := ExportSourceCuts(doc, RenderOptions{})
	if len(cuts) != 1 || cuts[0].SourceStart != 9.5 || cuts[0].ExportStart != 1.5 || cuts[0].Duration != 7 {
		t.Fatalf("unexpected split-audio cut: %#v", cuts)
	}
	wordStart, wordEnd := 9.6, 9.8
	cues := []censor.RichCue{
		{Start: 9.55, End: 9.9, Text: "fuck", Words: []censor.RichWord{{Text: "fuck", Start: &wordStart, End: &wordEnd}}},
		{Start: 17.08, End: 17.2, Text: "fuck"},
	}
	result, err := ResolveCensorCut(cues, censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 60}, cuts[0])
	if err != nil || len(result.Unaligned) != 0 || len(result.Intervals) != 1 || result.Intervals[0].WordStartUS != 1_600_000 {
		t.Fatalf("wrong audible censor evidence: %+v, %v", result, err)
	}
}

func TestCensorAlignmentExpandsCueEnvelopeForValidContextWord(t *testing.T) {
	const original = `[{"start":10,"end":11,"text":"fuck now","speaker":"speaker-b","words":[{"text":"fuck","start":10.5,"end":10.7},{"text":"now","start":10.1,"end":10.2}]},{"start":15,"end":16,"text":"quiet words","speaker":"speaker-c","words":[{"text":"quiet","start":15.2,"end":15.4},{"text":"words","start":15.5,"end":15.8}]}]`
	cues, err := censor.LoadRich([]byte(original))
	if err != nil {
		t.Fatal(err)
	}
	transcript := &alignmentTranscript{
		videoID: "video", path: "/downloads/video/source.mp4", lang: "en",
		baseRaw: []byte(original), cues: cues, align: map[int]struct{}{0: {}},
	}
	result := alignment.Result{Words: []alignment.Word{
		{Text: "fuck", StartUS: 9_200_000, EndUS: 9_400_000},
		{Text: "now", StartUS: 9_500_000, EndUS: 9_700_000},
	}}
	opts := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks", PadMS: 0}
	aligner := &testCueAligner{result: result}
	if err := alignTranscriptCues(context.Background(), aligner, transcript, opts); err != nil {
		t.Fatal(err)
	}
	if len(aligner.knownCounts) != 0 {
		t.Fatalf("stored word times were sent to the aligner: %v", aligner.knownCounts)
	}
	recovered, err := censor.LoadRich(transcript.aligned)
	if err != nil {
		t.Fatal(err)
	}
	if recovered[0].Start != 10 || recovered[0].End != 11 {
		t.Fatalf("cue envelope = [%v,%v], want [10,11]", recovered[0].Start, recovered[0].End)
	}
	if len(recovered[0].Words) != 2 || recovered[0].Words[0].Start == nil || *recovered[0].Words[0].Start != 10.5 {
		t.Fatalf("stored word time moved: %#v", recovered[0].Words)
	}
	var originalCues, mergedCues []json.RawMessage
	if err := json.Unmarshal(transcript.baseRaw, &originalCues); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(transcript.aligned, &mergedCues); err != nil {
		t.Fatal(err)
	}
	if len(originalCues) != 2 || len(mergedCues) != 2 || !bytes.Equal(originalCues[1], mergedCues[1]) {
		t.Fatalf("untouched source cue changed: before=%s after=%s", originalCues[1], mergedCues[1])
	}
	resolved, err := ResolveCensorCut(recovered, opts, censor.Cut{SegmentID: "cut", VideoID: "video", SourceStart: 10, Duration: 1})
	if err != nil || len(resolved.Unaligned) != 0 || len(resolved.Intervals) != 1 {
		t.Fatalf("stored word time did not pass production resolver: %#v, %v", resolved, err)
	}
	var decoded []map[string]json.RawMessage
	if err := json.Unmarshal(transcript.aligned, &decoded); err != nil {
		t.Fatal(err)
	}
	var speaker string
	if err := json.Unmarshal(decoded[0]["speaker"], &speaker); err != nil || speaker != "speaker-b" {
		t.Fatalf("cue metadata was not preserved: %q, %v", speaker, err)
	}
}
