package topics

import "strings"

var proceduralExact = map[string]bool{
	"minutes-approval":                   true,
	"technical-setup":                    true,
	"public-comment":                     true,
	"public-forum":                       true,
	"opening-remarks":                    true,
	"episode-overview":                   true,
	"committee-of-the-whole-motion":      true,
	"executive-session-release":          true,
	"meeting-start":                      true,
	"community-outcry":                   true,
	"committee-criticism":                true,
	"contrarian-arguments":               true,
	"opt-out-mechanisms":                 true,
	"risk-assessment":                    true,
	"personal-growth":                    true,
	"logical-fallacies":                  true,
	"privacy-advocacy":                   true,
	"safety-claims":                      true,
	"podcast-intro":                      true,
	"podcast-intro-and-episode-overview": true,
	"conclusion":                         true,
	"sponsorship":                        true,
	"outro":                              true,
	"recap":                              true,
	"viral-video":                        true,
	// Chapter shape. A subject a person would look up does not live here.
	"opening":               true,
	"discussion":            true,
	"analysis":              true,
	"reaction":              true,
	"reactions":             true,
	"confrontation":         true,
	"closing":               true,
	"conflict":              true,
	"banter":                true,
	"critique":              true,
	"story":                 true,
	"debate":                true,
	"strategy":              true,
	"interaction":           true,
	"interview":             true,
	"background":            true,
	"review":                true,
	"break":                 true,
	"comparison":            true,
	"anecdote":              true,
	"anecdotes":             true,
	"advice":                true,
	"challenge":             true,
	"challenges":            true,
	"escalation":            true,
	"commentary":            true,
	"transition":            true,
	"narrative":             true,
	"context":               true,
	"speculation":           true,
	"clarification":         true,
	"announcement":          true,
	"conversation":          true,
	"reveal":                true,
	"aftermath":             true,
	"promo":                 true,
	"promotion":             true,
	"logistics":             true,
	"arrival":               true,
	"reflection":            true,
	"gratitude":             true,
	"appearance":            true,
	"return":                true,
	"departure":             true,
	"release":               true,
	"status":                true,
	"verification":          true,
	"identification":        true,
	"behavior":              true,
	"behaviour":             true,
	"influence":             true,
	"success":               true,
	"failure":               true,
	"denial":                true,
	"support":               true,
	"action":                true,
	"origin":                true,
	"origins":               true,
	"resolution":            true,
	"dynamics":              true,
	"controversy":           true,
	"dispute":               true,
	"allegation":            true,
	"allegations":           true,
	"accusation":            true,
	"accusations":           true,
	"incident":              true,
	"humor":                 true,
	"humour":                true,
	"performance":           true,
	"discovery":             true,
	"relationship":          true,
	"relationships":         true,
	"personal-anecdote":     true,
	"personal-anecdotes":    true,
	"personal-history":      true,
	"personal-life":         true,
	"audience-interaction":  true,
	"audience-engagement":   true,
	"family-dynamics":       true,
	"relationship-dynamics": true,
	"social-dynamics":       true,
	"social-commentary":     true,
	"political-commentary":  true,
	"public-opinion":        true,
	"public-perception":     true,
	"content-creation":      true,
	"legal-strategy":        true,
	"legal-consequences":    true,
	"conflict-resolution":   true,
	"police-interaction":    true,
	"police-response":       true,
}

// proceduralName is a bare given name. "Ben" is not an identity; "Ben Avery" is.
var proceduralName = map[string]bool{
	"alex": true, "anthony": true, "ari": true, "ben": true, "brett": true,
	"brian": true, "candace": true, "chad": true, "charlie": true, "drew": true,
	"eddie": true, "ethan": true, "frank": true, "greg": true, "hannah": true,
	"hasan": true, "hassan": true, "jackie": true, "jair": true, "jake": true,
	"jared": true, "jay": true, "jeff": true, "jeremy": true, "joe": true,
	"joey": true, "josh": true, "karen": true, "louis": true, "lucy": true,
	"matt": true, "melanie": true, "patrick": true, "paul": true, "phil": true,
	"ralph": true, "ray": true, "rich": true, "richard": true, "sam": true,
	"shane": true, "steve": true, "ted": true, "tim": true, "tony": true,
}

var proceduralTail = map[string]bool{
	"arguments":    true,
	"mechanisms":   true,
	"approval":     true,
	"setup":        true,
	"motion":       true,
	"remarks":      true,
	"overview":     true,
	"criticism":    true,
	"comment":      true,
	"forum":        true,
	"growth":       true,
	"assessment":   true,
	"intro":        true,
	"introduction": true,
	"conclusion":   true,
	"sponsorship":  true,
	"outro":        true,
	"recap":        true,
}

// yearBucketTail is a broad category. "2024 Science" is a calendar bucket, not a subject.
// A specific name such as "2024 Presidential Election" is not in this set.
var yearBucketTail = map[string]bool{
	"agriculture": true, "ai": true, "business": true, "calendar": true, "career": true,
	"comedy": true, "community": true, "construction": true, "culture": true, "design": true,
	"diy": true, "drama": true, "economy": true, "education": true, "election": true,
	"engineering": true, "environment": true, "exploration": true, "food": true, "gaming": true,
	"gear": true, "health": true, "hobbies": true, "home": true, "housing": true,
	"immigration": true, "infrastructure": true, "law": true, "lawsuits": true, "legislation": true,
	"lifestyle": true, "media": true, "midterms": true, "movies": true, "music": true,
	"news": true, "olympics": true, "philosophy": true, "politics": true, "psychology": true,
	"public": true, "safety": true, "science": true, "security": true, "space": true,
	"spaceflight": true, "sports": true, "tech": true, "technology": true, "travel": true,
}

// IsYearBucket reports a bare year, a year plus one word, or a year plus only generic categories.
// "Science in 2024", "2024 Tech", and "2024 AI Safety" are buckets.
// "2024 Presidential Election" is not.
func IsYearBucket(raw string) bool {
	norm := Normalize(raw)
	if isYear(norm) {
		return true
	}
	if len(norm) > 5 && norm[4] == '-' && isYear(norm[:4]) && genericYearTail(norm[5:]) {
		return true
	}
	if i := strings.LastIndex(norm, "-in-"); i > 0 && isYear(norm[i+4:]) && genericYearTail(norm[:i]) {
		return true
	}
	return false
}

// genericYearTail is one word ("2024 Gaming") or a phrase made only of category words
// ("2024 AI Safety"). A leftover proper name such as "presidential" keeps the label.
func genericYearTail(rest string) bool {
	if rest == "" {
		return true
	}
	if !strings.Contains(rest, "-") {
		return true
	}
	for _, part := range strings.Split(rest, "-") {
		if part == "" || !yearBucketTail[part] {
			return false
		}
	}
	return true
}

func isYear(s string) bool {
	if len(s) != 4 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s[0] == '1' || s[0] == '2'
}

// IsProcedural reports chapter-glue labels that must not become catalog identities.
func IsProcedural(raw string) bool {
	norm := Normalize(raw)
	if norm == "" {
		return true
	}
	if IsYearBucket(norm) {
		return true
	}
	if proceduralExact[norm] || proceduralName[norm] {
		return true
	}
	if i := strings.LastIndex(norm, "-"); i >= 0 {
		if proceduralTail[norm[i+1:]] {
			return true
		}
	} else if proceduralTail[norm] {
		return true
	}
	return false
}
