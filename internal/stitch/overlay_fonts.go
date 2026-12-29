package stitch

import (
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"strings"
)

// RandomOverlayFont is an editing choice. Only the resulting family is saved.
const RandomOverlayFont = "random"

// Load the installed inventory at most once per edit batch. The next edit
// sees new installations, and saved overlays keep their concrete families.
type overlayFontPicker struct {
	families []string
}

func overlayFontFamilies() []string {
	// An installed family can also be bundled. Give each name one entry.
	seen := map[string]bool{"": true, "anton": true, RandomOverlayFont: true}
	return slices.DeleteFunc(CaptionFontFamilies(), func(f string) bool {
		key := strings.ToLower(strings.TrimSpace(f))
		if seen[key] {
			return true
		}
		seen[key] = true
		return false
	})
}

func textOverlayKind(kind string) bool {
	switch kind {
	case "text", "callout", SourceTimestamp, DeadAirTally:
		return true
	}
	return false
}

func (p *overlayFontPicker) resolve(s *Snapshot, layer, old *Overlay, layers []Overlay) {
	request := strings.TrimSpace(layer.Font)
	random := strings.EqualFold(request, RandomOverlayFont)
	if !textOverlayKind(layer.Kind) {
		// Hidden font controls can still submit the new-layer default.
		if random {
			layer.Font = ""
		}
		return
	}
	if !random {
		if request != "" {
			return
		}
		if old != nil && textOverlayKind(old.Kind) {
			layer.Font = old.Font
			return
		}
	}

	if p.families == nil {
		p.families = overlayFontFamilies()
	}
	// Shuffle by project and round so preview and commit agree, even for
	// identical "COMING UP" overlays created in separate projects.
	uses := make(map[string]int)
	last := ""
	total := 0
	for _, other := range layers {
		if textOverlayKind(other.Kind) && other.Font != "" {
			last = strings.ToLower(other.Font)
			uses[last]++
			total++
		}
	}
	order := slices.Clone(p.families)
	h := fnv.New64a()
	fmt.Fprintf(h, "%s/%s", s.ID.String(), s.Document.Title)
	rng := rand.New(rand.NewPCG(h.Sum64(), uint64(total/len(order))))
	rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })

	// Prefer the least-used families. When rerolling, walk forward through
	// the shuffle instead of bouncing between two choices.
	if old != nil {
		last = strings.ToLower(old.Font)
	}
	start := 0
	for i, f := range order {
		if strings.EqualFold(f, last) {
			start = i + 1
			break
		}
	}
	best := len(layers) + 1
	for i := range order {
		family := order[(start+i)%len(order)]
		key := strings.ToLower(family)
		if key != last && uses[key] < best {
			layer.Font, best = family, uses[key]
			if best == 0 {
				break
			}
		}
	}
}
