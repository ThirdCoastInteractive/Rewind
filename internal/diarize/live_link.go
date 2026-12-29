package diarize

import (
	"fmt"
	"math"
	"sort"
)

// A label is local to one sidecar call. Prefer continuity over the shared
// audio at either end of the window. Use conservative embedding matches for
// speakers returning after silence. A mixed or exhausted label stays pooled.
func (s *LiveState) Merge(previous, local []Turn, voices VoiceEmbeddingsResponse, offset, start, end float64) []Turn {
	if voices.Fingerprint != "" && s.VoiceModel != voices.Fingerprint {
		s.VoiceModel = voices.Fingerprint
		s.Centroids = nil
	}
	if s.Centroids == nil {
		s.Centroids = make(map[string][]float64)
	}
	vectors := map[string][]float64{}
	for _, v := range voices.Embeddings {
		vectors[v.Speaker] = v.Vector
	}
	pooled := fmt.Sprintf("speaker_%d", MaxSpeakers-1)
	used := map[string]bool{pooled: true}
	var neighbors []Turn
	for _, t := range previous {
		used[t.Speaker] = true
		if !t.Pooled && t.End > offset && t.Start < end+LiveOverlap {
			neighbors = append(neighbors, t)
		}
	}

	// Require a dominant overlap and resolve conflicting claims one-to-one.
	// Two local speakers must not silently inherit the same identity.
	overlaps := map[string]map[string]float64{}
	labels := map[string]bool{}
	speech := map[string]float64{}
	var names []string
	for _, t := range local {
		if t.Pooled {
			continue
		}
		a, b := t.Start+offset, t.End+offset
		speech[t.Speaker] += max(0.0, min(end, b)-max(start, a))
		if a < end && b > start && !labels[t.Speaker] {
			labels[t.Speaker] = true
			names = append(names, t.Speaker)
		}
		if a >= start && b <= end {
			continue
		}
		for _, n := range neighbors {
			length := min(b, n.End) - max(a, n.Start)
			if length <= 0 {
				continue
			}
			if overlaps[t.Speaker] == nil {
				overlaps[t.Speaker] = map[string]float64{}
			}
			overlaps[t.Speaker][n.Speaker] += length
		}
	}
	type candidate struct {
		local, global string
		score         float64
	}
	var candidates []candidate
	for _, name := range names {
		best, runner, id := 0.0, 0.0, ""
		for label, seconds := range overlaps[name] {
			if seconds > best {
				runner, best, id = best, seconds, label
			} else {
				runner = max(runner, seconds)
			}
		}
		if best >= 1 && best > 2*runner {
			candidates = append(candidates, candidate{name, id, 2 + best})
		}
		best, runner, id = 0, 0, ""
		for label, vector := range s.Centroids {
			score := voiceCosine(vectors[name], vector)
			if score > best {
				runner, best, id = best, score, label
			} else {
				runner = max(runner, score)
			}
		}
		if best >= 0.84 && best-runner >= 0.04 {
			candidates = append(candidates, candidate{name, id, best})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	mapped := map[string]string{}
	claimed := map[string]bool{}
	for _, c := range candidates {
		if mapped[c.local] == "" && !claimed[c.global] {
			mapped[c.local] = c.global
			claimed[c.global] = true
		}
	}
	for _, name := range names {
		if mapped[name] == "" {
			mapped[name] = pooled
			// Brief interjections and background audio often have no
			// reusable voice evidence. Reserve most slots for speakers with
			// repeatable embeddings instead of consuming a new ID per reply.
			if len(used) > 6 && len(vectors[name]) == 0 && speech[name] < 12 {
				continue
			}
			if len(used) > 12 && len(vectors[name]) == 0 {
				continue
			}
			for n := 0; n < MaxSpeakers-1; n++ {
				label := fmt.Sprintf("speaker_%d", n)
				if !used[label] {
					used[label] = true
					mapped[name] = label
					break
				}
			}
		}
		label, v := mapped[name], vectors[name]
		if label == pooled || len(v) == 0 {
			continue
		}
		if prior := s.Centroids[label]; len(prior) == 0 {
			s.Centroids[label] = v
		} else if voiceCosine(v, prior) >= 0.84 {
			var norm float64
			for i := range prior {
				prior[i] = 0.8*prior[i] + 0.2*v[i]
				norm += prior[i] * prior[i]
			}
			for i := range prior {
				prior[i] /= math.Sqrt(norm)
			}
		}
	}

	out := make([]Turn, 0, len(previous)+len(local))
	out = append(out, previous...)
	for _, t := range local {
		t.Start, t.End = max(start, t.Start+offset), min(end, t.End+offset)
		if t.End <= t.Start {
			continue
		}
		if t.Pooled {
			t.Speaker = pooled
		} else {
			t.Speaker = mapped[t.Speaker]
		}
		t.Pooled = t.Speaker == pooled
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	s.mark(start, end)
	return out
}

func voiceCosine(a, b []float64) float64 {
	if len(a) != len(b) {
		return 0
	}
	var score float64
	for i, x := range a {
		score += x * b[i]
	}
	return score
}
