package encode

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestMaskCaptionDocumentKeepsTheSnapshot(t *testing.T) {
	d := stitch.Document{Captions: []stitch.Caption{{
		ID:    "c",
		Text:  "what the fuck",
		Words: []stitch.Word{{Text: "what"}, {Text: "the"}, {Text: "fuck"}},
	}}}
	o := censor.Options{Enabled: true, Mask: "asterisks"}
	o.Normalize()
	out := maskCaptionDocument(d, o)
	if out.Captions[0].Text != "what the ****" || out.Captions[0].Words[2].Text != "****" {
		t.Fatalf("masked %#v", out.Captions[0])
	}
	if d.Captions[0].Text != "what the fuck" || d.Captions[0].Words[2].Text != "fuck" {
		t.Fatal("source caption was rewritten")
	}
	off := maskCaptionDocument(d, censor.Options{})
	if off.Captions[0].Text != "what the fuck" {
		t.Fatal("disabled mask changed text")
	}
}

func TestMissingWordTimingsErrorNamesVideoAndTitle(t *testing.T) {
	err := missingWordTimingsError("video-123", "A Title")
	if want := `censor: video video-123 "A Title" has no word timings; re-transcribe it`; err.Error() != want {
		t.Fatalf("got %q, want %q", err, want)
	}
}

func TestSegmentCensorBeepsWordAtExportOffset(t *testing.T) {
	opt := censor.Options{Enabled: true, Moderate: true, Mode: "tone", Mask: "asterisks", PadMS: 60, ToneHz: 1000}
	opt.Normalize()
	const (
		T    = 10.0
		tend = 10.4
		S    = 8.0
		E    = 2.0
		dur  = 5.0
	)
	pad := opt.PadMS / 1000
	fuckS, fuckE := T, tend
	outS, outE := 30.0, 30.2
	cues := []censor.RichCue{{
		Start: 0, End: 40, Text: "aa fuck bb shit",
		Words: []censor.RichWord{
			{Text: "fuck", Start: &fuckS, End: &fuckE},
			{Text: "shit", Start: &outS, End: &outE},
		},
	}}
	spans, err := segmentCensorSpans(cues, opt, time.Duration(S*float64(time.Second)), time.Duration(dur*float64(time.Second)))
	if err != nil || len(spans) != 1 || spans[0].Word != "fuck" || spans[0].Kind != "word" {
		t.Fatalf("spans %#v err %v", spans, err)
	}
	if math.Abs(spans[0].Start-((T-S)-pad)) > 1e-6 || math.Abs(spans[0].End-((tend-S)+pad)) > 1e-6 {
		t.Fatalf("segment beep %#v", spans[0])
	}
	shared, err := stitch.CensorIntervalsForCut(cues, opt, censor.Cut{SegmentID: "seg", SourceStart: S, ExportStart: 0, Duration: dur})
	if err != nil || len(shared) != len(spans) {
		t.Fatalf("shared intervals %#v err %v", shared, err)
	}
	if math.Abs(float64(shared[0].StartUS)/1e6-spans[0].Start) > 1e-6 || math.Abs(float64(shared[0].EndUS)/1e6-spans[0].End) > 1e-6 {
		t.Fatalf("preview interval [%d,%d) differs from export span %#v", shared[0].StartUS, shared[0].EndUS, spans[0])
	}
	placed := censor.Place(censor.WordHits(cues, opt), []censor.Cut{{
		SegmentID: "seg", SourceStart: S, ExportStart: E, Duration: dur,
	}}, pad)
	var beep *censor.Beep
	for i := range placed {
		if placed[i].Word == "shit" {
			t.Fatal("word outside the segment was beeped")
		}
		if placed[i].Word == "fuck" {
			beep = &placed[i]
		}
	}
	if beep == nil || beep.Partial {
		t.Fatalf("missing beep %#v", placed)
	}
	if math.Abs(beep.WordStart-(E+(T-S))) > 1e-6 || math.Abs(beep.WordEnd-(E+(tend-S))) > 1e-6 {
		t.Fatalf("word timeline %#v", *beep)
	}
	if math.Abs(beep.Start-(E+(T-S)-pad)) > 1e-6 || math.Abs(beep.End-(E+(tend-S)+pad)) > 1e-6 {
		t.Fatalf("beep %#v", *beep)
	}
	if math.Abs(beep.Delta-(-pad)) > 1e-6 {
		t.Fatalf("delta %v", beep.Delta)
	}
}

func TestClipExportCropOnlyNeedsNoTranscript(t *testing.T) {
	spec := []byte(`{"format":"mp4","filters":[{"type":"crop","params":{"crop_id":"square"}},{"type":"scale","params":{"width":1440,"height":1440}}]}`)
	// Neither the database nor a media probe is available to the censor pass.
	cleanup, err := applyClipExport(context.Background(), nil, nil, spec, "mp4", "", "source", 158, 12.75)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
}

func TestNewCensorJobOmitsUnsetCensor(t *testing.T) {
	plain := []byte(`{"format":"mp4","quality":"high","caption_mode":"none","scope":"all"}`)
	if job := newCensorJob(nil, plain); job != nil {
		t.Fatalf("omitted censor yielded mode %q enabled %v", job.opt.Mode, job.opt.Enabled)
	}
	if job := newCensorJob(nil, nil); job != nil {
		t.Fatal("empty render options built a censor job")
	}
	if job := newCensorJob(nil, []byte(`{"censor":{"enabled":false,"mode":"tone","tone_hz":1000}}`)); job != nil {
		t.Fatalf("disabled tone still built a job: mode %q", job.opt.Mode)
	}

	tone := newCensorJob(nil, []byte(`{"format":"mp4","censor":{"enabled":true,"mode":"tone","mask":"asterisks","pad_ms":60,"tone_hz":1000}}`))
	if tone == nil || !tone.opt.Enabled || tone.opt.Mode != "tone" || tone.opt.Mask != "asterisks" || tone.opt.ToneHz != 1000 {
		t.Fatalf("tone job %#v", tone)
	}
	seedCensorWord(tone)
	seg := &ffmpeg.Segment{HasAudio: true, Duration: 5 * time.Second}
	if err := tone.apply(context.Background(), seg, "vid", 8*time.Second, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(seg.AudioFilters) != 1 || !strings.Contains(seg.AudioFilters[0], "sin(") || seg.CensorBed != "" {
		t.Fatalf("tone export %#v bed %q", seg.AudioFilters, seg.CensorBed)
	}

	silence := newCensorJob(nil, []byte(`{"censor":{"enabled":true,"mode":"silence","mask":"asterisks","pad_ms":60}}`))
	if silence == nil || silence.opt.Mode != "silence" || silence.opt.Mask != "asterisks" {
		t.Fatalf("silence job %#v", silence)
	}
	seedCensorWord(silence)
	muted := &ffmpeg.Segment{HasAudio: true, Duration: 5 * time.Second}
	if err := silence.apply(context.Background(), muted, "vid", 8*time.Second, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(muted.AudioFilters) != 1 || strings.Contains(muted.AudioFilters[0], "sin(") || muted.CensorBed != "" {
		t.Fatalf("silence export %#v bed %q", muted.AudioFilters, muted.CensorBed)
	}

	clip := newCensorJob(nil, []byte(`{"censor":{"enabled":true,"mode":"clip","mask":"asterisks","clip":"bed-1"}}`))
	if clip == nil || clip.opt.Mode != "clip" || clip.opt.Clip != "bed-1" || clip.opt.Mask != "asterisks" {
		t.Fatalf("clip job %#v", clip)
	}
}

func TestExplicitCensorOffAndSilenceOnBoundedAudio(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	off := censor.Options{Enabled: false}
	raw, err := json.Marshal(stitch.RenderOptions{Censor: &off})
	if err != nil {
		t.Fatal(err)
	}
	if got := newCensorJob(nil, raw); got != nil {
		t.Fatalf("explicit off created a censor job: %+v", got)
	}
	baseline, err := shortToneRMS(ctx, ffmpegPath, "aselect='between(t,0.06,0.14)',asetpts=N/SR/TB")
	if err != nil {
		t.Fatal(err)
	}
	offOutput, err := shortToneRMS(ctx, ffmpegPath, "aselect='between(t,0.06,0.14)',asetpts=N/SR/TB")
	if err != nil {
		t.Fatal(err)
	}
	if baseline <= 0 || math.Abs(offOutput/baseline-1) > 0.001 {
		t.Fatalf("explicit off changed output RMS: %.6f / %.6f", offOutput, baseline)
	}

	silence := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks", PadMS: 0}
	raw, err = json.Marshal(stitch.RenderOptions{Censor: &silence})
	if err != nil {
		t.Fatal(err)
	}
	job := newCensorJob(nil, raw)
	if job == nil {
		t.Fatal("enabled silence did not create a censor job")
	}
	start, end := .05, .15
	job.cues["fixture"] = []storedCue{{RichCue: censor.RichCue{Start: 0, End: .25, Text: "fuck", Words: []censor.RichWord{{Text: "fuck", Start: &start, End: &end}}}}}
	job.known["fixture"] = true
	segment := &ffmpeg.Segment{HasAudio: true, Duration: 250 * time.Millisecond}
	if err := job.apply(ctx, segment, "fixture", 0, 250*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if len(segment.AudioFilters) != 1 {
		t.Fatalf("silence filters = %#v", segment.AudioFilters)
	}
	inside, err := shortToneRMS(ctx, ffmpegPath, segment.AudioFilters[0]+",aselect='between(t,0.06,0.14)',asetpts=N/SR/TB")
	if err != nil {
		t.Fatal(err)
	}
	if inside > 1e-6 {
		t.Fatalf("silence mode left audio in censored interval: RMS %.8f", inside)
	}
	tone := censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 0, ToneHz: 1700}
	raw, err = json.Marshal(stitch.RenderOptions{Censor: &tone})
	if err != nil {
		t.Fatal(err)
	}
	job = newCensorJob(nil, raw)
	job.cues["fixture"] = []storedCue{{RichCue: censor.RichCue{Start: 0, End: .25, Text: "fuck", Words: []censor.RichWord{{Text: "fuck", Start: &start, End: &end}}}}}
	job.known["fixture"] = true
	segment = &ffmpeg.Segment{HasAudio: true, Duration: 250 * time.Millisecond}
	if err := job.apply(ctx, segment, "fixture", 0, 250*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if len(segment.AudioFilters) != 1 {
		t.Fatalf("tone filters = %#v", segment.AudioFilters)
	}
	toneRMS, err := shortToneRMS(ctx, ffmpegPath, segment.AudioFilters[0]+",aselect='between(t,0.06,0.14)',asetpts=N/SR/TB")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(toneRMS-0.075/math.Sqrt2) > .001 {
		t.Fatalf("tone mode has unexpected replacement level: RMS %.6f", toneRMS)
	}
	// Subtract the expected replacement waveform. Any surviving source audio
	// remains in the residual; a louder beep alone cannot satisfy this check.
	residual, err := shortToneRMS(ctx, ffmpegPath, segment.AudioFilters[0]+",aeval='val(ch)-0.075*sin(6.28318530718*1700*t)':c=same,aselect='between(t,0.06,0.14)',asetpts=N/SR/TB")
	if err != nil {
		t.Fatal(err)
	}
	if residual > 1e-6 {
		t.Fatalf("source audio survives replacement: RMS %.8f", residual)
	}
}

func TestOverlappingToneReplacesSpeech(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	spans := []censor.Span{{Start: 0.20, End: 0.55}, {Start: 0.40, End: 0.70}}
	filter := censor.ToneFilter(censor.ForAudio(spans), 1700)
	residual := filter + ",aeval='val(ch)-0.075*sin(6.28318530718*1700*t)':c=same,aselect='between(t,0.45,0.52)',asetpts=N/SR/TB"
	inside, err := toneWindowRMS(ctx, ffmpegPath, 1, residual)
	if err != nil {
		t.Fatal(err)
	}
	if inside > 1e-4 {
		t.Fatalf("overlapping tone left source speech: RMS %.8f", inside)
	}
	outside, err := toneWindowRMS(ctx, ffmpegPath, 1, filter+",aselect='between(t,0.80,0.90)',asetpts=N/SR/TB")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := toneWindowRMS(ctx, ffmpegPath, 1, "aselect='between(t,0.80,0.90)',asetpts=N/SR/TB")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(outside-plain) > 0.02 || plain <= 0 {
		t.Fatalf("dialogue outside the bleep changed: RMS %.6f plain %.6f", outside, plain)
	}
}

func toneWindowRMS(ctx context.Context, ffmpegPath string, seconds float64, filter string) (float64, error) {
	args := []string{"-v", "error", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1", "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=1000:duration=%.3f:sample_rate=48000", seconds)}
	if filter != "" {
		args = append(args, "-af", filter)
	}
	args = append(args, "-ac", "1", "-f", "f32le", "-")
	data, err := exec.CommandContext(ctx, ffmpegPath, args...).Output()
	if err != nil {
		return 0, err
	}
	var sum float64
	count := 0
	for offset := 0; offset+4 <= len(data); offset += 4 {
		value := math.Float32frombits(binary.LittleEndian.Uint32(data[offset : offset+4]))
		sum += float64(value * value)
		count++
	}
	if count == 0 {
		return 0, fmt.Errorf("ffmpeg returned no samples")
	}
	return math.Sqrt(sum / float64(count)), nil
}

func shortToneRMS(ctx context.Context, ffmpegPath, filter string) (float64, error) {
	args := []string{"-v", "error", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1", "-f", "lavfi", "-i", "sine=frequency=1000:duration=0.25:sample_rate=48000"}
	if filter != "" {
		args = append(args, "-af", filter)
	}
	args = append(args, "-ac", "1", "-f", "f32le", "-")
	data, err := exec.CommandContext(ctx, ffmpegPath, args...).Output()
	if err != nil {
		return 0, err
	}
	var sum float64
	count := 0
	for offset := 0; offset+4 <= len(data); offset += 4 {
		value := math.Float32frombits(binary.LittleEndian.Uint32(data[offset : offset+4]))
		sum += float64(value * value)
		count++
	}
	if count == 0 {
		return 0, fmt.Errorf("ffmpeg returned no samples")
	}
	return math.Sqrt(sum / float64(count)), nil
}

func seedCensorWord(job *censorJob) {
	wordS, wordE := 10.0, 10.4
	job.cues["vid"] = []storedCue{{
		RichCue: censor.RichCue{
			Start: 0, End: 40, Text: "aa fuck bb",
			Words: []censor.RichWord{{Text: "fuck", Start: &wordS, End: &wordE}},
		},
	}}
	job.known["vid"] = true
}

func TestCensorApplyMergesManualSpansOnlyInClipMode(t *testing.T) {
	tone := newCensorJob(nil, []byte(`{"censor":{"enabled":true,"mode":"tone","tone_hz":1000}}`))
	seedCensorWord(tone)
	seg := &ffmpeg.Segment{HasAudio: true, Duration: 2 * time.Second, ManualSpans: []censor.Span{{Start: 0.2, End: 0.4, Word: "hello"}}}
	if err := tone.apply(context.Background(), seg, "vid", 0, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(seg.AudioFilters) != 0 {
		t.Fatalf("tone mode should leave hand marks to the baked filter, got %#v", seg.AudioFilters)
	}

	clip := newCensorJob(nil, []byte(`{"censor":{"enabled":true,"mode":"clip","clip":"missing-bed"}}`))
	seedCensorWord(clip)
	manual := &ffmpeg.Segment{HasAudio: true, Duration: 2 * time.Second, ManualSpans: []censor.Span{{Start: 0.2, End: 0.4, Word: "hello"}}}
	err := clip.apply(context.Background(), manual, "vid", 0, 2*time.Second)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("clip mode should build a bed for the hand mark, got %v", err)
	}
}

func TestCensorExportClock(t *testing.T) {
	if exportClock(141) != "2:21" || exportClock(59) != "0:59" || exportClock(3661) != "1:01:01" || exportClock(3600) != "1:00:00" {
		t.Fatalf("%s %s %s %s", exportClock(141), exportClock(59), exportClock(3661), exportClock(3600))
	}
}

func TestCensorUnalignedWordStopsExportAtPreflight(t *testing.T) {
	opt := censor.Options{Enabled: true, Mode: "tone", PadMS: 60, ToneHz: 1000}
	opt.Normalize()
	const (
		video    = "a6d93c39"
		cueStart = 22528.40
		cueEnd   = 22530.40
	)
	cue := storedCue{RichCue: censor.RichCue{Start: cueStart, End: cueEnd, Text: "you faggot"}}
	spans, err := segmentCensorSpans([]censor.RichCue{cue.RichCue}, opt, time.Duration((cueStart-141)*float64(time.Second)), 200*time.Second)
	if err != nil || len(spans) != 0 {
		t.Fatalf("spans %#v err %v", spans, err)
	}

	job := seededCensorJob(opt, video, []storedCue{cue}, true)
	miss := &ffmpeg.Segment{HasAudio: true, Duration: time.Second}
	if err := job.apply(context.Background(), miss, video, 0, time.Second); err != nil {
		t.Fatalf("cut outside the cue failed: %v", err)
	}
	if len(miss.AudioFilters) != 0 {
		t.Fatalf("outside cut rendered %#v", miss.AudioFilters)
	}
	if err := job.preflight(); err != nil {
		t.Fatalf("outside cut failed preflight: %v", err)
	}

	start := time.Duration((cueStart - 141) * float64(time.Second))
	seg := &ffmpeg.Segment{HasAudio: true, Duration: 200 * time.Second}
	if err = job.apply(context.Background(), seg, video, start, seg.Duration); err != nil || len(seg.AudioFilters) != 0 {
		t.Fatalf("expected untimed word to reach preflight: %v filters %#v", err, seg.AudioFilters)
	}
	got := job.censorResult()
	if got.Status != "incomplete" || got.WordsFlagged != 1 || got.WordsAligned != 0 || len(got.FailedWords) != 0 || len(got.Spans) != 0 {
		t.Fatalf("%#v", got)
	}
	if err := job.preflight(); err == nil || !strings.Contains(err.Error(), "missing word timing") {
		t.Fatalf("expected source timing error before encode, got %v", err)
	}
}

func TestDanceCueUsesStoredWordTime(t *testing.T) {
	opt := censor.Options{Enabled: true, Mode: "silence", PadMS: 50, Extra: "dance"}
	opt.Normalize()
	missing := []censor.RichCue{{Start: 30.57, End: 35.57, Text: "You wanna dance"}}
	untimed := []censor.RichCue{{
		Start: 30.57, End: 35.57, Text: "You wanna dance",
		Words: []censor.RichWord{{Text: "You"}, {Text: "wanna"}, {Text: "dance"}},
	}}
	for _, cues := range [][]censor.RichCue{missing, untimed} {
		spans, err := segmentCensorSpans(cues, opt, 0, 40*time.Second)
		if err != nil || len(spans) != 0 {
			t.Fatalf("spans %#v err %v", spans, err)
		}
	}
	wordS, wordE := 31.0, 31.4
	job := seededCensorJob(opt, "vid", []storedCue{{
		RichCue: censor.RichCue{
			Start: 30.57, End: 35.57, Text: "You wanna dance",
			Words: []censor.RichWord{{Text: "dance", Start: &wordS, End: &wordE}},
		},
	}}, true)
	seg := &ffmpeg.Segment{HasAudio: true, Duration: 40 * time.Second}
	if err := job.apply(context.Background(), seg, "vid", 0, seg.Duration); err != nil {
		t.Fatal(err)
	}
	got := job.censorResult()
	if got.Status != "ok" || len(got.FallbackWords) != 0 || got.WordsAligned != 1 || len(got.Spans) != 1 {
		t.Fatalf("%#v", got)
	}
	if math.Abs(got.Spans[0].Start-(wordS-0.05)) > 1e-4 || math.Abs(got.Spans[0].End-(wordE+0.05)) > 1e-4 {
		t.Fatalf("timed span used the cue %#v", got.Spans[0])
	}
}

func TestSpeedTwoIncludesTheSecondHalfOfTheSourceRead(t *testing.T) {
	opt := censor.Options{Enabled: true, Mode: "tone", PadMS: 60, ToneHz: 1000}
	opt.Normalize()
	wordS, wordE := 12.0, 12.2
	job := seededCensorJob(opt, "vid", []storedCue{{
		RichCue: censor.RichCue{
			Start: 11, End: 13, Text: "say fuck",
			Words: []censor.RichWord{{Text: "fuck", Start: &wordS, End: &wordE}},
		},
	}}, true)
	seg := &ffmpeg.Segment{HasAudio: true, Duration: 2 * time.Second, Speed: 2}
	if err := job.apply(context.Background(), seg, "vid", 10*time.Second, seg.Duration); err != nil {
		t.Fatal(err)
	}
	got := job.censorResult()
	if got.Status != "ok" || len(got.Spans) != 1 {
		t.Fatalf("%#v", got)
	}
	if math.Abs(got.Spans[0].Start-0.94) > 1e-4 || math.Abs(got.Spans[0].End-1.16) > 1e-4 {
		t.Fatalf("source+2s did not land at export+1s %#v", got.Spans[0])
	}

	untimed := seededCensorJob(opt, "vid", []storedCue{{
		RichCue: censor.RichCue{Start: 12.5, End: 13.5, Text: "fuck"},
	}}, true)
	slow := &ffmpeg.Segment{HasAudio: true, Duration: 2 * time.Second}
	if err := untimed.apply(context.Background(), slow, "vid", 10*time.Second, slow.Duration); err != nil || len(slow.AudioFilters) != 0 {
		t.Fatalf("identity window err=%v filters=%#v", err, slow.AudioFilters)
	}
	fast := &ffmpeg.Segment{HasAudio: true, Duration: 2 * time.Second, Speed: 2}
	if err := untimed.apply(context.Background(), fast, "vid", 10*time.Second, fast.Duration); err != nil || len(fast.AudioFilters) != 0 {
		t.Fatalf("sped window err=%v filters=%#v", err, fast.AudioFilters)
	}
}

func TestExportGateAgreesOnAUsedRangeGap(t *testing.T) {
	opt := censor.Options{Enabled: true, Mode: "silence", PadMS: 50}
	opt.Normalize()
	inside := censor.RichCue{Start: 4, End: 6, Text: "he fucking left"}
	outside := censor.RichCue{Start: 40, End: 42, Text: "another fuck"}
	spans, err := segmentCensorSpans([]censor.RichCue{inside, outside}, opt, 0, 10*time.Second)
	if err != nil || len(spans) != 0 {
		t.Fatalf("untimed word stopped the cut: spans %#v err %v", spans, err)
	}
	if _, err := segmentCensorSpans([]censor.RichCue{outside}, opt, 0, 10*time.Second); err != nil {
		t.Fatalf("outside cut blocked the export: %v", err)
	}
	legacy := []byte(`{"enabled":true,"status":"ok","span_timebase":"export","words_flagged":20,"words_aligned":18,"fallback_words":["fucking"],"spans":[{"kind":"word","word":"fucking","start":1,"end":1.2}]}`)
	needs, reason := censor.NeedsReexport(legacy)
	if !needs || reason != "incomplete" {
		t.Fatalf("recheck needs=%v reason=%s", needs, reason)
	}
	if err := youtube.ValidateCensorEvidence(legacy); err == nil || !strings.Contains(err.Error(), "repair alignment and export again") {
		t.Fatalf("publish %v", err)
	}
	clean := []byte(`{"enabled":true,"status":"ok","span_timebase":"export","words_flagged":1,"words_aligned":1,"spans":[{"kind":"word","word":"fuck","start":1,"end":1.2}]}`)
	if needs, reason = censor.NeedsReexport(clean); needs || reason != "" {
		t.Fatalf("clean recheck needs=%v reason=%s", needs, reason)
	}
	if err := youtube.ValidateCensorEvidence(clean); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledCensorDoesNotFallbackBleep(t *testing.T) {
	opt := censor.Options{Enabled: false, Mode: "silence", Extra: "dance"}
	spans, err := segmentCensorSpans([]censor.RichCue{{Start: 30.57, End: 35.57, Text: "You wanna dance"}}, opt, 0, 40*time.Second)
	if err != nil || len(spans) != 0 {
		t.Fatalf("spans %#v err %v", spans, err)
	}
	if job := newCensorJob(nil, []byte(`{"censor":{"enabled":false,"extra":"dance","mode":"silence"}}`)); job != nil {
		t.Fatal("disabled censor built a job")
	}
}

func TestCensorLayoutCutsFlagSharedWordOnce(t *testing.T) {
	opt := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks", PadMS: 60, ToneHz: 1000}
	opt.Normalize()
	wordS, wordE := 12.2, 12.5
	job := seededCensorJob(opt, "vid", []storedCue{{
		RichCue: censor.RichCue{
			Start: 10, End: 16, Text: "say fuck now",
			Words: []censor.RichWord{{Text: "fuck", Start: &wordS, End: &wordE}},
		},
	}}, true)
	// Three cuts of one source range. The word sits in the overlap of the
	// first two and outside the third.
	cuts := []struct {
		start, dur float64
		want       bool
		spanStart  float64
		spanEnd    float64
	}{
		{start: 0, dur: 30, want: true, spanStart: wordS - 0.06, spanEnd: wordE + 0.06},
		{start: 11, dur: 4, want: true, spanStart: (wordS - 11) - 0.06, spanEnd: (wordE - 11) + 0.06},
		{start: 13, dur: 10, want: false},
	}
	for _, cut := range cuts {
		seg := &ffmpeg.Segment{HasAudio: true, Duration: time.Duration(cut.dur * float64(time.Second))}
		if err := job.apply(context.Background(), seg, "vid", time.Duration(cut.start*float64(time.Second)), seg.Duration); err != nil {
			t.Fatal(err)
		}
		if cut.want {
			if len(seg.AudioFilters) != 1 || strings.Contains(seg.AudioFilters[0], "sin(") {
				t.Fatalf("cut at %v filters %#v", cut.start, seg.AudioFilters)
			}
			continue
		}
		if len(seg.AudioFilters) != 0 || seg.CensorBed != "" {
			t.Fatalf("cut at %v rendered %#v", cut.start, seg.AudioFilters)
		}
	}
	got := job.censorResult()
	if got.Status != "ok" || got.WordsFlagged != 1 || got.WordsAligned != 1 || len(got.Spans) != 2 || len(got.FailedWords) != 0 {
		t.Fatalf("%#v", got)
	}
	for i, cut := range cuts {
		if !cut.want {
			continue
		}
		span := got.Spans[0]
		if i == 1 {
			span = got.Spans[1]
		}
		if span.Word != "fuck" || math.Abs(span.Start-cut.spanStart) > 1e-6 || math.Abs(span.End-cut.spanEnd) > 1e-6 {
			t.Fatalf("span %d %#v want %v–%v", i, span, cut.spanStart, cut.spanEnd)
		}
	}
}

func TestCensorValidStoredWordPadsEachSide(t *testing.T) {
	opt := censor.Options{Enabled: true, Mode: "tone", PadMS: 60, ToneHz: 1000}
	opt.Normalize()
	wordS, wordE := 10.0, 10.4
	job := seededCensorJob(opt, "vid", []storedCue{{
		RichCue: censor.RichCue{
			Start: 0, End: 40, Text: "what the fuck man",
			Words: []censor.RichWord{{Text: "fuck", Start: &wordS, End: &wordE}},
		},
	}}, true)
	seg := &ffmpeg.Segment{HasAudio: true, Duration: 20 * time.Second}
	if err := job.apply(context.Background(), seg, "vid", 0, seg.Duration); err != nil {
		t.Fatal(err)
	}
	if len(seg.AudioFilters) != 1 || !strings.Contains(seg.AudioFilters[0], "1000") {
		t.Fatalf("filters %#v", seg.AudioFilters)
	}
	got := job.censorResult()
	if got.Status != "ok" || got.Mode != "tone" || got.PadMS != 60 || got.WordsFlagged != 1 || got.WordsAligned != 1 || len(got.FailedWords) != 0 || len(got.FallbackWords) != 0 || len(got.Spans) != 1 {
		t.Fatalf("%#v", got)
	}
	span := got.Spans[0]
	if span.Word != "fuck" || math.Abs(span.Start-(wordS-0.06)) > 1e-6 || math.Abs(span.End-(wordE+0.06)) > 1e-6 {
		t.Fatalf("span %#v", span)
	}
}

func TestCensorMissingTranscriptFails(t *testing.T) {
	job := seededCensorJob(censor.Options{Enabled: true, Mode: "tone", PadMS: 60, ToneHz: 1000}, "vid-1", nil, false)
	seg := &ffmpeg.Segment{HasAudio: true, Duration: time.Second}
	err := job.apply(context.Background(), seg, "vid-1", 0, time.Second)
	want := `censor: video vid-1 "test title" has no word timings; re-transcribe it`
	if err == nil || err.Error() != want {
		t.Fatalf("%v", err)
	}
	if len(seg.AudioFilters) != 0 || seg.CensorBed != "" {
		t.Fatalf("rendered %#v", seg.AudioFilters)
	}
	got := job.censorResult()
	if got.Status != "failed" || got.WordsFlagged != 0 || len(got.FailedWords) != 0 || len(got.Spans) != 0 {
		t.Fatalf("%#v", got)
	}
}

func TestCensorTranscriptWithoutFlaggedWordsStillRequiresWordTimings(t *testing.T) {
	job := seededCensorJob(censor.Options{Enabled: true, Mode: "silence", PadMS: 50}, "vid-2", []storedCue{{
		RichCue: censor.RichCue{Start: 0, End: 3, Text: "a clean transcript without any flagged words"},
	}}, true)
	seg := &ffmpeg.Segment{HasAudio: true, Duration: 3 * time.Second}
	err := job.apply(context.Background(), seg, "vid-2", 0, seg.Duration)
	want := `censor: video vid-2 "test title" has no word timings; re-transcribe it`
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
	if len(seg.AudioFilters) != 0 || seg.CensorBed != "" {
		t.Fatalf("rendered %#v", seg.AudioFilters)
	}
}

func TestAlignedWordStaysTightWhenCueIsWide(t *testing.T) {
	opt := censor.Options{Enabled: true, Mode: "tone", PadMS: 60, ToneHz: 1000}
	opt.Normalize()
	wordS, wordE := 10.0, 10.4
	spans, err := segmentCensorSpans([]censor.RichCue{{
		Start: 0, End: 40, Text: "what the fuck man",
		Words: []censor.RichWord{{Text: "fuck", Start: &wordS, End: &wordE}},
	}}, opt, 0, 20*time.Second)
	if err != nil || len(spans) != 1 || spans[0].Kind != "word" || spans[0].Word != "fuck" {
		t.Fatalf("spans %#v err %v", spans, err)
	}
	if math.Abs(spans[0].Start-(wordS-0.06)) > 1e-6 || math.Abs(spans[0].End-(wordE+0.06)) > 1e-6 {
		t.Fatalf("tight span %#v", spans[0])
	}
	if spans[0].End > 11 {
		t.Fatalf("used the cue %#v", spans[0])
	}
}

func seededCensorJob(opt censor.Options, videoID string, cues []storedCue, known bool) *censorJob {
	opt.Normalize()
	return &censorJob{
		opt:    opt,
		cues:   map[string][]storedCue{videoID: cues},
		known:  map[string]bool{videoID: known},
		titles: map[string]string{videoID: "test title"},
		seen:   map[string]struct{}{},
		result: CensorResult{
			Enabled:     opt.Enabled,
			Mode:        opt.Mode,
			PadMS:       opt.PadMS,
			FailedWords: []FailedWord{},
			Spans:       []CensorSpan{},
		},
	}
}
