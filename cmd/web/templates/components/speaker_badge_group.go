package components

import "strings"

// GroupSpeakerBadges keeps one chip per person.
// Badges that share a person id collapse. With no person id, badges that share
// a case-folded display name collapse. The kept chip prefers a person link or a wiki link.
func GroupSpeakerBadges(speakers []SpeakerBadge) []SpeakerBadge {
	n := len(speakers)
	if n < 2 {
		return speakers
	}
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if sameSpeakerPerson(speakers[i], speakers[j]) {
				union(i, j)
			}
		}
	}
	order := make([]int, 0, n)
	buckets := make(map[int][]SpeakerBadge, n)
	for i, badge := range speakers {
		root := find(i)
		if _, ok := buckets[root]; !ok {
			order = append(order, root)
		}
		buckets[root] = append(buckets[root], badge)
	}
	out := make([]SpeakerBadge, 0, len(order))
	for _, root := range order {
		out = append(out, collapseSpeakerBadgeGroup(buckets[root]))
	}
	return out
}

// sameSpeakerPerson is true when both badges name one person.
// Two set person ids must match. Otherwise the case-folded display names must match.
func sameSpeakerPerson(a, b SpeakerBadge) bool {
	ap := strings.TrimSpace(a.PersonID)
	bp := strings.TrimSpace(b.PersonID)
	if ap != "" && bp != "" {
		return strings.EqualFold(ap, bp)
	}
	an := strings.ToLower(strings.TrimSpace(a.DisplayName))
	bn := strings.ToLower(strings.TrimSpace(b.DisplayName))
	return an != "" && an == bn
}

func collapseSpeakerBadgeGroup(group []SpeakerBadge) SpeakerBadge {
	if len(group) == 0 {
		return SpeakerBadge{}
	}
	bestIdx := 0
	bestRank := speakerBadgeLinkRank(group[0])
	for i := 1; i < len(group); i++ {
		if rank := speakerBadgeLinkRank(group[i]); rank > bestRank {
			bestIdx = i
			bestRank = rank
		}
	}
	best := group[bestIdx]
	for _, badge := range group {
		if strings.TrimSpace(best.DisplayName) == "" {
			best.DisplayName = badge.DisplayName
		}
		if strings.TrimSpace(best.PersonID) == "" {
			best.PersonID = badge.PersonID
		}
		if strings.TrimSpace(best.CreatorURL) == "" {
			best.CreatorURL = badge.CreatorURL
		}
		if strings.TrimSpace(best.WikiURL) == "" {
			best.WikiURL = badge.WikiURL
		}
		if strings.TrimSpace(best.Speaker) == "" {
			best.Speaker = badge.Speaker
		}
		if strings.TrimSpace(best.UnlinkAction) == "" {
			best.UnlinkAction = badge.UnlinkAction
		}
		if SafeSpeakerColor(best.Color) == "" {
			if color := SafeSpeakerColor(badge.Color); color != "" {
				best.Color = color
			}
		}
		if !best.IsVoiceMatch && badge.IsVoiceMatch {
			best.IsVoiceMatch = true
			best.MatchScore = badge.MatchScore
		}
	}
	return best
}

func speakerChipLabel(badge SpeakerBadge) string {
	if name := strings.TrimSpace(badge.DisplayName); name != "" {
		return name
	}
	if name := strings.TrimSpace(badge.Speaker); name != "" {
		return name
	}
	return "speaker"
}

// speakerBadgeLinkRank prefers a badge that has a person link or a wiki link.
func speakerBadgeLinkRank(badge SpeakerBadge) int {
	rank := 0
	if strings.TrimSpace(badge.WikiURL) != "" {
		rank += 2
	}
	if strings.TrimSpace(badge.PersonID) != "" || strings.TrimSpace(badge.CreatorURL) != "" {
		rank += 2
	}
	return rank
}
