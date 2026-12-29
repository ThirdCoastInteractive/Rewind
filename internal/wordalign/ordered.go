package wordalign

import (
	"context"
	"math"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// A misplaced caption edge can force the last word ahead of the first.
// Re-measure the entire short sentence on both sides of the edge. Only a
// complete, ordered chain can displace existing unverified neighbors.
func (t measureTask) recoverOrder(ctx context.Context, client Measurer, patches map[int]alignment.Word) error {
	c := t.cue
	if len(c.Words) < 3 || len(c.Words) > 16 || c.End-c.Start > 8 || len(t.unresolved(patches)) == 0 {
		return nil
	}
	fields := strings.Fields(c.Text)
	if len(fields) != len(c.Words) {
		return nil
	}
	for i, w := range c.Words {
		key := wordKey(w.Text)
		if w.SourceMeasured || key == "" || key != wordKey(fields[i]) || alignment.TokenCount(key) != 1 {
			return nil
		}
		fields[i] = key
	}
	for _, i := range t.recheck {
		for j, key := range fields {
			if i != j && fields[i] == key {
				return nil
			}
		}
	}
	phrase := c
	phrase.Text = strings.Join(fields, " ")
	phrase.Start = math.Max(0, c.Start-.55)
	if first := c.Words[0]; censor.WordValid(first, c.Start, c.End) && *first.Start > c.Start+.6 {
		phrase.Start = *first.Start - .1
	}
	phrase.End = c.End + .60
	measured, err := measureWindows(ctx, client, t.source.path, t.source.lang, phrase, [2]int64{60_000, 320_000}, true)
	if err != nil {
		return err
	}
	if _, ok := orderedChain(c, measured, t.recheck); !ok {
		return nil
	}
	for _, i := range t.recheck {
		if t.neighborConflict(fields[i], measured[i]) {
			return nil
		}
	}
	for i, p := range measured {
		if old, exists := patches[i]; exists && !old.Untimed && (old.SourceMeasured ||
			math.Abs(float64(old.StartUS-p.StartUS)) > 100_000 || math.Abs(float64(old.EndUS-p.EndUS)) > 100_000) {
			// Preserve verified placements. A prior pair which was rejected
			// for reversing the cue is not a verified placement.
			if old.SourceMeasured || (slices.Contains(t.recheck, i) && fitsWordOrder(c, i, float64(old.StartUS)/1e6, float64(old.EndUS)/1e6)) {
				return nil
			}
		}
	}
	for i, p := range measured {
		p.CompletePhrase = true
		patches[i] = p
	}
	return nil
}

func orderedChain(c censor.RichCue, patches map[int]alignment.Word, targets []int) (censor.RichCue, bool) {
	if len(c.Words) < 3 || len(c.Words) != len(patches) {
		return c, false
	}
	out := c
	out.Words = slices.Clone(c.Words)
	anchor := false
	var prior int64
	for i, w := range c.Words {
		p, ok := patches[i]
		if !ok || p.Untimed || p.Score == nil || !(*p.Score >= .45 && *p.Score <= 1) ||
			w.SourceMeasured || wordKey(w.Text) != wordKey(p.Text) || p.StartUS < prior ||
			p.EndUS-p.StartUS < 40_000 || p.EndUS-p.StartUS > 1_000_000 {
			return c, false
		}
		a, b := float64(p.StartUS)/1e6, float64(p.EndUS)/1e6
		if a < c.Start-.55 || b > c.End+.60 {
			return c, false
		}
		if !slices.Contains(targets, i) && censor.WordValid(w, c.Start, c.End) && math.Abs(a-*w.Start) <= .2 && math.Abs(b-*w.End) <= .25 {
			anchor = true
		}
		out.Words[i].Start, out.Words[i].End, out.Words[i].SourceMeasured = &a, &b, true
		prior = p.EndUS
	}
	return out, anchor
}
