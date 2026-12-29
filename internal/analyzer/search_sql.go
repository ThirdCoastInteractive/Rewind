package analyzer

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/comments"
)

// MonthCountSQL counts videos per calendar month and format for the capped ids.
//
//	$1 uuid[]  match ids (already channel-filtered and capped)
//	$2 uuid[]  channel ids, same predicate as every other statement
const MonthCountSQL = `SELECT to_char(upload_date,'YYYY-MM'), format, count(*) FROM videos v WHERE v.id = ANY($1::uuid[]) AND v.channel_row_id = ANY($2::uuid[]) GROUP BY 1, 2`

const cueSQL = `SELECT t.video_id, t.cues
FROM video_transcripts t
JOIN videos v ON v.id = t.video_id
WHERE t.video_id = ANY($1::uuid[])
  AND v.channel_row_id = ANY($2::uuid[])
ORDER BY t.video_id, CASE WHEN t.lang::text = 'en' THEN 0 ELSE 1 END, t.lang::text`

const textSQL = `SELECT v.id, v.description, v.tags
FROM videos v
WHERE v.id = ANY($1::uuid[])
  AND v.channel_row_id = ANY($2::uuid[])`

// analyzerSearchSQL calls analyzer_search. The match predicates live in
// migration 00104. This text does not grow with the number of layers.
const analyzerSearchSQL = `SELECT id, title, format, media, src, upload_date, scope FROM analyzer_search($1::uuid[], $2::int[], $3::text[], $4::text[], $5::bool[], $6::date, $7::date, $8::text[], $9::text[])`

// SearchSQL packs a request for analyzer_search.
//
// The returned text is StatementTimeoutSQL, a semicolon, a newline, then
// analyzerSearchSQL. Search runs those as two queries on one connection.
//
//	$1 uuid[]   channel ids
//	$2 int[]    group per layer, groups ascending, request order inside a group
//	$3 text[]   scopes
//	$4 text[]   queries
//	$5 bool[]   exclude flags
//	$6 date     from, or NULL
//	$7 date     to, or NULL
//	$8 text[]   formats, empty means all
//	$9 text[]   availability, empty means all
//
// Exclude-only groups are omitted. Blank queries are omitted.
func SearchSQL(req Request) (countSQL string, args []any, err error) {
	packed, err := packSearch(req)
	if err != nil {
		return "", nil, err
	}
	return StatementTimeoutSQL + ";\n" + analyzerSearchSQL, packed, nil
}

func packSearch(req Request) ([]any, error) {
	if len(req.ChannelIDs) == 0 {
		return nil, ErrNoChannel
	}
	layers, err := normalizeLayers(req.Layers)
	if err != nil {
		return nil, err
	}
	groups := groupLayers(layers)
	if len(groups) == 0 {
		return nil, ErrEmptyQuery
	}
	groupIDs := make([]int32, 0, len(layers))
	scopes := make([]string, 0, len(layers))
	queries := make([]string, 0, len(layers))
	excludes := make([]bool, 0, len(layers))
	for _, group := range groups {
		for _, layer := range group {
			groupIDs = append(groupIDs, int32(layer.Group))
			scopes = append(scopes, layer.Scope)
			queries = append(queries, layer.Query)
			excludes = append(excludes, layer.Exclude)
		}
	}
	var from, to any
	if req.From != nil {
		from = dateArg(*req.From)
	}
	if req.To != nil {
		to = dateArg(*req.To)
	}
	return []any{
		req.ChannelIDs,
		groupIDs,
		scopes,
		queries,
		excludes,
		from,
		to,
		cleanStrings(req.Formats),
		cleanStrings(req.Availability),
	}, nil
}

func splitTimeout(sql string) (timeout, query string) {
	prefix := StatementTimeoutSQL + ";\n"
	if strings.HasPrefix(sql, prefix) {
		return StatementTimeoutSQL, sql[len(prefix):]
	}
	return StatementTimeoutSQL, sql
}

// chatSnippetSQL loads one live-chat line per video. Queries are one text[].
const chatSnippetSQL = `SELECT DISTINCT ON (c.video_id) c.video_id, COALESCE(c.text, ''),
CASE
  WHEN jsonb_typeof(c.raw->'time_in_seconds') = 'number'
    OR (c.raw->>'time_in_seconds') ~ '^[0-9]+(\.[0-9]+)?$'
  THEN (c.raw->>'time_in_seconds')::double precision
  ELSE 0
END
FROM video_comments c
JOIN videos v ON v.id = c.video_id
WHERE c.video_id = ANY($1::uuid[])
  AND v.channel_row_id = ANY($2::uuid[])
  AND c.source IN (` + comments.LiveChatSourceIn + `)
  AND EXISTS (
    SELECT 1 FROM unnest($3::text[]) AS q(query)
    WHERE c.search @@ websearch_to_tsquery('simple', q.query)
  )
ORDER BY c.video_id,
  CASE
    WHEN jsonb_typeof(c.raw->'time_in_seconds') = 'number'
      OR (c.raw->>'time_in_seconds') ~ '^[0-9]+(\.[0-9]+)?$'
    THEN (c.raw->>'time_in_seconds')::double precision
    ELSE 1e18
  END,
  c.published_at ASC NULLS LAST,
  c.id`

func normalizeLayers(in []Layer) ([]Layer, error) {
	out := make([]Layer, 0, len(in))
	for _, layer := range in {
		layer.Query = strings.TrimSpace(layer.Query)
		layer.Scope = strings.ToLower(strings.TrimSpace(layer.Scope))
		if layer.Query == "" {
			continue
		}
		if !validScope(layer.Scope) {
			return nil, fmt.Errorf("unknown analyzer scope %q", layer.Scope)
		}
		out = append(out, layer)
	}
	if !hasPositive(out) {
		return nil, ErrEmptyQuery
	}
	return out, nil
}

func hasPositive(layers []Layer) bool {
	for _, layer := range layers {
		if !layer.Exclude && strings.TrimSpace(layer.Query) != "" {
			return true
		}
	}
	return false
}

func groupLayers(layers []Layer) [][]Layer {
	order := make([]int, 0)
	seen := map[int]bool{}
	bucket := map[int][]Layer{}
	for _, layer := range layers {
		if !seen[layer.Group] {
			seen[layer.Group] = true
			order = append(order, layer.Group)
		}
		bucket[layer.Group] = append(bucket[layer.Group], layer)
	}
	sort.Ints(order)
	groups := make([][]Layer, 0, len(order))
	for _, id := range order {
		rows := bucket[id]
		positive := false
		for _, layer := range rows {
			if !layer.Exclude {
				positive = true
				break
			}
		}
		if !positive {
			continue
		}
		groups = append(groups, rows)
	}
	return groups
}

func cleanStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = append(out, s)
	}
	return out
}

func dateArg(t time.Time) string {
	year, month, day := t.Date()
	return fmt.Sprintf("%04d-%02d-%02d", year, int(month), day)
}
