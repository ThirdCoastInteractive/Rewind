package search

import (
	"encoding/json"
	"strings"
	"unicode"
)

// NormalizeLibrarySearchIn resolves the source of unqualified Videos search text.
// The library scope searches titles and descriptions. Other sources are opt-in.
func NormalizeLibrarySearchIn(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "transcript":
		return "transcript"
	case "chapter":
		return "chapter"
	case "comments":
		return "comments"
	default:
		return "library"
	}
}

// FieldClause restricts a phrase to one source in the archive.
type FieldClause struct {
	Field string `json:"field"`
	Text  string `json:"text"`
}

// LibraryQuery separates ordinary search text from field-specific phrases.
type LibraryQuery struct {
	General Result
	Fields  []FieldClause
}

// FieldsJSON returns the parameterized SQL representation of the field clauses.
func (q LibraryQuery) FieldsJSON() []byte {
	b, _ := json.Marshal(q.Fields)
	if len(q.Fields) == 0 {
		return []byte("[]")
	}
	return b
}

var libraryQuotes = strings.NewReplacer("“", `"`, "”", `"`, "„", `"`, "’", "'", "‘", "'")

// ParseLibrary recognizes scopes outside quotes. An unquoted scope consumes
// text until the next scope; a quoted scope consumes only its quoted phrase.
func ParseLibrary(raw string) LibraryQuery {
	var out LibraryQuery
	var general []string
	r := []rune(libraryQuotes.Replace(raw))
	for i := 0; i < len(r); {
		if unicode.IsSpace(r[i]) {
			i++
			continue
		}
		start := i
		field, width := libraryScope(r[i:])
		if field != "" {
			i += width
			// A space after the colon is common when pasting a phrase.
			j := i
			for j < len(r) && unicode.IsSpace(r[j]) {
				j++
			}
			if j < len(r) && r[j] == '"' {
				i = j
			}
		} else if i+1 < len(r) && r[i] == '-' && r[i+1] == '"' {
			i++
		}
		if i < len(r) && r[i] == '"' {
			i++
			valueStart := i
			for i < len(r) && r[i] != '"' {
				i++
			}
			value := string(r[valueStart:i])
			if i < len(r) {
				i++
			}
			if field != "" {
				out.Fields = append(out.Fields, FieldClause{field, strings.TrimSpace(value)})
			} else {
				general = append(general, string(r[start:i]))
			}
			continue
		}
		valueStart := i
		for i < len(r) {
			if unicode.IsSpace(r[i]) {
				if field == "" {
					break
				}
				j := i
				for j < len(r) && unicode.IsSpace(r[j]) {
					j++
				}
				if next, _ := libraryScope(r[j:]); next != "" {
					break
				}
				i = j
				continue
			}
			i++
		}
		if field != "" {
			out.Fields = append(out.Fields, FieldClause{field, strings.TrimSpace(string(r[valueStart:i]))})
		} else {
			general = append(general, string(r[start:i]))
		}
	}
	out.General = compileLibraryText(strings.Join(general, " "))
	return out
}

func libraryScope(r []rune) (string, int) {
	if len(r) < 6 || (r[0] != 'i' && r[0] != 'I') {
		return "", 0
	}
	s := strings.ToLower(string(r[:min(len(r), len("indescription:"))]))
	for _, field := range []string{"title", "url", "context", "transcript", "description", "uploader"} {
		prefix := "in" + field + ":"
		if strings.HasPrefix(s, prefix) {
			return field, len(prefix)
		}
	}
	return "", 0
}

// InputHint distinguishes a malformed query from a valid search with no hits.
func (q LibraryQuery) InputHint() string {
	if q.General.Raw != "" && !q.General.HasPositive {
		return "Enter a word or phrase to search for. Use a minus sign to exclude a word."
	}
	for _, f := range q.Fields {
		if f.Text == "" || (f.Field != "url" && !strings.ContainsFunc(f.Text, isWordRune)) {
			return "Add a value after in" + f.Field + ":"
		}
	}
	return ""
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// Turn pasted separators into word boundaries, never tsquery operators. Keep
// connector words inside quotes so "rock and roll" is an adjacent phrase.
func compileLibraryText(raw string) Result {
	var tokens []token
	for _, t := range splitTokens(raw) {
		parts := strings.FieldsFunc(t.text, func(r rune) bool { return !isWordRune(r) })
		if len(parts) == 0 {
			continue
		}
		if t.phrase || (len(parts) > 1 && (t.negated || strings.Contains(t.text, "'"))) {
			tokens = append(tokens, token{text: strings.Join(parts, " "), phrase: true, negated: t.negated})
			continue
		}
		for _, part := range parts {
			if sanitizeLexeme(part) != "" {
				tokens = append(tokens, token{text: part, negated: t.negated})
			}
		}
	}
	return compileTokens(raw, tokens, true)
}

// MatchRanges identifies positive query words for display. The offsets are
// byte offsets in the original text so the renderer can escape each piece.
func (r Result) MatchRanges(text string) [][2]int {
	if !r.HasPositive {
		return nil
	}
	exact := make(map[string]bool)
	prefix := ""
	for i, t := range r.tokens {
		if t.negated {
			continue
		}
		if i == len(r.tokens)-1 && !t.phrase {
			prefix = strings.ToLower(t.text)
			continue
		}
		for _, word := range strings.Fields(t.text) {
			exact[strings.ToLower(word)] = true
		}
	}
	var ranges [][2]int
	start := -1
	finish := func(end int) {
		if start < 0 {
			return
		}
		word := strings.ToLower(text[start:end])
		if exact[word] || (prefix != "" && strings.HasPrefix(word, prefix)) {
			ranges = append(ranges, [2]int{start, end})
		}
		start = -1
	}
	for i, ch := range text {
		if !isWordRune(ch) {
			finish(i)
		} else if start < 0 {
			start = i
		}
	}
	finish(len(text))
	return ranges
}
