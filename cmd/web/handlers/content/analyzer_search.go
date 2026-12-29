package content

import (
	"net/url"
	"strconv"
	"strings"
)

// SearchLayer is one analyzer term. Layers that share Group are AND;
// different groups are OR. Exclude negates that term.
// Fields match templates.AnalyzerSearchLayer.
type SearchLayer struct {
	Group   int
	Scope   string
	Query   string
	Exclude bool
}

// SearchLayersFromQuery reads the channel analyzer GET form.
//
// Rows are the parallel parameters group, scope, and q. A row is kept when
// any of the three is non-blank, so an empty query box still round-trips.
// name is the uploader and never becomes a layer. exclude values are
// 0-based indexes of those rows (the checkbox value); unchecked boxes are
// omitted. add=1 appends one empty layer in the last group. from, to,
// format, and availability are the filters. AND/OR is left to search.
func SearchLayersFromQuery(q url.Values) (layers []SearchLayer, from, to string, formats, availability []string) {
	if q == nil {
		return nil, "", "", nil, nil
	}
	groups := q["group"]
	scopes := q["scope"]
	queries := q["q"]
	n := len(groups)
	if len(scopes) > n {
		n = len(scopes)
	}
	if len(queries) > n {
		n = len(queries)
	}
	excluded := excludeRowIndexes(q["exclude"])
	for i := 0; i < n; i++ {
		groupRaw := strings.TrimSpace(fieldAt(groups, i))
		scopeRaw := strings.TrimSpace(fieldAt(scopes, i))
		query := strings.TrimSpace(fieldAt(queries, i))
		if groupRaw == "" && scopeRaw == "" && query == "" {
			continue
		}
		layers = append(layers, SearchLayer{
			Group:   parseSearchGroup(groupRaw),
			Scope:   canonicalSearchScope(scopeRaw),
			Query:   query,
			Exclude: excluded[i],
		})
	}
	if searchAddLayer(q) {
		group := 0
		if len(layers) > 0 {
			group = layers[len(layers)-1].Group
		}
		layers = append(layers, SearchLayer{Group: group, Scope: "spoken"})
	}
	from = strings.TrimSpace(q.Get("from"))
	to = strings.TrimSpace(q.Get("to"))
	formats = pickSearchValues(q["format"], searchFormats)
	availability = pickSearchValues(q["availability"], searchAvailability)
	return layers, from, to, formats, availability
}

var searchFormats = []string{"video", "livestream", "short"}

var searchAvailability = []string{
	"public", "unlisted", "members_only", "private", "deleted", "missing", "unknown",
}

func fieldAt(values []string, i int) string {
	if i < 0 || i >= len(values) {
		return ""
	}
	return values[i]
}

func parseSearchGroup(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func canonicalSearchScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "spoken", "chat", "description", "tags", "title":
		return strings.ToLower(strings.TrimSpace(scope))
	default:
		return "spoken"
	}
}

// excludeRowIndexes treats each exclude value as a row index.
// exclude=1 marks the second submitted row, not "true" on the first.
func excludeRowIndexes(values []string) map[int]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[int]bool, len(values))
	for _, raw := range values {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n < 0 {
			continue
		}
		out[n] = true
	}
	return out
}

func searchAddLayer(q url.Values) bool {
	for _, raw := range q["add"] {
		if strings.TrimSpace(raw) == "1" {
			return true
		}
	}
	return false
}

func pickSearchValues(values, allowed []string) []string {
	if len(values) == 0 {
		return nil
	}
	ok := make(map[string]struct{}, len(allowed))
	for _, item := range allowed {
		ok[item] = struct{}{}
	}
	var out []string
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		key := strings.ToLower(strings.TrimSpace(raw))
		if _, allowed := ok[key]; !allowed {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}
