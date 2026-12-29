package censor

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Entry is one word the curse filter knows about.
// Removed built-in words stay in the list so an admin can put them back.
// Active describes matching when filtering is enabled.
type Entry struct {
	Word    string `json:"word"`
	List    string `json:"list"`
	Active  bool   `json:"active"`
	Removed bool   `json:"removed"`
}

var builtins = []struct {
	kind  string
	words []string
}{
	{"strong", strongList},
	{"slur", slurList},
	{"moderate", moderateList},
	{"mild", mildList},
}

var builtinKind = func() map[string]string {
	out := make(map[string]string)
	for _, list := range builtins {
		for _, w := range list.words {
			out[w] = list.kind
		}
	}
	return out
}()

// Catalog and the matcher share the same tier and per-word overrides.
func Catalog(o Options) []Entry {
	m := newMatcher(o)
	out := make([]Entry, 0, len(builtinKind)+len(m.extra))
	add := func(kind, w string) {
		out = append(out, Entry{Word: w, List: kind, Active: m.wordBlocked(w), Removed: allowed(m, w)})
	}
	for _, list := range builtins {
		for _, w := range list.words {
			add(list.kind, w)
		}
	}
	for _, w := range orderedFolded(o.Extra) {
		if _, builtin := builtinKind[w]; !builtin {
			add("extra", w)
		}
	}
	return out
}

// EditLexicon changes the saved extra and allow strings.
// remove of a built-in word adds it to the allow list. remove of an added word deletes it.
// add also opts individual moderate or mild words in without enabling a whole tier.
// restore is an alias of add.
func EditLexicon(extra, allow, action, word string) (string, string, error) {
	switch action {
	case "restore":
		action = "add"
	case "add", "remove":
	default:
		return extra, allow, errf("action must be add or remove")
	}
	folded := firstFold(word)
	if folded == "" || utf8.RuneCountInString(folded) < minExtraLen {
		return extra, allow, errf("word is too short")
	}
	if utf8.RuneCountInString(folded) > 64 {
		return extra, allow, errf("word is too long")
	}
	extras := editableExtras(orderedFolded(extra))
	allows := orderedFolded(allow)
	kind, builtin := builtinKind[folded]
	switch action {
	case "add":
		allows = dropWord(allows, folded)
		if !builtin || optionalKind(kind) {
			extras = appendUnique(extras, folded)
		}
	case "remove":
		if !builtin && !containsWord(extras, folded) {
			return extra, allow, errf("word is not on the filter")
		}
		extras = dropWord(extras, folded)
		if builtin {
			allows = appendUnique(allows, folded)
		}
	}
	nextExtra := strings.Join(extras, ", ")
	nextAllow := strings.Join(allows, ", ")
	if len(nextExtra) > 1024 || len(nextAllow) > 1024 {
		return extra, allow, errf("word list is too long")
	}
	return nextExtra, nextAllow, nil
}

func firstFold(raw string) string {
	forms := foldForms(raw)
	if len(forms) == 0 || utf8.RuneCountInString(forms[0]) < minExtraLen {
		return ""
	}
	return forms[0]
}

func orderedFolded(s string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	}) {
		f := firstFold(part)
		if f == "" {
			continue
		}
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return out
}

func optionalKind(kind string) bool {
	return kind == "moderate" || kind == "mild"
}

func editableExtras(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if kind, ok := builtinKind[w]; ok && !optionalKind(kind) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func dropWord(words []string, word string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if w != word {
			out = append(out, w)
		}
	}
	return out
}

func appendUnique(words []string, word string) []string {
	if containsWord(words, word) {
		return words
	}
	return append(words, word)
}

func containsWord(words []string, word string) bool {
	for _, w := range words {
		if w == word {
			return true
		}
	}
	return false
}
