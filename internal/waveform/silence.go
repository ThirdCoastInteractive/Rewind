package waveform

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sort"
)

// Gap is one quiet run. Center is the frame-snapped point the Cut editor grabs.
// Start and End are the raw bucket edges of that run.
type Gap struct {
	Start  float64 `json:"start"`
	End    float64 `json:"end"`
	Center float64 `json:"center"`
	Mean   float64 `json:"mean_amplitude"`
}

// QuietGaps lists the quiet runs Cut draws on the timeline and snaps to.
// The threshold is the editor floor: the quietest sample plus QuietRangeShare
// of the way to the peak, capped the same way as waveform-renderer.js.
// minValleySeconds <= 0 uses MinValleySeconds. fps <= 0 skips frame snapping.
// An explicit thresholdAbs >= 0 replaces the adaptive floor. It is an absolute
// peak amplitude in the same units as the int16 waveform.
func QuietGaps(peaks []int16, bucketSeconds, fps, minValleySeconds, thresholdAbs float64) []Gap {
	if len(peaks) == 0 || bucketSeconds <= 0 {
		return nil
	}
	if minValleySeconds <= 0 {
		minValleySeconds = MinValleySeconds
	}
	abs := make([]float64, len(peaks))
	for i, p := range peaks {
		abs[i] = math.Abs(float64(p))
	}
	threshold := thresholdAbs
	if threshold < 0 {
		threshold = editorThreshold(abs)
	}
	minBuckets := max(1, int(math.Ceil(minValleySeconds/bucketSeconds)))
	var out []Gap
	for i := 0; i < len(abs); {
		if abs[i] > threshold {
			i++
			continue
		}
		start := i
		sum := 0.0
		for i < len(abs) && abs[i] <= threshold {
			sum += abs[i]
			i++
		}
		count := i - start
		if count < minBuckets {
			continue
		}
		center := (float64(start+i-1) / 2) * bucketSeconds
		if fps > 0 {
			center = math.Round(center*fps) / fps
		}
		out = append(out, Gap{
			Start:  float64(start) * bucketSeconds,
			End:    float64(i) * bucketSeconds,
			Center: center,
			Mean:   sum / float64(count),
		})
	}
	return out
}

// editorThreshold matches valleyThreshold in static/js/lib/waveform-renderer.js.
func editorThreshold(abs []float64) float64 {
	sorted := append([]float64(nil), abs...)
	sort.Float64s(sorted)
	quietest := sorted[0]
	peak := sorted[len(sorted)-1]
	p20 := sorted[int(math.Floor(float64(len(sorted)-1)*QuietPercentile))]
	floor := quietest + (peak-quietest)*QuietRangeShare
	adaptive := p20 + (peak-p20)*QuietRangeShare
	if adaptive < floor {
		return adaptive
	}
	return floor
}

// GapsOverlapping keeps gaps that intersect [start, end). A non-positive span returns every gap.
func GapsOverlapping(gaps []Gap, start, end float64) []Gap {
	if end <= start {
		return gaps
	}
	out := make([]Gap, 0, len(gaps))
	for _, g := range gaps {
		if g.End > start && g.Start < end {
			out = append(out, g)
		}
	}
	return out
}

// GapContaining returns the gap that already covers time.
func GapContaining(gaps []Gap, time float64) (Gap, bool) {
	for _, g := range gaps {
		if time >= g.Start-1e-6 && time <= g.End+1e-6 {
			return g, true
		}
	}
	return Gap{}, false
}

// Marker is a snap candidate. Kind is "silence" or "speaker_turn".
type Marker struct {
	Time   float64
	Kind   string
	Detail string
}

// ChooseSnap picks the nearest marker inside maxShift. Silence wins a tie.
// direction is nearest, earlier, or later. Empty means nearest.
func ChooseSnap(time, maxShift float64, direction string, markers []Marker) (Marker, bool) {
	if maxShift <= 0 {
		return Marker{}, false
	}
	best := Marker{}
	found := false
	bestDist := math.Inf(1)
	for _, m := range markers {
		if !snapDirection(direction, time, m.Time) {
			continue
		}
		dist := math.Abs(m.Time - time)
		if dist > maxShift+1e-6 {
			continue
		}
		if !found || dist < bestDist-1e-4 || (math.Abs(dist-bestDist) <= 1e-4 && m.Kind == "silence" && best.Kind != "silence") {
			best = m
			bestDist = dist
			found = true
		}
	}
	return best, found
}

func snapDirection(direction string, time, candidate float64) bool {
	switch direction {
	case "earlier", "backward", "in":
		return candidate <= time+1e-6
	case "later", "forward", "out":
		return candidate >= time-1e-6
	default:
		return true
	}
}

// LoudMoment is a short amplitude spike above the surrounding level.
type LoudMoment struct {
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Duration float64 `json:"duration"`
	Peak     float64 `json:"peak"`
	Score    float64 `json:"score"`
}

// LoudMoments finds short spikes against the median of a roughly four-second
// window, excluding the spike itself. Peak is a fraction of int16 full scale.
// Runs separated by less than 0.4s are one spike. A run longer than 4s is not.
func LoudMoments(peaks []int16, bucketSeconds, start, end float64, limit int) []LoudMoment {
	if len(peaks) == 0 || bucketSeconds <= 0 {
		return nil
	}
	if limit <= 0 {
		limit = 12
	}
	dur := float64(len(peaks)) * bucketSeconds
	if end <= start {
		start, end = 0, dur
	}
	if start < 0 {
		start = 0
	}
	if end > dur {
		end = dur
	}
	lo := int(math.Floor(start / bucketSeconds))
	hi := int(math.Ceil(end/bucketSeconds)) - 1
	if lo < 0 {
		lo = 0
	}
	if hi >= len(peaks) {
		hi = len(peaks) - 1
	}
	if hi < lo {
		return nil
	}
	radius := int(math.Round(2 / bucketSeconds))
	if radius < 1 {
		radius = 1
	}
	hot := make([]bool, hi-lo+1)
	for i := lo; i <= hi; i++ {
		v := math.Abs(float64(peaks[i]))
		med := windowMedian(peaks, i, radius, i, i+1)
		floor := math.Max(med*3, 0.35*32767)
		localPeak := windowPeak(peaks, i, radius)
		if v >= floor || (v >= 0.9*32767 && v+1e-6 >= localPeak) {
			hot[i-lo] = true
		}
	}
	type run struct {
		s, e int
		peak float64
	}
	var runs []run
	for i := lo; i <= hi; {
		if !hot[i-lo] {
			i++
			continue
		}
		s := i
		peak := 0.0
		for i <= hi && hot[i-lo] {
			if v := math.Abs(float64(peaks[i])); v > peak {
				peak = v
			}
			i++
		}
		runs = append(runs, run{s: s, e: i, peak: peak})
	}
	merged := make([]run, 0, len(runs))
	for _, r := range runs {
		if len(merged) == 0 {
			merged = append(merged, r)
			continue
		}
		prev := &merged[len(merged)-1]
		if float64(r.s-prev.e)*bucketSeconds < 0.4 {
			prev.e = r.e
			if r.peak > prev.peak {
				prev.peak = r.peak
			}
			continue
		}
		merged = append(merged, r)
	}
	moments := make([]LoudMoment, 0, len(merged))
	for _, r := range merged {
		span := float64(r.e-r.s) * bucketSeconds
		if span <= 0 || span > 4 {
			continue
		}
		center := (r.s + r.e) / 2
		med := windowMedian(peaks, center, radius, r.s, r.e)
		score := (r.peak / math.Max(med, 1)) / math.Max(span, bucketSeconds)
		moments = append(moments, LoudMoment{
			Start:    float64(r.s) * bucketSeconds,
			End:      float64(r.e) * bucketSeconds,
			Duration: math.Round(span*1000) / 1000,
			Peak:     math.Round(r.peak/32767*1000) / 1000,
			Score:    math.Round(score*1000) / 1000,
		})
	}
	sort.SliceStable(moments, func(i, j int) bool { return moments[i].Score > moments[j].Score })
	if len(moments) > limit {
		moments = moments[:limit]
	}
	return moments
}

func windowMedian(peaks []int16, center, radius, skipLo, skipHi int) float64 {
	lo := center - radius
	hi := center + radius
	if lo < 0 {
		lo = 0
	}
	if hi >= len(peaks) {
		hi = len(peaks) - 1
	}
	vals := make([]float64, 0, hi-lo+1)
	for i := lo; i <= hi; i++ {
		if i >= skipLo && i < skipHi {
			continue
		}
		vals = append(vals, math.Abs(float64(peaks[i])))
	}
	if len(vals) == 0 {
		return 1
	}
	sort.Float64s(vals)
	return vals[len(vals)/2]
}

func windowPeak(peaks []int16, center, radius int) float64 {
	lo := center - radius
	hi := center + radius
	if lo < 0 {
		lo = 0
	}
	if hi >= len(peaks) {
		hi = len(peaks) - 1
	}
	peak := 0.0
	for i := lo; i <= hi; i++ {
		if v := math.Abs(float64(peaks[i])); v > peak {
			peak = v
		}
	}
	return peak
}

// DownsampleMax returns resolution max-amplitude samples in [start, end),
// each a fraction of int16 full scale rounded to three decimals.
func DownsampleMax(peaks []int16, bucketSeconds, start, end float64, resolution int) (samples []float64, outBucket float64) {
	if len(peaks) == 0 || bucketSeconds <= 0 {
		return nil, 0
	}
	dur := float64(len(peaks)) * bucketSeconds
	if end <= start {
		start, end = 0, dur
	}
	if start < 0 {
		start = 0
	}
	if end > dur {
		end = dur
	}
	if end <= start {
		return nil, 0
	}
	if resolution < 1 {
		resolution = 64
	}
	if resolution > 240 {
		resolution = 240
	}
	lo := int(math.Floor(start / bucketSeconds))
	hi := int(math.Ceil(end/bucketSeconds)) - 1
	if lo < 0 {
		lo = 0
	}
	if hi >= len(peaks) {
		hi = len(peaks) - 1
	}
	if hi < lo {
		return nil, 0
	}
	count := hi - lo + 1
	if count < resolution {
		resolution = count
	}
	samples = make([]float64, resolution)
	for i := 0; i < resolution; i++ {
		a := lo + i*count/resolution
		b := lo + (i+1)*count/resolution
		if b <= a {
			b = a + 1
		}
		maxAbs := 0.0
		for j := a; j < b && j <= hi; j++ {
			if v := math.Abs(float64(peaks[j])); v > maxAbs {
				maxAbs = v
			}
		}
		samples[i] = math.Round(maxAbs/32767*1000) / 1000
	}
	return samples, (end - start) / float64(resolution)
}

// RenderPeaks draws a small waveform PNG. samples are 0–1 amplitudes.
func RenderPeaks(samples []float64) ([]byte, error) {
	if len(samples) == 0 {
		return nil, errEmpty
	}
	w := len(samples) * 2
	if w < 64 {
		w = 64
	}
	h := 48
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{17, 17, 17, 255}}, image.Point{}, draw.Src)
	bar := color.RGBA{232, 232, 232, 255}
	for i, v := range samples {
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		bh := int(math.Round(v * float64(h-4)))
		if bh < 1 && v > 0 {
			bh = 1
		}
		x0 := i * w / len(samples)
		x1 := (i + 1) * w / len(samples)
		if x1 <= x0 {
			x1 = x0 + 1
		}
		y0 := (h - bh) / 2
		draw.Draw(img, image.Rect(x0, y0, x1, y0+bh), &image.Uniform{bar}, image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type emptyPeaks string

func (e emptyPeaks) Error() string { return string(e) }

const errEmpty emptyPeaks = "no peaks to draw"
