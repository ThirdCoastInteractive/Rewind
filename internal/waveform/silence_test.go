package waveform

import (
	"bytes"
	"image/png"
	"math"
	"testing"
)

func TestQuietGapsMatchCutFloor(t *testing.T) {
	peaks := make([]int16, 80)
	for i := range peaks {
		peaks[i] = 5000
	}
	for i := 20; i < 25; i++ {
		peaks[i] = 0
	}
	gaps := QuietGaps(peaks, 0.1, 30, 0, -1)
	if len(gaps) != 1 {
		t.Fatalf("gaps %+v", gaps)
	}
	g := gaps[0]
	if math.Abs(g.Start-2) > 1e-9 || math.Abs(g.End-2.5) > 1e-9 {
		t.Fatalf("span %+v", g)
	}
	want := math.Round(2.2*30) / 30
	if math.Abs(g.Center-want) > 1e-9 {
		t.Fatalf("center %v want %v", g.Center, want)
	}
	// Speech must not become a valley just because it is the quieter half.
	if len(QuietGaps([]int16{1000, 1000, 4000, 4000, 4000, 4000, 4000, 4000, 4000, 4000}, 0.1, 0, 0.3, -1)) != 0 {
		t.Fatal("moderate speech was marked silent")
	}
}

func TestExplicitThresholdAndRange(t *testing.T) {
	peaks := []int16{100, 100, 0, 0, 0, 0, 100, 100}
	gaps := QuietGaps(peaks, 0.1, 0, 0.3, 0)
	if len(gaps) != 1 || math.Abs(gaps[0].Start-0.2) > 1e-9 || math.Abs(gaps[0].End-0.6) > 1e-9 {
		t.Fatalf("%+v", gaps)
	}
	clipped := GapsOverlapping(gaps, 0.5, 1)
	if len(clipped) != 1 {
		t.Fatalf("overlap %+v", clipped)
	}
	if _, ok := GapContaining(gaps, 0.3); !ok {
		t.Fatal("0.3 should sit in the gap")
	}
}

func TestChooseSnapPrefersSilenceAndDirection(t *testing.T) {
	markers := []Marker{
		{Time: 1.8, Kind: "speaker_turn", Detail: "end of SPEAKER_00"},
		{Time: 1.2, Kind: "silence", Detail: "quiet gap"},
	}
	got, ok := ChooseSnap(1, 1, "later", markers)
	if !ok || got.Kind != "silence" || got.Time != 1.2 {
		t.Fatalf("%+v %v", got, ok)
	}
	earlier, ok := ChooseSnap(1, 1, "earlier", markers)
	if ok {
		t.Fatalf("later markers accepted as earlier: %+v", earlier)
	}
	tie := []Marker{
		{Time: 1.0, Kind: "speaker_turn", Detail: "end of SPEAKER_00"},
		{Time: 1.2, Kind: "silence", Detail: "quiet gap"},
	}
	near, ok := ChooseSnap(1.1, 0.2, "nearest", tie)
	if !ok || near.Kind != "silence" || near.Time != 1.2 {
		t.Fatalf("tie %+v %v", near, ok)
	}
}

func TestLoudMomentsUseLocalMedian(t *testing.T) {
	peaks := make([]int16, 100)
	for i := range peaks {
		peaks[i] = 25000
	}
	for i := 80; i < 100; i++ {
		peaks[i] = 800
	}
	peaks[90], peaks[91] = 22000, 20000
	moments := LoudMoments(peaks, 0.1, 0, 10, 5)
	if len(moments) != 1 || math.Abs(moments[0].Start-9) > 1e-6 || moments[0].Duration <= 0 {
		t.Fatalf("%+v", moments)
	}
}

func TestLoudMomentsAndPeaks(t *testing.T) {
	peaks := make([]int16, 50)
	for i := range peaks {
		peaks[i] = 2000
	}
	peaks[10], peaks[11], peaks[12] = 20000, 24000, 18000
	moments := LoudMoments(peaks, 0.1, 0, 5, 5)
	if len(moments) != 1 || math.Abs(moments[0].Start-1) > 1e-9 || moments[0].End != 1.3 {
		t.Fatalf("%+v", moments)
	}
	if len(LoudMoments(peaks[:10], 0.1, 0, 1, 5)) != 0 {
		t.Fatal("flat speech produced a spike")
	}
	samples, bucket := DownsampleMax(peaks, 0.1, 1, 2, 4)
	if len(samples) != 4 || math.Abs(bucket-0.25) > 1e-9 {
		t.Fatalf("samples %v bucket %v", samples, bucket)
	}
	if samples[0] < 0.5 {
		t.Fatalf("spike bucket lost: %v", samples)
	}
	pngBytes, err := RenderPeaks(samples)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil || img.Bounds().Dx() < 8 || img.Bounds().Dy() != 48 {
		t.Fatalf("png %v %v", img, err)
	}
}
