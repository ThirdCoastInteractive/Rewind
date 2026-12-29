// Package analyzer searches one channel's archive by scoped text layers.
//
// A group is the AND of its layers. Groups are OR of each other. Exclude
// layers are NOT. Search probes 2001 matches, keeps 2000, and sets Partial
// when the extra row exists. Transcript cues are loaded only for spoken hits
// inside the first 25 ids.
//
// Search runs StatementTimeoutSQL on the same connection as the reads. When
// the store can begin a transaction (*pgxpool.Pool, pgx.Tx, *pgx.Conn), Search
// does that first so SET LOCAL applies to every following statement. A pool
// used directly would otherwise check out a different connection per query.
package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/utils/commentfmt"
)

const (
	scopeSpoken      = "spoken"
	scopeChat        = "chat"
	scopeDescription = "description"
	scopeTags        = "tags"
	scopeTitle       = "title"

	matchKeep    = 2000
	matchFetch   = matchKeep + 1
	snippetCount = 30
	snippetRunes = 180
)

// StatementTimeoutSQL is the prefix Search executes before reading.
// PostgreSQL only honors SET LOCAL inside a transaction on that connection.
const StatementTimeoutSQL = "SET LOCAL statement_timeout = '3s'"

// Layer is one scoped clause. Layers that share Group are AND-ed.
// Exclude layers are NOT. Scope is spoken, chat, description, tags, or title.
type Layer struct {
	Group   int
	Scope   string
	Query   string
	Exclude bool
}

// Request is one channel-scoped analyzer search.
// Nil From, To, Formats, or Availability means that filter is off.
type Request struct {
	ChannelIDs   []pgtype.UUID
	Layers       []Layer
	From         *time.Time
	To           *time.Time
	Formats      []string
	Availability []string
}

// Hit is one matching video. Snippet and StartSec are set only for the first
// 25 hits. Spoken StartSec is the matching cue start. Chat StartSec is
// raw time_in_seconds when that value is numeric.
type Hit struct {
	VideoID  pgtype.UUID
	Title    string
	Format   string
	Media    string
	Src      string
	Upload   time.Time
	Scope    string
	Snippet  string
	StartSec float64
}

// MonthBucket is a month/format count over the capped match ids only.
type MonthBucket struct {
	Month  string // YYYY-MM
	Format string
	Videos int
}

// Result is the capped search. Matched is len(Hits); when Partial is set that
// is 2000, not the unknown total.
type Result struct {
	Hits    []Hit
	Months  []MonthBucket
	Partial bool
	Matched int
}

// ErrEmptyQuery means the request has no non-exclude layer with text.
// The page shows the rollup chart instead of running this search.
var ErrEmptyQuery = errors.New("empty analyzer query")

// ErrNoChannel means ChannelIDs is empty.
var ErrNoChannel = errors.New("analyzer search requires a channel")

// SearchStore is the read surface Search needs. *pgxpool.Pool, *pgxpool.Conn,
// *pgx.Conn, and pgx.Tx all satisfy it. Tests pass a fake.
type SearchStore interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type txBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

var (
	_ SearchStore = (*pgxpool.Pool)(nil)
	_ SearchStore = pgx.Tx(nil)
	_ txBeginner  = (*pgxpool.Pool)(nil)
	_ txBeginner  = pgx.Tx(nil)
)

// ParseLayers builds layers from repeated form fields.
// groups, scopes, and queries must be the same length.
// excludes is either empty (nothing excluded) or the same length.
// Exclude is set only for "1" or "true". Blank rows are skipped.
// Scope is matched case-insensitively and stored lowercase.
func ParseLayers(groups, scopes, queries, excludes []string) ([]Layer, error) {
	if len(groups) != len(scopes) || len(groups) != len(queries) {
		return nil, fmt.Errorf("parse analyzer layers: groups, scopes, and queries must be the same length")
	}
	if len(excludes) != 0 && len(excludes) != len(groups) {
		return nil, fmt.Errorf("parse analyzer layers: excludes must be empty or the same length as groups")
	}
	out := make([]Layer, 0, len(groups))
	for i := range groups {
		scope := strings.ToLower(strings.TrimSpace(scopes[i]))
		query := strings.TrimSpace(queries[i])
		groupText := strings.TrimSpace(groups[i])
		exclude := false
		if len(excludes) != 0 {
			exclude = excludeValue(excludes[i])
		}
		if scope == "" && query == "" && groupText == "" && !exclude {
			continue
		}
		if scope == "" {
			return nil, fmt.Errorf("parse analyzer layers: missing scope")
		}
		if !validScope(scope) {
			return nil, fmt.Errorf("parse analyzer layers: unknown scope %q", scope)
		}
		group := 0
		if groupText != "" {
			n, err := strconv.Atoi(groupText)
			if err != nil {
				return nil, fmt.Errorf("parse analyzer layers: group %q", groupText)
			}
			group = n
		}
		out = append(out, Layer{Group: group, Scope: scope, Query: query, Exclude: exclude})
	}
	return out, nil
}

func excludeValue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true":
		return true
	default:
		return false
	}
}

func validScope(scope string) bool {
	switch scope {
	case scopeSpoken, scopeChat, scopeDescription, scopeTags, scopeTitle:
		return true
	default:
		return false
	}
}

// Search runs the capped channel query. See SearchSQL for the statement and
// argument order. q nil is an error only after the request validates.
func Search(ctx context.Context, q SearchStore, req Request) (Result, error) {
	sqlText, args, err := SearchSQL(req)
	if err != nil {
		return Result{}, err
	}
	if q == nil {
		return Result{}, errors.New("nil analyzer store")
	}
	if beginner, ok := q.(txBeginner); ok {
		tx, err := beginner.Begin(ctx)
		if err != nil {
			return Result{}, fmt.Errorf("analyzer search: begin: %w", err)
		}
		defer tx.Rollback(ctx)
		res, err := searchOn(ctx, tx, sqlText, args, req)
		if err != nil {
			return Result{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return Result{}, fmt.Errorf("analyzer search: commit: %w", err)
		}
		return res, nil
	}
	return searchOn(ctx, q, sqlText, args, req)
}

func searchOn(ctx context.Context, q SearchStore, sqlText string, args []any, req Request) (Result, error) {
	timeout, matchSQL := splitTimeout(sqlText)
	if err := execQuery(ctx, q, timeout); err != nil {
		return Result{}, fmt.Errorf("analyzer search: statement timeout: %w", err)
	}
	hits, err := queryHits(ctx, q, matchSQL, args)
	if err != nil {
		return Result{}, fmt.Errorf("analyzer search: %w", err)
	}
	keep, partial := applyCap(len(hits))
	hits = hits[:keep]
	res := Result{Hits: hits, Months: []MonthBucket{}, Partial: partial, Matched: keep}
	if keep == 0 {
		return res, nil
	}
	months, err := queryMonths(ctx, q, hitIDs(hits), req.ChannelIDs)
	if err != nil {
		return Result{}, fmt.Errorf("analyzer search: months: %w", err)
	}
	res.Months = months
	if err := fillSnippets(ctx, q, req, hits); err != nil {
		return Result{}, err
	}
	res.Hits = hits
	return res, nil
}

// applyCap keeps at most 2000 matches. n is the number of probed rows.
// n > 2000 (the query fetches 2001) drops the remainder and reports partial.
// Matched uses keep, so a partial result reports 2000.
func applyCap(n int) (keep int, partial bool) {
	if n < 0 {
		return 0, false
	}
	if n > matchKeep {
		return matchKeep, true
	}
	return n, false
}

// layerHit is the raw text-match result for one layer, before exclude inversion.
type layerHit struct {
	Group   int
	Query   string
	Exclude bool
	Matched bool
}

// groupsMatch is the layer boolean. A group matches when every non-blank layer
// matches, with exclude layers inverted. Groups are OR of each other.
// A group with no positive layer does not match: an exclude-only OR would
// otherwise keep almost every video.
func groupsMatch(layers []layerHit) bool {
	type acc struct {
		positive int
		ok       bool
	}
	groups := map[int]*acc{}
	order := make([]int, 0)
	for _, layer := range layers {
		if strings.TrimSpace(layer.Query) == "" {
			continue
		}
		g, ok := groups[layer.Group]
		if !ok {
			g = &acc{ok: true}
			groups[layer.Group] = g
			order = append(order, layer.Group)
		}
		if !layer.Exclude {
			g.positive++
		}
		hit := layer.Matched
		if layer.Exclude {
			hit = !hit
		}
		if !hit {
			g.ok = false
		}
	}
	for _, id := range order {
		g := groups[id]
		if g.positive > 0 && g.ok {
			return true
		}
	}
	return false
}

func execQuery(ctx context.Context, q SearchStore, sql string, args ...any) error {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	if rows == nil {
		return errors.New("nil rows")
	}
	rows.Close()
	return rows.Err()
}

func queryHits(ctx context.Context, q SearchStore, sql string, args []any) ([]Hit, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("nil rows")
	}
	defer rows.Close()
	hits := make([]Hit, 0)
	for rows.Next() {
		var hit Hit
		var upload pgtype.Date
		if err := rows.Scan(&hit.VideoID, &hit.Title, &hit.Format, &hit.Media, &hit.Src, &upload, &hit.Scope); err != nil {
			return nil, err
		}
		if upload.Valid {
			hit.Upload = upload.Time
		}
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

func queryMonths(ctx context.Context, q SearchStore, ids, channels []pgtype.UUID) ([]MonthBucket, error) {
	rows, err := q.Query(ctx, MonthCountSQL, ids, channels)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("nil rows")
	}
	defer rows.Close()
	out := make([]MonthBucket, 0)
	for rows.Next() {
		var month *string
		var format string
		var n int64
		if err := rows.Scan(&month, &format, &n); err != nil {
			return nil, err
		}
		bucket := MonthBucket{Format: format, Videos: int(n)}
		if month != nil {
			bucket.Month = *month
		}
		out = append(out, bucket)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortMonths(out)
	return out, nil
}

func sortMonths(out []MonthBucket) {
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && monthLess(out[j], out[j-1]) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
}

func monthLess(a, b MonthBucket) bool {
	if a.Month != b.Month {
		return a.Month < b.Month
	}
	return a.Format < b.Format
}

func fillSnippets(ctx context.Context, q SearchStore, req Request, hits []Hit) error {
	n := len(hits)
	if n > snippetCount {
		n = snippetCount
	}
	if n == 0 {
		return nil
	}
	head := hits[:n]
	var spokenIDs, chatIDs, textIDs []pgtype.UUID
	for i := range head {
		switch head[i].Scope {
		case scopeSpoken:
			spokenIDs = append(spokenIDs, head[i].VideoID)
		case scopeChat:
			chatIDs = append(chatIDs, head[i].VideoID)
		case scopeDescription, scopeTags:
			textIDs = append(textIDs, head[i].VideoID)
		case scopeTitle:
			head[i].Snippet = head[i].Title
		}
	}
	spokenQueries := queriesFor(req.Layers, scopeSpoken)
	if len(spokenIDs) > 0 && len(spokenQueries) > 0 {
		cues, err := queryCues(ctx, q, spokenIDs, req.ChannelIDs)
		if err != nil {
			return fmt.Errorf("analyzer search: cues: %w", err)
		}
		for i := range head {
			if head[i].Scope != scopeSpoken {
				continue
			}
			list := cues[uuidKey(head[i].VideoID)]
			for _, query := range spokenQueries {
				cue, ok := cueForQuery(list, query)
				if !ok {
					continue
				}
				idx := 0
				for n := range list {
					if list[n].Start == cue.Start && list[n].Text == cue.Text {
						idx = n
						break
					}
				}
				head[i].Snippet = snippetAround(cueWindow(list, idx), []string{query})
				head[i].StartSec = cue.Start
				break
			}
		}
	}
	chatQueries := queriesFor(req.Layers, scopeChat)
	if len(chatIDs) > 0 && len(chatQueries) > 0 {
		snips, err := queryChat(ctx, q, chatIDs, req.ChannelIDs, chatQueries)
		if err != nil {
			return fmt.Errorf("analyzer search: chat: %w", err)
		}
		for i := range head {
			if head[i].Scope != scopeChat {
				continue
			}
			if snip, ok := snips[uuidKey(head[i].VideoID)]; ok {
				head[i].Snippet = snip.text
				head[i].StartSec = snip.start
			}
		}
	}
	if len(textIDs) > 0 {
		fields, err := queryText(ctx, q, textIDs, req.ChannelIDs)
		if err != nil {
			return fmt.Errorf("analyzer search: text: %w", err)
		}
		descQueries := queriesFor(req.Layers, scopeDescription)
		tagQueries := queriesFor(req.Layers, scopeTags)
		for i := range head {
			field, ok := fields[uuidKey(head[i].VideoID)]
			if !ok {
				continue
			}
			switch head[i].Scope {
			case scopeDescription:
				head[i].Snippet = snippetAround(field.description, descQueries)
			case scopeTags:
				head[i].Snippet = tagSnippet(field.tags, tagQueries)
			}
		}
	}
	return nil
}

type chatSnippet struct {
	text  string
	start float64
}

type textField struct {
	description string
	tags        []string
}

func queryCues(ctx context.Context, q SearchStore, ids, channels []pgtype.UUID) (map[string][]captions.Cue, error) {
	rows, err := q.Query(ctx, cueSQL, ids, channels)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("nil rows")
	}
	defer rows.Close()
	out := map[string][]captions.Cue{}
	for rows.Next() {
		var id pgtype.UUID
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var cues []captions.Cue
		if err := json.Unmarshal(raw, &cues); err != nil {
			continue
		}
		key := uuidKey(id)
		out[key] = append(out[key], cues...)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryChat(ctx context.Context, q SearchStore, ids, channels []pgtype.UUID, queries []string) (map[string]chatSnippet, error) {
	rows, err := q.Query(ctx, chatSnippetSQL, ids, channels, queries)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("nil rows")
	}
	defer rows.Close()
	out := map[string]chatSnippet{}
	for rows.Next() {
		var id pgtype.UUID
		var text string
		var start float64
		if err := rows.Scan(&id, &text, &start); err != nil {
			return nil, err
		}
		out[uuidKey(id)] = chatSnippet{text: commentfmt.NormalizeEmotes(text), start: start}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queryText(ctx context.Context, q SearchStore, ids, channels []pgtype.UUID) (map[string]textField, error) {
	rows, err := q.Query(ctx, textSQL, ids, channels)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("nil rows")
	}
	defer rows.Close()
	out := map[string]textField{}
	for rows.Next() {
		var id pgtype.UUID
		var description string
		var tags []string
		if err := rows.Scan(&id, &description, &tags); err != nil {
			return nil, err
		}
		out[uuidKey(id)] = textField{description: description, tags: tags}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func queriesFor(layers []Layer, scope string) []string {
	var out []string
	for _, layer := range layers {
		if layer.Exclude || strings.ToLower(strings.TrimSpace(layer.Scope)) != scope {
			continue
		}
		query := strings.TrimSpace(layer.Query)
		if query == "" {
			continue
		}
		out = append(out, query)
	}
	return out
}

func hitIDs(hits []Hit) []pgtype.UUID {
	ids := make([]pgtype.UUID, len(hits))
	for i := range hits {
		ids[i] = hits[i].VideoID
	}
	return ids
}

func uuidKey(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return string(id.Bytes[:])
}

// pickCue returns the first cue whose text matches query the way
// websearch_to_tsquery('simple') does: AND of words, quoted phrases,
// uppercase-or-lowercase OR, and -negation. A non-matching cue is skipped.
// cueForQuery picks a cue for a keyword the way pickCue does. A question
// rarely fits in one caption line, so when the whole query misses, the
// longest content word is tried. A one-word or two-word query is unchanged.
func cueForQuery(cues []captions.Cue, query string) (captions.Cue, bool) {
	if cue, ok := pickCue(cues, query); ok {
		return cue, true
	}
	word := distinctiveWord(query)
	if word == "" {
		return captions.Cue{}, false
	}
	return pickCue(cues, word)
}

func distinctiveWord(query string) string {
	best := ""
	for _, raw := range strings.FieldsFunc(query, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '\''
	}) {
		word := strings.ToLower(strings.Trim(raw, "'"))
		if len(word) < 5 || askStopWord[word] {
			continue
		}
		if len(word) > len(best) {
			best = word
		}
	}
	if strings.EqualFold(best, strings.TrimSpace(query)) {
		return ""
	}
	return best
}

var askStopWord = map[string]bool{
	"about": true, "after": true, "again": true, "could": true, "their": true,
	"there": true, "these": true, "those": true, "which": true, "where": true,
	"would": true, "should": true, "other": true, "because": true,
}

func pickCue(cues []captions.Cue, query string) (captions.Cue, bool) {
	query = strings.TrimSpace(query)
	if query == "" {
		return captions.Cue{}, false
	}
	var (
		best         captions.Cue
		fragment     captions.Cue
		bestScore    int
		found        bool
		haveFragment bool
	)
	for _, cue := range cues {
		if !textMatchesQuery(cue.Text, query) {
			continue
		}
		if !haveFragment {
			fragment = cue
			haveFragment = true
		}
		score := cueScore(cue.Text, query)
		if score > bestScore {
			best = cue
			bestScore = score
			found = true
		}
	}
	if found {
		return best, true
	}
	return fragment, haveFragment
}

// cueScore prefers a readable sentence over a caption fragment or a
// long run-on. Fragments score nothing, so they are used only when the
// video has no fuller line.
func cueScore(text, query string) int {
	words := lexemes(text)
	n := len(words)
	if n < 6 {
		return 0
	}
	hits := 0
	for _, lex := range positiveLexemes(query) {
		if containsWord(words, lex) {
			hits++
		}
	}
	if hits < 1 {
		return 0
	}
	dist := n - 12
	if dist < 0 {
		dist = -dist
	}
	base := 100 - dist*6
	if base < 1 {
		base = 1
	}
	return base * hits
}

func cueWindow(cues []captions.Cue, i int) string {
	if i < 0 || i >= len(cues) {
		return ""
	}
	out := ""
	for _, j := range []int{i - 1, i, i + 1} {
		if j < 0 || j >= len(cues) {
			continue
		}
		out = mergeCue(out, cues[j].Text)
	}
	return out
}

// mergeCue joins a caption to the text so far. Rolling captions repeat
// the previous line, so a shared word run is overlapped instead of doubled.
func mergeCue(have, next string) string {
	next = strings.TrimSpace(next)
	if next == "" {
		return strings.TrimSpace(have)
	}
	if strings.TrimSpace(have) == "" {
		return next
	}
	left := strings.Fields(have)
	right := strings.Fields(next)
	max := len(left)
	if len(right) < max {
		max = len(right)
	}
	for n := max; n > 0; n-- {
		if strings.EqualFold(strings.Join(left[len(left)-n:], " "), strings.Join(right[:n], " ")) {
			rest := strings.Join(right[n:], " ")
			if rest == "" {
				return strings.TrimSpace(have)
			}
			return strings.TrimSpace(have) + " " + rest
		}
	}
	return strings.TrimSpace(have) + " " + next
}

func textMatchesQuery(text, query string) bool {
	alts := splitTopOR(query)
	if len(alts) == 0 {
		return false
	}
	for _, alt := range alts {
		if altMatches(text, alt) {
			return true
		}
	}
	return false
}

func altMatches(text, query string) bool {
	toks := parseWebTokens(query)
	if len(toks) == 0 {
		return false
	}
	words := lexemes(text)
	positive := false
	for _, tok := range toks {
		lex := lexemes(tok.text)
		if len(lex) == 0 {
			continue
		}
		found := false
		if tok.phrase || len(lex) > 1 {
			found = containsPhrase(words, lex)
		} else {
			found = containsWord(words, lex[0])
		}
		if tok.negated {
			if found {
				return false
			}
			continue
		}
		positive = true
		if !found {
			return false
		}
	}
	return positive
}

type webToken struct {
	text    string
	phrase  bool
	negated bool
}

func splitTopOR(query string) []string {
	runes := []rune(query)
	var parts []string
	start := 0
	for i := 0; i < len(runes); {
		if runes[i] == '"' {
			i++
			for i < len(runes) && runes[i] != '"' {
				i++
			}
			if i < len(runes) {
				i++
			}
			continue
		}
		if isORAt(runes, i) {
			parts = append(parts, string(runes[start:i]))
			i += 2
			start = i
			continue
		}
		i++
	}
	parts = append(parts, string(runes[start:]))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			out = append(out, part)
		}
	}
	return out
}

func isORAt(runes []rune, i int) bool {
	if i+2 > len(runes) {
		return false
	}
	if (runes[i] != 'o' && runes[i] != 'O') || (runes[i+1] != 'r' && runes[i+1] != 'R') {
		return false
	}
	beforeOK := i == 0 || unicode.IsSpace(runes[i-1])
	afterOK := i+2 == len(runes) || unicode.IsSpace(runes[i+2])
	return beforeOK && afterOK
}

func parseWebTokens(query string) []webToken {
	runes := []rune(query)
	var out []webToken
	for i := 0; i < len(runes); {
		for i < len(runes) && unicode.IsSpace(runes[i]) {
			i++
		}
		if i >= len(runes) {
			break
		}
		negated := false
		if runes[i] == '-' && i+1 < len(runes) && !unicode.IsSpace(runes[i+1]) {
			negated = true
			i++
		}
		phrase := i < len(runes) && runes[i] == '"'
		if phrase {
			i++
		}
		start := i
		if phrase {
			for i < len(runes) && runes[i] != '"' {
				i++
			}
		} else {
			for i < len(runes) && !unicode.IsSpace(runes[i]) {
				i++
			}
		}
		text := strings.TrimSpace(string(runes[start:i]))
		if phrase && i < len(runes) && runes[i] == '"' {
			i++
		}
		if text == "" {
			continue
		}
		out = append(out, webToken{text: text, phrase: phrase, negated: negated})
	}
	return out
}

func lexemes(s string) []string {
	var words []string
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		words = append(words, b.String())
		b.Reset()
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return words
}

func containsWord(words []string, word string) bool {
	for _, w := range words {
		if w == word {
			return true
		}
	}
	return false
}

func containsPhrase(words, phrase []string) bool {
	if len(phrase) == 0 || len(phrase) > len(words) {
		return false
	}
	for i := 0; i <= len(words)-len(phrase); i++ {
		matched := true
		for j := range phrase {
			if words[i+j] != phrase[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func positiveLexemes(query string) []string {
	var out []string
	for _, alt := range splitTopOR(query) {
		for _, tok := range parseWebTokens(alt) {
			if tok.negated {
				continue
			}
			out = append(out, lexemes(tok.text)...)
		}
	}
	return out
}

func snippetAround(text string, queries []string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	if len(lower) != len(text) {
		return trimRunes(text, snippetRunes)
	}
	at := -1
	for _, query := range queries {
		for _, lex := range positiveLexemes(query) {
			i := strings.Index(lower, lex)
			if i >= 0 && (at < 0 || i < at) {
				at = i
			}
		}
	}
	runes := []rune(text)
	if at < 0 {
		return trimRunes(text, snippetRunes)
	}
	runeAt := utf8.RuneCountInString(text[:at])
	start := runeAt - 40
	if start < 0 {
		start = 0
	}
	end := start + snippetRunes
	if end > len(runes) {
		end = len(runes)
	}
	s := string(runes[start:end])
	if start > 0 {
		s = "…" + s
	}
	if end < len(runes) {
		s += "…"
	}
	return s
}

func trimRunes(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n]) + "…"
}

func tagSnippet(tags []string, queries []string) string {
	var matched []string
	for _, tag := range tags {
		if textMatchesAny(tag, queries) {
			matched = append(matched, tag)
		}
	}
	if len(matched) == 0 {
		return strings.Join(tags, " ")
	}
	return strings.Join(matched, " ")
}

func textMatchesAny(text string, queries []string) bool {
	for _, query := range queries {
		if textMatchesQuery(text, query) {
			return true
		}
	}
	return false
}
