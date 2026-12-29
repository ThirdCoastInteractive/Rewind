package commentfmt

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// kickEmote is the chat token Kick writes for a custom emoji:
// [emote:6039839:kinocasinogamingmilomugshot]
var kickEmote = regexp.MustCompile(`(?i)\[emote:\d+:([^\]]*)\]`)

// NormalizeEmotes turns Kick emote tokens into their names. A run of the same
// token becomes "name xN". Plain text is unchanged, and the result is stable
// if applied again. Message bodies stay stored as the original tokens; this
// is the display form.
func NormalizeEmotes(s string) string {
	locs := kickEmote.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	var prev rune
	write := func(chunk string) {
		if chunk == "" {
			return
		}
		next, _ := utf8.DecodeRuneInString(chunk)
		if wantEmoteSpace(prev, next) {
			b.WriteByte(' ')
		}
		b.WriteString(chunk)
		prev, _ = utf8.DecodeLastRuneInString(chunk)
	}
	last := 0
	for i := 0; i < len(locs); {
		name := strings.TrimSpace(s[locs[i][2]:locs[i][3]])
		write(s[last:locs[i][0]])
		n := 1
		end := locs[i][1]
		j := i + 1
		for j < len(locs) {
			gap := s[end:locs[j][0]]
			nextName := strings.TrimSpace(s[locs[j][2]:locs[j][3]])
			if strings.TrimSpace(gap) != "" || nextName != name {
				break
			}
			n++
			end = locs[j][1]
			j++
		}
		if name != "" {
			token := name
			if n > 1 {
				token = name + " x" + strconv.Itoa(n)
			}
			write(token)
		}
		last = end
		i = j
	}
	write(s[last:])
	return b.String()
}

func wantEmoteSpace(prev, next rune) bool {
	if prev == 0 || unicode.IsSpace(prev) || unicode.IsSpace(next) || unicode.IsPunct(next) {
		return false
	}
	switch prev {
	case '(', '[', '{', '<', '"', '\'', '“', '‘':
		return false
	}
	return true
}
