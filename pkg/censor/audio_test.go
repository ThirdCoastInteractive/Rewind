package censor

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"os/exec"
	"strings"
	"testing"
)

func TestFiltersEscapeCommas(t *testing.T) {
	spans := []Span{{Start: 1.25, End: 1.5, Word: "x"}, {Start: 3, End: 3.4, Word: "y"}}
	silence := SilenceFilter(spans)
	if !strings.HasPrefix(silence, "asetnsamples=n=128:p=0,") || hasRawComma(strings.TrimPrefix(silence, "asetnsamples=n=128:p=0,")) || !contains(silence, `between(t\,`) {
		t.Fatalf("silence %q", silence)
	}
	tone := ToneFilter(spans, 1000)
	if hasRawComma(tone) || !contains(tone, "aeval=") || !contains(tone, "sin(") {
		t.Fatalf("tone %q", tone)
	}
	if SilenceFilter(nil) != "" || ToneFilter(nil, 1000) != "" {
		t.Fatal("empty spans produced a filter")
	}
}

func TestSilenceCoversOnsetInsideLargeFrame(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	spans := []Span{{Start: .251, End: .51}}
	filter := "asetnsamples=n=4096:p=0," + SilenceFilter(spans)
	pcm, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "aevalsrc=0.5:s=48000:d=1", "-af", filter, "-f", "s16le", "pipe:1").Output()
	if err != nil || len(pcm) != 96000 || spans[0].Start != .251 {
		t.Fatalf("bytes=%d spans=%v err=%v", len(pcm), spans, err)
	}
	for i := 0; i < 48000; i++ {
		sample := binary.LittleEndian.Uint16(pcm[2*i:])
		if (i >= 12048 && i < 24480 && sample != 0) || ((i < 11760 || i > 24720) && sample == 0) {
			t.Fatalf("unexpected sample %d at %d", sample, i)
		}
	}
}

func TestToneFilterChunksALongShow(t *testing.T) {
	spans := make([]Span, 0, 40)
	for i := 0; i < 40; i++ {
		start := float64(i)
		spans = append(spans, Span{Start: start, End: start + 0.4, Word: "fuck"})
	}
	tone := ToneFilter(spans, 1000)
	if strings.Count(tone, "aeval=") != 2 {
		t.Fatalf("chunks %q", tone)
	}
	if strings.Contains(tone, "between(t,") || !strings.Contains(tone, "aeval=") {
		t.Fatalf("tone %q", tone)
	}
	silence := SilenceFilter(spans)
	if strings.Count(silence, "volume=0") != 2 || strings.Contains(silence, "between(t,") {
		t.Fatalf("silence %q", silence)
	}
}

func TestPitchFilterKeepsClock(t *testing.T) {
	spans := []Span{{Start: 1, End: 1.5}}
	got := PitchFilter(spans, 0.8)
	enable := EnableExpr(spans)
	if !strings.Contains(got, "rubberband=pitch=0.800") || !strings.Contains(got, enable) || !strings.Contains(got, `between(t\,1.000\,1.500)`) {
		t.Fatalf("pitch %q", got)
	}
	if PitchFilter(nil, 0.8) != "" {
		t.Fatal("empty spans produced a filter")
	}
	if !strings.Contains(PitchFilter(spans, 0), "rubberband=pitch=0.750") || !strings.Contains(PitchFilter(spans, 9), "rubberband=pitch=0.750") {
		t.Fatal("ratio was not clamped to 0.75")
	}
	long := make([]Span, 40)
	for i := range long {
		long[i] = Span{Start: float64(i), End: float64(i) + 0.4}
	}
	if strings.Count(PitchFilter(long, 0.8), "rubberband=") != 1 {
		t.Fatal("pitch filter should only shift the track once")
	}
}

func TestPitchFilterRendersOnlySelectedWindows(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	// Exercise a chunk boundary and verify the audio, including both tails.
	spans := make([]Span, exprChunk)
	// Adjacent intervals remain separate gates.
	for i := range spans {
		spans[i].Start = .5 + float64(i)/32
		spans[i].End = .5 + float64(i+1)/32
	}
	spans = append(spans, Span{Start: 2, End: 2.75})
	const rate = 48000
	cmd := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=3", "-af", PitchFilter(spans, .75), "-f", "s16le", "pipe:1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pcm, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "No such filter: 'rubberband'") {
			t.Skip("ffmpeg built without rubberband")
		}
		t.Fatalf("%v: %s", err, stderr.String())
	}
	if len(pcm) != 3*rate*2 {
		t.Fatalf("output bytes = %d", len(pcm))
	}
	for _, check := range []struct{ start, hz float64 }{{.1, 440}, {.8, 330}, {1.65, 440}, {2.25, 330}, {2.8, 440}} {
		start := int(check.start * rate)
		rises := 0
		for i := start; i < start+rate/8; i++ {
			if int16(binary.LittleEndian.Uint16(pcm[i*2:])) < 0 && int16(binary.LittleEndian.Uint16(pcm[(i+1)*2:])) >= 0 {
				rises++
			}
		}
		if math.Abs(float64(rises)*8-check.hz) > 10 {
			t.Errorf("at %.2fs got %dHz, want %.0f", check.start, rises*8, check.hz)
		}
	}
}

func TestPitchZeroStaysOmitted(t *testing.T) {
	base := Options{Enabled: true, Mode: "silence", Mask: "asterisks", PadMS: 0, ToneHz: 1000}
	base.Normalize()
	stray := base
	stray.Pitch = 1.5
	stray.Normalize()
	raw, err := json.Marshal(stray)
	if err != nil {
		t.Fatal(err)
	}
	if stray.Pitch != 0 || strings.Contains(string(raw), "pitch") || stray.Tag() != base.Tag() {
		t.Fatalf("zero pitch leaked: %#v %s", stray, raw)
	}
	pitched := base
	pitched.Mode = "pitch"
	pitched.Pitch = 0
	pitched.Normalize()
	if pitched.Pitch != 0.75 {
		t.Fatalf("default pitch %v", pitched.Pitch)
	}
	if err := pitched.Valid(); err != nil {
		t.Fatal(err)
	}
	for _, ratio := range []float64{math.NaN(), math.Inf(1), 0.2, 3} {
		o := pitched
		o.Pitch = ratio
		o.Normalize()
		if o.Pitch != 0.75 {
			t.Fatalf("%v became %v", ratio, o.Pitch)
		}
	}
	kept := pitched
	kept.Pitch = 2
	kept.Normalize()
	if kept.Pitch != 2 || kept.Valid() != nil {
		t.Fatalf("upper edge %#v %v", kept, kept.Valid())
	}
}

func TestBedGraphOneAndMany(t *testing.T) {
	one, err := BedGraph(`C:/beds/beep.wav`, []Span{{Start: 0.5, End: 0.8}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if contains(one, "asplit") || !contains(one, `C\:/beds/beep.wav`) || !contains(one, "[bed]") {
		t.Fatalf("one %s", one)
	}
	two, err := BedGraph("/audio/it's.wav", []Span{{Start: 0.2, End: 0.4}, {Start: 1.0, End: 1.2}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(two, "asplit=2") || !contains(two, `it\'s.wav`) || !contains(two, "concat=n=") {
		t.Fatalf("two %s", two)
	}
	if _, err := BedGraph("", nil, 1); err == nil {
		t.Fatal("missing sample")
	}
}

func TestMixGraphAcceptsChunkedDuck(t *testing.T) {
	spans := make([]Span, 40)
	for i := range spans {
		spans[i] = Span{Start: float64(i), End: float64(i) + 0.4}
	}
	graph, _ := MixGraph(nil, nil, SilenceFilter(spans), 40)
	if strings.Count(graph, "volume=0:enable=") != 2 || strings.Contains(graph, "volume=0:enable='volume=") {
		t.Fatalf("graph %s", graph)
	}
}

func TestSplitBedKeepsEveryHit(t *testing.T) {
	spans := []Span{{Start: 1, End: 1.2}, {Start: 10, End: 10.2}, {Start: 20, End: 20.2}}
	pieces := SplitBed(spans, 30, 2)
	if len(pieces) != 2 || pieces[0].End != 20 || pieces[1].Start != 20 || pieces[1].End != 30 {
		t.Fatalf("pieces %#v", pieces)
	}
	if len(pieces[0].Spans) != 2 || pieces[0].Spans[1].Start != 10 || len(pieces[1].Spans) != 1 || pieces[1].Spans[0].Start != 0 {
		t.Fatalf("local spans %#v", pieces)
	}
}

func TestMixGraphFoldsVideo(t *testing.T) {
	graph, maps := MixGraph([]string{"scale=1280:720"}, []string{"aresample=48000"}, `between(t\,0\,1)`, 3)
	if maps[0] != "[vout]" || maps[1] != "[aout]" {
		t.Fatalf("maps %#v", maps)
	}
	if !contains(graph, "scale=1280:720") || !contains(graph, "normalize=0") || !contains(graph, "sample_rates=48000") || hasRawComma(`volume=0:enable='between(t\,0\,1)'`) {
		t.Fatalf("graph %s", graph)
	}
	_, plain := MixGraph(nil, nil, "between(t\\,0\\,1)", 1)
	if plain[0] != "0:v" {
		t.Fatalf("plain %#v", plain)
	}
}

func hasRawComma(s string) bool {
	esc := false
	for _, r := range s {
		if esc {
			esc = false
			continue
		}
		if r == '\\' {
			esc = true
			continue
		}
		if r == ',' {
			return true
		}
	}
	return false
}

func contains(s, part string) bool {
	return len(s) >= len(part) && (s == part || len(part) == 0 || indexOf(s, part) >= 0)
}

func indexOf(s, part string) int {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			return i
		}
	}
	return -1
}
