package encode

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestVerifiedSilenceCannotProveAnUnconfirmedWordTime(t *testing.T) {
	j := &censorJob{opt: censor.Options{Enabled: true, Mode: "silence"}}
	j.absorb(censorPass{Events: []censorEvent{{VideoID: "v", Word: "fuck", Source: 23.5, Span: &censor.Span{Word: "fuck", Start: 1.4, End: 1.9}}}}, true, 6*time.Second)
	if err := j.preflight(); err != nil {
		t.Fatal(err)
	}
	j.result.AudioVerification = &censor.AudioVerification{Status: "passed", Required: 1}
	if r := j.censorResult(); r.Status != "incomplete" {
		t.Fatalf("unchecked mute was accepted: %+v", r)
	}
	j.result.AudioVerification.Checked = 1
	r := j.censorResult()
	// A verified mute satisfies audio coverage. It does not promote the
	// transcript interval to independently measured source evidence.
	if r.Status != "ok" || len(r.Spans) != 1 || r.Spans[0].SourceMeasured ||
		r.Spans[0].Start != 7.4 || r.Spans[0].End != 7.9 ||
		len(r.UnconfirmedWords) != 1 || r.UnconfirmedWords[0].VideoID != "v" ||
		r.UnconfirmedWords[0].ExportTime != 7.4 || r.UnconfirmedWords[0].SourceTime != 23.5 {
		t.Fatalf("%+v", r)
	}
}

func TestCensorEvidenceUsesFinalTrimClock(t *testing.T) {
	j := &censorJob{opt: censor.Options{Enabled: true, Mode: "silence"}, trimStart: 3, trimDuration: 4}
	j.absorb(censorPass{Events: []censorEvent{
		{Word: "out", Span: &censor.Span{Start: 0, End: .4}},
		{Word: "in", Span: &censor.Span{Start: .9, End: 1.5}, SourceMeasured: true},
		{Word: "missing", Failed: true, ExportTime: 3, CueEndTime: 4},
	}}, true, 2*time.Second)
	got := j.censorResult()
	if got.WordsFlagged != 2 || len(got.Spans) != 1 || got.Spans[0].Start != 0 || got.Spans[0].End != .5 || len(got.UnalignedWords) != 1 || got.UnalignedWords[0].ExportTime != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestProxyCensorClipUsesEntireSoundAcrossCameraChanges(t *testing.T) {
	pieces := []ffmpeg.Segment{
		{Type: ffmpeg.SegmentClip, HasAudio: true, Start: 10 * time.Second, Duration: 2 * time.Second, AudioSplit: true, AudioStart: 10 * time.Second, AudioDuration: 5 * time.Second},
		{Type: ffmpeg.SegmentClip, Start: 12 * time.Second, Duration: 3 * time.Second},
	}
	if err := applyProxyClipCensor(pieces, 0, "beep.wav", []censor.Span{{Start: 3.5, End: 4}}, 10); err != nil {
		t.Fatal(err)
	}
	if pieces[0].CensorEnable == "" || pieces[1].CensorEnable != "" {
		t.Fatal("later mark was skipped or replayed on a silent picture fragment")
	}
}

func TestExportVerifiesManualAndAutomaticAudio(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "render.m4a")
	filter := "asetnsamples=n=4096:p=0," + censor.SilenceFilter([]censor.Span{{Start: .25, End: .65}, {Start: 1, End: 1.4}})
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=525:sample_rate=48000:duration=3", "-af", filter, "-ac", "2", "-c:a", "aac", path).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	job := &censorJob{opt: censor.Options{Enabled: true, Mode: "silence"}, result: CensorResult{WordsFlagged: 1, WordsAligned: 1, Spans: []CensorSpan{{Start: .25, End: .65}}}}
	marks := []CensorSpan{{Start: 1, End: 1.4}}
	job.verifyOutput(context.Background(), path, marks)
	r := job.censorResult()
	if r.Status != "ok" || r.AudioVerification.Checked != 2 || r.WordsAligned != 1 {
		t.Fatalf("result %+v audio %+v", r, r.AudioVerification)
	}
	marks = append(marks, CensorSpan{Start: 1.8, End: 2.2}, CensorSpan{Start: 2.3, End: 2.6})
	job.verifyOutput(context.Background(), path, marks)
	r = job.censorResult()
	a := r.AudioVerification
	if r.Status != "failed" || a.Required != 4 || a.Checked != 2 || len(a.Failures) != 4 || a.Failures[0].Start != 1.8 || a.Failures[0].Channel != 1 || a.Failures[3].End != 2.6 || a.Failures[3].Channel != 2 {
		t.Fatalf("result %+v audio %+v", r, a)
	}
	job.verifyOutput(context.Background(), path, append(marks, CensorSpan{Start: .09, End: .10}))
	if r = job.censorResult(); r.Status != "failed" || len(r.AudioVerification.Skipped) != 1 || len(r.AudioVerification.Failures) != 4 {
		t.Fatalf("tiny mark hid a leak %+v", r.AudioVerification)
	}
	job.verifyOutput(context.Background(), path+".missing", marks)
	if r = job.censorResult(); r.Status != "incomplete" {
		t.Fatalf("unreadable output %+v", r)
	}
}
