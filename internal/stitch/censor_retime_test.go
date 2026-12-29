package stitch

import (
	"bytes"
	"context"
	"math"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestRetimeLeavesStoredWordTimesAlone(t *testing.T) {
	raw := []byte(`[{"start":5352.66,"end":5354.4,"text":"And they're gonna light my ass up.","words":[{"text":"And","start":5352.66,"end":5352.83},{"text":"they're","start":5352.83,"end":5353.23},{"text":"gonna","start":5353.23,"end":5353.51},{"text":"light","start":5353.51,"end":5353.79},{"text":"my","start":5353.79,"end":5353.9},{"text":"ass","start":5353.9,"end":5354.06},{"text":"up.","start":5354.07,"end":5354.4}]}]`)
	before := append([]byte(nil), raw...)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	opt := censor.Options{Enabled: true, Moderate: true, Mode: "tone", Mask: "asterisks", PadMS: 60, ToneHz: 1000}
	cut := censor.Cut{SegmentID: "lf-c", VideoID: "v", SourceStart: 4941.45, ExportStart: 208.42, Duration: 450.85}
	stored := &alignmentTranscript{baseRaw: raw, cues: cues, align: map[int]struct{}{}}
	if err := selectCensorAlignmentCues(stored, opt, cut); err != nil || len(stored.align) != 0 {
		t.Fatalf("stored word times were sent back through export alignment: %v %v", stored.align, err)
	}
	playback := &alignmentTranscript{baseRaw: raw, cues: cues, align: map[int]struct{}{}}
	if err := selectCensorPlaybackCues(playback, opt, cut); err != nil || len(playback.align) != 0 {
		t.Fatalf("playback realigned a timed word: %v %v", playback.align, err)
	}

	us := func(sec float64) int64 { return int64(math.Round(sec * 1e6)) }
	aligner := &testCueAligner{result: alignment.Result{Words: []alignment.Word{
		{Text: "And", StartUS: us(5352.643), EndUS: us(5352.703)},
		{Text: "they're", StartUS: us(5352.724), EndUS: us(5352.865)},
		{Text: "gonna", StartUS: us(5352.885), EndUS: us(5353.026)},
		{Text: "light", StartUS: us(5353.046), EndUS: us(5353.248)},
		{Text: "my", StartUS: us(5353.268), EndUS: us(5353.429)},
		{Text: "ass", StartUS: us(5353.55), EndUS: us(5353.711)},
		{Text: "up.", StartUS: us(5353.873), EndUS: us(5353.933)},
	}}}
	got := RetimeFlaggedCues(context.Background(), aligner, raw, "/downloads/source.mp4", "en", opt, []censor.Cut{cut})
	if !bytes.Equal(raw, before) {
		t.Fatal("transcript bytes changed")
	}
	if len(aligner.requestText) != 0 {
		t.Fatalf("timed cue was sent to the aligner: %v", aligner.requestText)
	}
	if math.Abs(wordStart(t, got, "ass")-5353.9) > 0.001 {
		t.Fatalf("stored ass moved: %v", wordStart(t, got, "ass"))
	}
	resolution, err := ResolveCensorCut(got, opt, cut)
	if err != nil || len(resolution.Intervals) != 1 || resolution.Intervals[0].Word != "ass" {
		t.Fatalf("beep = %+v, %v", resolution, err)
	}
	iv := resolution.Intervals[0]
	srcStart := cut.SourceStart + float64(iv.WordStartUS)/1e6 - cut.ExportStart
	if math.Abs(srcStart-5353.9) > 0.001 {
		t.Fatalf("beep left the stored word: %.3f", srcStart)
	}

	quiet := &testCueAligner{result: aligner.result}
	missed := RetimeFlaggedCues(context.Background(), quiet, raw, "/downloads/source.mp4", "en", opt, []censor.Cut{{SourceStart: 10, Duration: 2}})
	if len(quiet.requestText) != 0 {
		t.Fatal("cue outside the cut was aligned")
	}
	if wordStart(t, missed, "ass") < 5353.89 {
		t.Fatal("an unrelated cut moved the stored word")
	}
}

func TestRetimeDoesNotInventAWordTime(t *testing.T) {
	raw := []byte(`[{"start":5352.66,"end":5354.4,"text":"And they're gonna light my ass up."}]`)
	opt := censor.Options{Enabled: true, Moderate: true, Mode: "tone", Mask: "asterisks", PadMS: 60, ToneHz: 1000}
	cut := censor.Cut{SegmentID: "lf-c", VideoID: "v", SourceStart: 4941.45, ExportStart: 208.42, Duration: 450.85}
	us := func(sec float64) int64 { return int64(math.Round(sec * 1e6)) }
	aligner := &testCueAligner{result: alignment.Result{Words: []alignment.Word{
		{Text: "And", StartUS: us(5352.643), EndUS: us(5352.703)},
		{Text: "they're", StartUS: us(5352.724), EndUS: us(5352.865)},
		{Text: "gonna", StartUS: us(5352.885), EndUS: us(5353.026)},
		{Text: "light", StartUS: us(5353.046), EndUS: us(5353.248)},
		{Text: "my", StartUS: us(5353.268), EndUS: us(5353.429)},
		{Text: "ass", StartUS: us(5353.55), EndUS: us(5353.711)},
		{Text: "up", StartUS: us(5353.873), EndUS: us(5353.933)},
	}}}
	got := RetimeFlaggedCues(context.Background(), aligner, raw, "/downloads/source.mp4", "en", opt, []censor.Cut{cut})
	if len(aligner.requestText) != 0 {
		t.Fatalf("cue was sent to the aligner: %v", aligner.requestText)
	}
	if len(got) != 1 || len(got[0].Words) != 0 || got[0].Text != "And they're gonna light my ass up." {
		t.Fatalf("stored cue changed: %#v", got)
	}
}

func TestRetimeKeepsStoredTimesWhenAlignmentFails(t *testing.T) {
	raw := []byte(`[{"start":5352.66,"end":5354.4,"text":"And they're gonna light my ass up.","words":[{"text":"ass","start":5353.9,"end":5354.06}]}]`)
	aligner := &testCueAligner{err: context.DeadlineExceeded}
	opt := censor.Options{Enabled: true, Moderate: true, Mode: "tone", Mask: "asterisks", PadMS: 60, ToneHz: 1000}
	got := RetimeFlaggedCues(context.Background(), aligner, raw, "/downloads/source.mp4", "en", opt, []censor.Cut{{SourceStart: 4941.45, Duration: 450.85}})
	if math.Abs(wordStart(t, got, "ass")-5353.9) > 0.001 {
		t.Fatalf("stored ass moved on aligner failure: %v", wordStart(t, got, "ass"))
	}
	skipped := &testCueAligner{err: context.DeadlineExceeded}
	kept := RetimeFlaggedCues(context.Background(), skipped, raw, "", "en", opt, []censor.Cut{{SourceStart: 4941.45, Duration: 450.85}})
	if len(skipped.requestText) != 0 || math.Abs(wordStart(t, kept, "ass")-5353.9) > 0.001 {
		t.Fatal("missing media path called the aligner")
	}
}

func TestPlaybackCutsNearKeepThePlayheadSegment(t *testing.T) {
	doc := Document{Version: CurrentVersion, FPS: 24, Width: 1920, Height: 1080, Segments: []Segment{
		{ID: "a", Type: "video", VideoID: "v", StartUS: 0, SourceInUS: 4_675_300_000, DurationUS: 184_660_000},
		{ID: "c", Type: "video", VideoID: "v", StartUS: 208_420_000, SourceInUS: 4_941_450_000, DurationUS: 450_850_000},
	}}
	cuts := playbackCutsNear(doc, 620_870_000, censorPlaybackWindowUS)
	if len(cuts) != 1 || cuts[0].SegmentID != "c" {
		t.Fatalf("cuts = %+v", cuts)
	}
	if cuts[0].SourceStart > 5353.9 || cuts[0].SourceStart+cuts[0].Duration < 5353.9 {
		t.Fatalf("playhead window missed the word: %+v", cuts[0])
	}
}

func wordStart(t *testing.T, cues []censor.RichCue, text string) float64 {
	t.Helper()
	for _, cue := range cues {
		for _, word := range cue.Words {
			if word.Text == text && word.Start != nil {
				return *word.Start
			}
		}
	}
	t.Fatalf("missing word %q", text)
	return 0
}
