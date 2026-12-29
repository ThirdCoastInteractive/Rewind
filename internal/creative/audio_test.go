package creative

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestAudioMeter(t *testing.T) {
	for _, meter := range []int{3, 5, 7, 11} {
		frames := make([]audioFrame, 1200)
		for i := 0; i < len(frames); i += 50 {
			frames[i].onset = .5
			if (i/50)%meter == 0 {
				frames[i].onset = 1
			}
		}
		reg := audioTempo(frames, 10000)
		if reg.Meter != meter || reg.BPM != 120 || reg.Start != 10000 {
			t.Errorf("%d: %#v", meter, reg)
		}
	}
	quiet := make([]audioFrame, 2000)
	if a := audioTempo(quiet, 0); a.BPM != 0 || a.Meter != 0 {
		t.Errorf("silent %#v", a)
	}
	r := audioReport{audioWindow: audioWindow{Duration: 20e6, Tempo: []tempoRegion{{BPM: 120, Meter: 7, Unit: 8, Swing: .66}, {Start: 7e6, BPM: 60, Meter: 5, Unit: 4}}}, frames: quiet}
	if err := r.detect(); err != nil {
		t.Fatal(err)
	}
	var bars []int64
	for _, m := range r.Markers {
		if m.Kind == "downbeat" {
			bars = append(bars, m.Time)
		}
	}
	if len(bars) != 5 || bars[1] != 3500000 || bars[2] != 7e6 || bars[3] != 12e6 {
		t.Errorf("bars %v", bars)
	}
	r.Tempo[1].Start = 0
	if r.detect() == nil {
		t.Error("duplicate tempo region allowed")
	}
}

func TestAudioEdit(t *testing.T) {
	ctx := context.Background()
	original := audioClip{Source: "a", In: 1000000, Start: 2000000, Duration: 4e6, Fit: 3e6, Volume: []stitch.AutomationPoint{{TimeUS: 0, Value: -4}, {TimeUS: 3000000, Value: 4}}}
	args := map[string]any{"clips": []audioClip{original}, "edit": "split", "sample": 168000}
	result, err := audioEdit(ctx, Service{}, Project{}, args)
	if err != nil {
		t.Fatal(err)
	}
	clips := result.Value.(map[string]any)["clips"].([]audioClip)
	if len(clips) != 2 || clips[1].Start != 3500000 || clips[1].In != 3000000 || clips[1].Duration != 2000000 || clips[1].Fit != 1500000 || clips[1].Volume[0].Value != 0 {
		t.Errorf("%#v", clips)
	}
	args = map[string]any{"clips": clips, "edit": "crossfade", "bar": 2, "markers": []audioMark{{Kind: "downbeat"}, {Kind: "downbeat", Time: 3e6}}}
	result, err = audioEdit(ctx, Service{}, Project{}, args)
	if err != nil {
		t.Fatal(err)
	}
	clips = result.Value.(map[string]any)["clips"].([]audioClip)
	if clips[0].FadeOut != 500000 || clips[1].FadeIn != 500000 || clips[1].Start != 3e6 {
		t.Errorf("%#v", clips)
	}
	res, err := audioDuck(ctx, Service{}, Project{}, map[string]any{"duration_us": 3e6, "speech": []audioRange{{0, 3000000}}, "protect": []audioRange{{1000000, 2000000}}})
	if err != nil {
		t.Fatal(err)
	}
	points := res.Value.(map[string]any)["volume"].([]stitch.AutomationPoint)
	if len(points) != 8 || stitch.EnvelopeDB(points, 1500000, -12) != 0 || stitch.EnvelopeDB(points, 500000, 0) != -12 {
		t.Errorf("%#v", points)
	}
}

func TestAudioDocument(t *testing.T) {
	m := audioMixSpec{Clips: []audioClip{{Source: "00000000-0000-4000-8000-000000000002", Duration: 3e6, Loops: 2, FadeIn: 50000, FadeOut: 50000}}, Markers: []audioMark{{Time: 2e6, Kind: "beat"}}}
	d, err := m.document(Project{Name: "Bed test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Tracks[0].Clips) != 2 || len(d.Tracks[0].Clips[1].Volume) != 4 || len(d.AudioMarkers) != 1 || stitch.DocumentEndUS(d) != 6e6 {
		t.Errorf("%#v", d)
	}
	m.Clips[0].Effects = []audioEffect{{"reverse;movie=/not-a-file", 1}}
	if err := m.validate(); err == nil {
		t.Error("unexpected filter accepted")
	}
}

func TestAudioCompare(t *testing.T) {
	var a, b audioReport
	for i := 0; i < 40; i++ {
		x := energyPoint{Time: int64(i) * 250000, DB: -30 + float64((i*i+3*i)%7)}
		a.Energy = append(a.Energy, x)
		x.DB += 6
		b.Energy = append(b.Energy, x)
	}
	matches := audioMatches(a, b, false)
	if len(matches) == 0 || matches[0].Duration != 10e6 || matches[0].Score != 1 {
		t.Errorf("%#v", matches)
	}
	if got := audioDifferences("hello again [x]", "hello hello hey again"); len(got) != 3 {
		t.Errorf("%#v", got)
	}
}

func TestAudioFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "test.wav")
	if log, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "sine=f=440:d=4", "-ac", "2", source).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, log)
	}
	w := audioWindow{Duration: 4e6}
	a, err := w.analyzeFile(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	if a.Mastering.Integrated >= -10 || a.Mastering.Integrated <= -40 || math.Abs(a.Mastering.Correlation-1) > .01 || a.Mastering.Peak <= -40 || len(a.Mastering.Short) < 3 || len(a.Waveform) != 400 || len(a.Energy) != 16 {
		t.Errorf("mastering %#v, %d waveform", a.Mastering, len(a.Waveform))
	}
	if _, err = json.Marshal(a); err != nil {
		t.Fatal(err)
	}
	c := audioClip{Source: "tone", Duration: 2e6, Fit: 1500000, Pitch: 2, Loops: 2, FadeIn: 200000, FadeOut: 200000, Volume: []stitch.AutomationPoint{{TimeUS: 0, Value: -5}, {TimeUS: 1000000, Value: -1}}, Effects: []audioEffect{{"bass", 2}, {"treble", -3}, {"lowpass", 8000}, {"highpass", 100}, {"compress", 2}, {"limit", -1}, {"delay", 40}, {"reverb", .1}, {"reverse", 0}, {"stutter", 100}, {"tape_stop", .9}, {"center", 0}}}
	m := audioMixSpec{Clips: []audioClip{c, {Source: "tone", Start: 1e6, Duration: 1e6, Effects: []audioEffect{{"side", 0}}}}, Target: -16}
	data, err := m.render(context.Background(), func(string) (string, error) { return source, nil }, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 40000 || len(data) > 85000 {
		t.Fatalf("wrong MP3 duration: %d bytes", len(data))
	}
	path := filepath.Join(dir, "clip.mp3")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := w.analyzeFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(r.Mastering.Integrated+16) > 3 || math.Abs(float64(r.Duration)-3e6) > 100000 {
		t.Errorf("mix duration %d, %#v", r.Duration, r.Mastering)
	}
	m.Format = "wav"
	m.Target = 0
	data, err = m.render(context.Background(), func(string) (string, error) { return source, nil }, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 44+3*48000*4 || mediaMIME(data[:512], "audio/wav") != "audio/wav" {
		t.Errorf("unexpected stereo WAV length or format: %d", len(data))
	}
}
