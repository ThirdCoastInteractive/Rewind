package stitch

// limitVisualSampleTimes keeps a long check inside one bounded pass.
func limitVisualSampleTimes(times []float64) []float64 {
	const maxSamples = 200
	if len(times) <= maxSamples {
		return times
	}
	out := make([]float64, 0, maxSamples)
	last := len(times) - 1
	prev := -1
	for i := 0; i < maxSamples; i++ {
		idx := i * last / (maxSamples - 1)
		if idx == prev {
			continue
		}
		prev = idx
		out = append(out, times[idx])
	}
	return out
}
