package creators

import "strings"

// creatorPageSize returns the list page length. Zero keeps 50. Values above 50 clamp to 50.
func creatorPageSize(n int) int {
	if n <= 0 {
		return 50
	}
	if n > 50 {
		return 50
	}
	return n
}

// entryNameMatches reports a case-insensitive substring match. An empty query matches every name.
func entryNameMatches(name, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(name), q)
}

// filterEntriesByName keeps entries whose name contains query.
func filterEntriesByName(entries []Entry, query string) []Entry {
	if strings.TrimSpace(query) == "" {
		return entries
	}
	out := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		if entryNameMatches(entry.Name, query) {
			out = append(out, entry)
		}
	}
	return out
}

// pageEntries returns one 1-based page. pageSize follows creatorPageSize.
// A page past the end clamps to the last page.
func pageEntries(entries []Entry, page, pageSize int) (visible []Entry, total, outPage, pages int) {
	size := creatorPageSize(pageSize)
	if page < 1 {
		page = 1
	}
	total = len(entries)
	if total > 0 {
		pages = (total-1)/size + 1
	}
	if pages == 0 {
		page = 1
	} else if page > pages {
		page = pages
	}
	start := (page - 1) * size
	end := start + size
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	return entries[start:end], total, page, pages
}
