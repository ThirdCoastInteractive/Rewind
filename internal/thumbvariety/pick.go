// Package thumbvariety chooses a thumbnail template a channel has not just used.
package thumbvariety

import (
	"fmt"
	"sort"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

// Candidate is one template the picker may return.
type Candidate struct {
	Key  string
	Tags []string
}

// Pick chooses a template key.
// allowed, when non-empty, is the show's template list.
// people of 2 or more prefers vs, split, and game tags. One person prefers
// reaction, face, minimal, and portrait.
// recent is newest first. Keys inside the window are skipped when another
// candidate remains. An empty candidate list is an error.
func Pick(allowed []string, people int, recent []string, window int, candidates []Candidate) (string, error) {
	if window <= 0 {
		window = thumbtmpl.DefaultRecentWindow
	}
	allow := map[string]bool{}
	for _, key := range allowed {
		if key != "" {
			allow[key] = true
		}
	}
	if len(recent) > window {
		recent = recent[:window]
	}
	used := map[string]bool{}
	for _, key := range recent {
		used[key] = true
	}
	prefer := singleTags
	if people >= 2 {
		prefer = groupTags
	}
	type row struct {
		key   string
		score int
		index int
	}
	pool := make([]row, 0, len(candidates))
	for i, c := range candidates {
		if c.Key == "" {
			continue
		}
		if len(allow) > 0 && !allow[c.Key] {
			continue
		}
		score := 0
		for _, tag := range c.Tags {
			if prefer[tag] {
				score += 10
			}
		}
		pool = append(pool, row{key: c.Key, score: score, index: i})
	}
	if len(pool) == 0 {
		return "", fmt.Errorf("no template to pick")
	}
	fresh := make([]row, 0, len(pool))
	for _, row := range pool {
		if !used[row.key] {
			fresh = append(fresh, row)
		}
	}
	use := pool
	if len(fresh) > 0 {
		use = fresh
	}
	sort.SliceStable(use, func(i, j int) bool {
		if use[i].score != use[j].score {
			return use[i].score > use[j].score
		}
		return use[i].index < use[j].index
	})
	return use[0].key, nil
}

var singleTags = map[string]bool{"reaction": true, "face": true, "minimal": true, "portrait": true}
var groupTags = map[string]bool{"vs": true, "split": true, "game": true}
