package runner

const batchSeconds = 15 * 60

// Sentence is one transcript sentence. NextBatch expects them in time order.
type Sentence struct {
	Start float64
	End   float64
	Text  string
}

// NextBatch returns the next sentences after coveredThrough.
// The window is at most 15 minutes from the first sentence's start and always ends on a sentence boundary.
// A sentence longer than that cap is still returned alone; otherwise the cursor would not move.
func NextBatch(sentences []Sentence, coveredThrough float64) (batch []Sentence, end float64, ok bool) {
	var origin float64
	for _, s := range sentences {
		if s.Start < coveredThrough {
			continue
		}
		if len(batch) == 0 {
			origin = s.Start
			batch = append(batch, s)
			continue
		}
		if s.Start >= origin+batchSeconds || s.End > origin+batchSeconds {
			break
		}
		batch = append(batch, s)
	}
	if len(batch) == 0 {
		return nil, 0, false
	}
	return batch, batch[len(batch)-1].End, true
}
