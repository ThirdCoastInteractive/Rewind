package wordalign

import (
	"context"
	"math"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// boundaryContext joins the end of one caption to the start of the next
// for speech recognition only. Do not infer across a pause or a speaker tag.
func (t measureTask) boundaryContext(i int) (string, string, bool) {
	c := t.cue
	if i < 0 || i >= len(c.Words) || (i != 0 && i != len(c.Words)-1) ||
		!censor.WordValid(c.Words[i], c.Start, c.End) || c.Words[i].SourceMeasured {
		return "", "", false
	}
	key := wordKey(c.Words[i].Text)
	if len(key) < 2 || alignment.TokenCount(key) != 1 {
		return "", "", false
	}
	edge := func(n *censor.RichCue, before bool) string {
		if n == nil {
			return ""
		}
		ws := strings.Fields(n.Text)
		if len(ws) == 0 {
			return ""
		}
		gap, index := n.Start-c.End, 0
		if before {
			gap, index = c.Start-n.End, len(ws)-1
		}
		if gap < 0 || gap > .25 {
			return ""
		}
		return wordKey(ws[index])
	}
	var left, right string
	if i == 0 {
		left = edge(t.neighbors.Before, true)
	} else {
		left = wordKey(c.Words[i-1].Text)
	}
	if i == len(c.Words)-1 {
		right = edge(t.neighbors.After, false)
	} else {
		right = wordKey(c.Words[i+1].Text)
	}
	if left == "" || right == "" || left == key || right == key ||
		alignment.TokenCount(left) != 1 || alignment.TokenCount(right) != 1 {
		return "", "", false
	}
	// An indistinguishable phrase elsewhere in this caption needs review.
	for j := 1; j+1 < len(c.Words); j++ {
		if wordKey(c.Words[j].Text) == key && wordKey(c.Words[j-1].Text) == left &&
			wordKey(c.Words[j+1].Text) == right {
			return "", "", false
		}
	}
	return left, right, true
}

func (t measureTask) recoverBoundaryPhrase(ctx context.Context, client alignment.Client, patches map[int]alignment.Word) error {
	if t.source.lang != "en" && !strings.HasPrefix(t.source.lang, "en-") {
		return nil
	}
	for _, i := range t.unresolved(patches) {
		left, right, ok := t.boundaryContext(i)
		if !ok {
			continue
		}
		word := t.cue.Words[i]
		at, key := *word.Start, wordKey(word.Text)
		w, found, err := client.RecoverWithContext(ctx, t.source.path, key, left, right, at,
			alignment.SpeechOptions{BoundaryPhrase: true})
		if err != nil {
			return err
		}
		if !found || w.SpeechContext == nil || w.SpeechContext[1] != left || w.SpeechContext[2] != right ||
			math.Abs(float64(w.StartUS)/1e6-at) > 1 || !speechFits(t.cue, i, w) {
			continue
		}
		if t.neighborConflict(key, w) {
			distinct, err := t.distinctBoundaryNeighbor(ctx, client, w)
			if err != nil {
				return err
			}
			if !distinct {
				continue
			}
		}
		patches[i] = w
	}
	return nil
}

// When both captions contain the same token, positively identify the
// neighboring occurrence on a separate pair of crops. A missing, repeated
// or ambiguous neighbor must leave the original conflict in place.
func (t measureTask) distinctBoundaryNeighbor(ctx context.Context, client alignment.Client, w alignment.Word) (bool, error) {
	if w.SpeechContext == nil || !w.SourceMeasured || w.EndUS <= w.StartUS {
		return false, nil
	}
	start, end := float64(w.StartUS)/1e6, float64(w.EndUS)/1e6
	seen := false
	for _, n := range []*censor.RichCue{t.neighbors.Before, t.neighbors.After} {
		if n == nil || n.End+.25 < start || n.Start-.25 > end {
			continue
		}
		fields := strings.Fields(n.Text)
		index := -1
		for j, field := range fields {
			if wordKey(field) == w.Text {
				if index >= 0 || seen {
					return false, nil
				}
				index = j
			}
		}
		if index < 0 {
			continue
		}
		if index == 0 || index+1 == len(fields) || n.End <= n.Start {
			return false, nil
		}
		left, right := wordKey(fields[index-1]), wordKey(fields[index+1])
		if left == "" || right == "" || (left == w.SpeechContext[1] && right == w.SpeechContext[2]) {
			return false, nil
		}
		// Center the recognition search on the nearest three seconds of
		// the adjacent caption. Never use this estimate as a placement.
		before := n == t.neighbors.Before
		radius := math.Min(1.5, (n.End-n.Start)/2)
		at := n.Start + radius
		if before {
			at = n.End - radius
		}
		other, ok, err := client.RecoverWithContext(ctx, t.source.path, w.Text, left, right, at,
			alignment.SpeechOptions{BoundaryPhrase: true})
		if err != nil {
			return false, err
		}
		if !ok || !other.SourceMeasured || other.SpeechContext == nil || other.SpeechContext[1] != left ||
			other.SpeechContext[2] != right || float64(other.StartUS)/1e6 < n.Start || float64(other.EndUS)/1e6 > n.End ||
			(before && other.EndUS+150_000 > w.StartUS) || (!before && w.EndUS+150_000 > other.StartUS) {
			return false, nil
		}
		seen = true
	}
	return seen, nil
}
