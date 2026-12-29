package analyzer

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/comments"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestSearchNoChannelAndEmptyQuery(t *testing.T) {
	ctx := context.Background()
	_, err := Search(ctx, nil, Request{})
	if !errors.Is(err, ErrNoChannel) {
		t.Fatalf("Search empty = %v, want ErrNoChannel", err)
	}
	_, _, err = SearchSQL(Request{})
	if !errors.Is(err, ErrNoChannel) {
		t.Fatalf("SearchSQL empty = %v, want ErrNoChannel", err)
	}

	req := Request{ChannelIDs: []pgtype.UUID{searchUUID(1)}}
	_, err = Search(ctx, nil, req)
	if !errors.Is(err, ErrEmptyQuery) {
		t.Fatalf("Search no text = %v, want ErrEmptyQuery", err)
	}
	_, _, err = SearchSQL(req)
	if !errors.Is(err, ErrEmptyQuery) {
		t.Fatalf("SearchSQL no text = %v, want ErrEmptyQuery", err)
	}

	req.Layers = []Layer{{Group: 0, Scope: scopeSpoken, Query: "redbar", Exclude: true}}
	_, err = Search(ctx, nil, req)
	if !errors.Is(err, ErrEmptyQuery) {
		t.Fatalf("Search exclude-only = %v, want ErrEmptyQuery", err)
	}
}

func TestSearchSQLSpoken(t *testing.T) {
	sql, args, err := SearchSQL(Request{
		ChannelIDs: []pgtype.UUID{searchUUID(1)},
		Layers:     []Layer{{Scope: scopeSpoken, Query: "redbar"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sql, StatementTimeoutSQL+";\n") {
		t.Fatalf("missing statement timeout prefix:\n%s", sql)
	}
	if !strings.Contains(sql, "analyzer_search(") {
		t.Fatalf("search must call analyzer_search\n%s", sql)
	}
	for _, ban := range []string{"video_comments", "video_transcripts", "v.description", "t.cues", "UNION"} {
		if strings.Contains(sql, ban) {
			t.Fatalf("Go search text contains %q\n%s", ban, sql)
		}
	}
	queries, _ := args[3].([]string)
	if len(args) != 9 || len(queries) != 1 || queries[0] != "redbar" {
		t.Fatalf("args = %#v", args)
	}
	body, err := os.ReadFile("../db/sql/migrations/00106_analyzer_search_lookup.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{
		"video_transcripts",
		"t.search @@ websearch_to_tsquery",
		"LIMIT 2001",
		"v.channel_row_id = ANY ($1)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("analyzer_search missing %q", want)
		}
	}
	chatAt := strings.Index(text, "WHEN 'chat'")
	spokenAt := strings.Index(text, "WHEN 'spoken'")
	if spokenAt < 0 || chatAt < 0 {
		t.Fatal("spoken or chat branch missing")
	}
	spoken := text[spokenAt:chatAt]
	if !strings.Contains(spoken, "LIMIT 1") || !strings.Contains(spoken, "COALESCE") {
		t.Fatal("spoken match must stay a correlated lookup")
	}
}

func TestSearchSQLChat(t *testing.T) {
	_, args, err := SearchSQL(Request{
		ChannelIDs: []pgtype.UUID{searchUUID(1)},
		Layers:     []Layer{{Scope: scopeChat, Query: "spam"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	scopes, _ := args[2].([]string)
	if len(scopes) != 1 || scopes[0] != scopeChat {
		t.Fatalf("scopes = %#v", scopes)
	}
	body, err := os.ReadFile("../db/sql/migrations/00106_analyzer_search_lookup.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, comments.LiveChatSource) || !strings.Contains(text, "video_comments") {
		t.Fatal("chat scope missing live chat source")
	}
	chat := text[strings.Index(text, "WHEN 'chat'"):]
	end := strings.Index(chat, "WHEN 'title'")
	if end < 0 {
		t.Fatal("chat branch missing")
	}
	chat = chat[:end]
	if strings.Contains(chat, "video_transcripts") {
		t.Fatal("chat scope uses transcripts")
	}
}

func TestSearchSQLTitleDoesNotUseDescription(t *testing.T) {
	body, err := os.ReadFile("../db/sql/migrations/00106_analyzer_search_lookup.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	title := text[strings.Index(text, "WHEN 'title'"):]
	end := strings.Index(title, "WHEN 'description'")
	if end < 0 {
		t.Fatal("title branch missing")
	}
	title = title[:end]
	if !strings.Contains(title, "v.title") {
		t.Fatal("title scope missing v.title")
	}
	if strings.Contains(title, "description") || strings.Contains(title, "videos.search") {
		t.Fatal("title scope matches description")
	}
}

func TestSearchSQLGroupsFiltersAndParams(t *testing.T) {
	from := time.Date(2020, 5, 6, 23, 30, 0, 0, time.FixedZone("west", -7*3600))
	to := time.Date(2020, 6, 7, 0, 0, 0, 0, time.UTC)
	_, args, err := SearchSQL(Request{
		ChannelIDs: []pgtype.UUID{searchUUID(7)},
		Layers: []Layer{
			{Group: 2, Scope: scopeTitle, Query: "later"},
			{Group: 0, Scope: scopeSpoken, Query: "first"},
			{Group: 0, Scope: scopeChat, Query: "spam", Exclude: true},
			{Group: 1, Scope: scopeChat, Query: "ignored", Exclude: true},
		},
		From:         &from,
		To:           &to,
		Formats:      []string{"", "livestream", " short "},
		Availability: []string{" public "},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 9 {
		t.Fatalf("args = %#v", args)
	}
	channels, ok := args[0].([]pgtype.UUID)
	if !ok || len(channels) != 1 || channels[0] != searchUUID(7) {
		t.Fatalf("channels = %#v", args[0])
	}
	queries, _ := args[3].([]string)
	// Exclude-only group 1 is dropped. Group 0 then group 2.
	if strings.Join(queries, ",") != "first,spam,later" {
		t.Fatalf("queries = %#v", queries)
	}
	excludes, _ := args[4].([]bool)
	if len(excludes) != 3 || excludes[0] || !excludes[1] || excludes[2] {
		t.Fatalf("excludes = %#v", excludes)
	}
	if args[5] != "2020-05-06" || args[6] != "2020-06-07" {
		t.Fatalf("dates = %#v %#v", args[5], args[6])
	}
	formats, _ := args[7].([]string)
	if len(formats) != 2 || formats[0] != "livestream" || formats[1] != "short" {
		t.Fatalf("formats = %#v", formats)
	}
	availability, _ := args[8].([]string)
	if len(availability) != 1 || availability[0] != "public" {
		t.Fatalf("availability = %#v", availability)
	}

	_, bare, err := SearchSQL(Request{
		ChannelIDs:   []pgtype.UUID{searchUUID(1)},
		Layers:       []Layer{{Scope: scopeTitle, Query: "hello"}},
		Formats:      []string{"", " "},
		Availability: []string{" "},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bare[7].([]string)) != 0 || len(bare[8].([]string)) != 0 || bare[5] != nil {
		t.Fatalf("empty filters were applied %#v", bare)
	}
}

func TestApplyCap(t *testing.T) {
	keep, partial := applyCap(2001)
	if keep != 2000 || !partial {
		t.Fatalf("2001 => keep %d partial %v", keep, partial)
	}
	keep, partial = applyCap(10)
	if keep != 10 || partial {
		t.Fatalf("10 => keep %d partial %v", keep, partial)
	}
	keep, partial = applyCap(2000)
	if keep != 2000 || partial {
		t.Fatalf("2000 => keep %d partial %v", keep, partial)
	}
	keep, partial = applyCap(0)
	if keep != 0 || partial {
		t.Fatalf("0 => keep %d partial %v", keep, partial)
	}
}

func TestPickCue(t *testing.T) {
	cues := []captions.Cue{
		{Start: 1.25, End: 2, Text: "welcome back"},
		{Start: 9.25, End: 11, Text: "the redbar night"},
		{Start: 30, End: 31, Text: "goodbye"},
	}
	got, ok := pickCue(cues, "redbar")
	if !ok {
		t.Fatal("expected a matching cue")
	}
	if got.Start != 9.25 {
		t.Fatalf("start = %v, want 9.25", got.Start)
	}
	if strings.Contains(strings.ToLower(got.Text), "welcome") || strings.Contains(strings.ToLower(got.Text), "goodbye") {
		t.Fatalf("picked non-matching cue %q", got.Text)
	}
	if _, ok := pickCue(cues, "notpresent"); ok {
		t.Fatal("non-matching query returned a cue")
	}
	if _, ok := pickCue(cues, "redbar -night"); ok {
		t.Fatal("negated token still matched")
	}
	got, ok = pickCue(cues, `"redbar night"`)
	if !ok || got.Start != 9.25 {
		t.Fatalf("phrase pick = %+v ok %v", got, ok)
	}
	got, ok = pickCue(cues, "welcome OR missing")
	if !ok || got.Start != 1.25 {
		t.Fatalf("OR pick = %+v ok %v", got, ok)
	}
}

func TestCueForQuestionFallsBackToContentWord(t *testing.T) {
	cues := []captions.Cue{
		{Start: 4, End: 5, Text: "welcome back"},
		{Start: 12.5, End: 14, Text: "point the camera at the door"},
	}
	if _, ok := pickCue(cues, "What do they say about the camera"); ok {
		t.Fatal("a full question must not match one caption line")
	}
	got, ok := cueForQuery(cues, "What do they say about the camera")
	if !ok || got.Start != 12.5 {
		t.Fatalf("question fallback = %+v ok %v", got, ok)
	}
	if _, ok := cueForQuery(cues, "red bar"); ok {
		t.Fatal("a short query must not fall back to a weaker word")
	}
}

func TestPickCuePrefersASentence(t *testing.T) {
	cues := []captions.Cue{
		{Start: 1, Text: "people"},
		{Start: 20, Text: "I was talking with so many people about all of the different things that have been going on in the world lately and I think we should keep going"},
		{Start: 40, Text: "a lot of people showed up outside"},
	}
	got, ok := pickCue(cues, "people")
	if !ok || got.Start != 40 {
		t.Fatalf("sentence = %+v ok %v", got, ok)
	}
	only := []captions.Cue{{Start: 3, Text: "people"}}
	got, ok = pickCue(only, "people")
	if !ok || got.Start != 3 {
		t.Fatalf("fragment fallback = %+v ok %v", got, ok)
	}
	window := cueWindow(cues, 0)
	if window != "people I was talking with so many people about all of the different things that have been going on in the world lately and I think we should keep going" {
		t.Fatalf("window %q", window)
	}
	rolled := []captions.Cue{
		{Text: "on camera under the influence of"},
		{Text: "on camera under the influence of drugs."},
		{Text: "drugs."},
	}
	if got := cueWindow(rolled, 1); got != "on camera under the influence of drugs." {
		t.Fatalf("rolled %q", got)
	}
}

func TestGroupsMatch(t *testing.T) {
	pos := func(group int, matched bool) layerHit {
		return layerHit{Group: group, Query: "q", Matched: matched}
	}
	excl := func(group int, matched bool) layerHit {
		return layerHit{Group: group, Query: "q", Exclude: true, Matched: matched}
	}
	if !groupsMatch([]layerHit{pos(0, true), excl(0, false)}) {
		t.Fatal("positive and absent exclude should match")
	}
	if groupsMatch([]layerHit{pos(0, true), excl(0, true)}) {
		t.Fatal("exclude hit should reject the group")
	}
	if groupsMatch([]layerHit{pos(0, true), pos(0, false)}) {
		t.Fatal("AND failed")
	}
	if !groupsMatch([]layerHit{pos(0, false), pos(1, true)}) {
		t.Fatal("OR should match")
	}
	if groupsMatch([]layerHit{excl(0, false)}) {
		t.Fatal("exclude-only group should not match")
	}
	if groupsMatch([]layerHit{{Group: 0, Query: "  ", Matched: true}}) {
		t.Fatal("blank query should be ignored")
	}
}

func TestParseLayers(t *testing.T) {
	got, err := ParseLayers(
		[]string{"1", "1", "2", ""},
		[]string{"Spoken", "chat", "title", ""},
		[]string{" redbar ", "nope", "hello", ""},
		[]string{"false", "1", "true", ""},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []Layer{
		{Group: 1, Scope: "spoken", Query: "redbar", Exclude: false},
		{Group: 1, Scope: "chat", Query: "nope", Exclude: true},
		{Group: 2, Scope: "title", Query: "hello", Exclude: true},
	}
	if len(got) != len(want) {
		t.Fatalf("layers = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("layer %d = %#v, want %#v", i, got[i], want[i])
		}
	}
	if _, err := ParseLayers([]string{"0"}, []string{"spoken", "chat"}, []string{"a"}, nil); err == nil {
		t.Fatal("expected mismatched lengths to fail")
	}
	if _, err := ParseLayers([]string{"nope"}, []string{"spoken"}, []string{"a"}, nil); err == nil {
		t.Fatal("expected bad group to fail")
	}
	if _, err := ParseLayers([]string{"0"}, []string{"nope"}, []string{"a"}, []string{"yes"}); err == nil {
		t.Fatal("expected unknown scope to fail")
	}
}

func TestSearchSpokenSnippetAndChart(t *testing.T) {
	channel := searchUUID(4)
	first := searchUUID(10)
	second := searchUUID(11)
	upload := time.Date(2024, 5, 2, 0, 0, 0, 0, time.UTC)
	cues := []byte(`[{"start":1.5,"end":2,"text":"welcome back"},{"start":9.25,"end":11,"text":"the redbar night"}]`)
	may := "2024-05"
	march := "2024-03"
	store := &searchStore{
		match: [][]any{
			matchRow(first, "Night", "video", "file", "https://example/a", scopeSpoken, upload),
			matchRow(second, "Other", "short", "file", "https://example/b", scopeTitle, upload),
		},
		cues: [][]any{{first, cues}},
		month: [][]any{
			{&march, "short", int64(1)},
			{&may, "video", int64(4)},
		},
	}
	res, err := Search(context.Background(), store, Request{
		ChannelIDs: []pgtype.UUID{channel},
		Layers:     []Layer{{Scope: scopeSpoken, Query: "redbar"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Partial || res.Matched != 2 || len(res.Hits) != 2 {
		t.Fatalf("result = %+v", res)
	}
	if res.Hits[0].Snippet != "welcome back the redbar night" || res.Hits[0].StartSec != 9.25 {
		t.Fatalf("spoken hit = %+v", res.Hits[0])
	}
	if res.Hits[1].Snippet != "Other" || res.Hits[1].StartSec != 0 {
		t.Fatalf("title hit = %+v", res.Hits[1])
	}
	if res.Hits[0].Upload != upload || res.Hits[0].Format != "video" || res.Hits[0].Media != "file" || res.Hits[0].Src != "https://example/a" {
		t.Fatalf("hit metadata = %+v", res.Hits[0])
	}
	if len(res.Months) != 2 || res.Months[0].Month != "2024-03" || res.Months[0].Format != "short" || res.Months[0].Videos != 1 {
		t.Fatalf("months = %+v", res.Months)
	}
	if res.Months[1].Month != "2024-05" || res.Months[1].Videos != 4 {
		t.Fatalf("months = %+v", res.Months)
	}
	if len(store.calls) < 4 {
		t.Fatalf("calls = %d", len(store.calls))
	}
	if store.calls[0].sql != StatementTimeoutSQL {
		t.Fatalf("first query = %q", store.calls[0].sql)
	}
	if strings.Contains(store.calls[1].sql, "SET LOCAL") || !strings.Contains(store.calls[1].sql, "analyzer_search(") {
		t.Fatalf("match query = %s", store.calls[1].sql)
	}
	if store.calls[2].sql != MonthCountSQL {
		t.Fatalf("month query = %s", store.calls[2].sql)
	}
	monthIDs, _ := store.calls[2].args[0].([]pgtype.UUID)
	if len(monthIDs) != 2 || monthIDs[0] != first || monthIDs[1] != second {
		t.Fatalf("month ids = %#v", store.calls[2].args[0])
	}
	monthChannels, _ := store.calls[2].args[1].([]pgtype.UUID)
	if len(monthChannels) != 1 || monthChannels[0] != channel {
		t.Fatalf("month channels = %#v", store.calls[2].args[1])
	}
	if !strings.Contains(store.calls[3].sql, "t.cues") {
		t.Fatalf("cue query = %s", store.calls[3].sql)
	}
	cueIDs, _ := store.calls[3].args[0].([]pgtype.UUID)
	if len(cueIDs) != 1 || cueIDs[0] != first {
		t.Fatalf("cue ids = %#v", store.calls[3].args[0])
	}
}

func TestSearchCapDropsProbeRow(t *testing.T) {
	rows := make([][]any, matchFetch)
	upload := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range rows {
		rows[i] = matchRow(searchUUID(i+1), "t", "video", "file", "src", scopeSpoken, upload)
	}
	store := &searchStore{match: rows}
	res, err := Search(context.Background(), store, Request{
		ChannelIDs: []pgtype.UUID{searchUUID(1)},
		Layers:     []Layer{{Scope: scopeSpoken, Query: "redbar"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Partial || res.Matched != matchKeep || len(res.Hits) != matchKeep {
		t.Fatalf("partial %v matched %d hits %d", res.Partial, res.Matched, len(res.Hits))
	}
	if res.Hits[0].VideoID != searchUUID(1) || res.Hits[len(res.Hits)-1].VideoID != searchUUID(matchKeep) {
		t.Fatal("cap did not keep the leading rows")
	}
	var monthIDs, cueIDs []pgtype.UUID
	for _, call := range store.calls {
		switch {
		case call.sql == MonthCountSQL:
			monthIDs, _ = call.args[0].([]pgtype.UUID)
		case strings.Contains(call.sql, "t.cues"):
			cueIDs, _ = call.args[0].([]pgtype.UUID)
		}
	}
	if len(monthIDs) != matchKeep || monthIDs[len(monthIDs)-1] != searchUUID(matchKeep) {
		t.Fatalf("month id count = %d", len(monthIDs))
	}
	if len(cueIDs) != snippetCount || cueIDs[0] != searchUUID(1) || cueIDs[len(cueIDs)-1] != searchUUID(snippetCount) {
		t.Fatalf("cue id count = %d", len(cueIDs))
	}
}

func TestSearchChatAndDescriptionSnippets(t *testing.T) {
	channel := searchUUID(3)
	chatID := searchUUID(20)
	descID := searchUUID(21)
	upload := time.Date(2023, 8, 1, 0, 0, 0, 0, time.UTC)
	store := &searchStore{
		match: [][]any{
			matchRow(chatID, "Live", "livestream", "file", "https://example/c", scopeChat, upload),
			matchRow(descID, "About", "video", "file", "https://example/d", scopeDescription, upload),
		},
		chat: [][]any{{chatID, "hello from chat", 12.5}},
		text: [][]any{{descID, "a long before redbar after the fold", []string{"redbar", "other"}}},
	}
	res, err := Search(context.Background(), store, Request{
		ChannelIDs: []pgtype.UUID{channel},
		Layers: []Layer{
			{Group: 0, Scope: scopeChat, Query: "hello"},
			{Group: 1, Scope: scopeDescription, Query: "redbar"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hits[0].Snippet != "hello from chat" || res.Hits[0].StartSec != 12.5 || res.Hits[0].Scope != scopeChat {
		t.Fatalf("chat hit = %+v", res.Hits[0])
	}
	if !strings.Contains(res.Hits[1].Snippet, "redbar") || res.Hits[1].StartSec != 0 {
		t.Fatalf("description hit = %+v", res.Hits[1])
	}
	var sawChat, sawCues bool
	for _, call := range store.calls {
		if strings.Contains(call.sql, "DISTINCT ON") {
			sawChat = true
			if !strings.Contains(call.sql, comments.LiveChatSource) || !strings.Contains(call.sql, "time_in_seconds") {
				t.Fatalf("chat snippet SQL = %s", call.sql)
			}
			if !strings.Contains(call.sql, "v.channel_row_id = ANY($2::uuid[])") {
				t.Fatalf("chat snippet missing channel\n%s", call.sql)
			}
			queries, _ := call.args[2].([]string)
			if len(queries) != 1 || queries[0] != "hello" {
				t.Fatalf("chat args = %#v", call.args)
			}
		}
		if strings.Contains(call.sql, "t.cues") {
			sawCues = true
		}
	}
	if !sawChat || sawCues {
		t.Fatalf("sawChat %v sawCues %v", sawChat, sawCues)
	}
}

func TestSearchTagsSnippet(t *testing.T) {
	id := searchUUID(30)
	store := &searchStore{
		match: [][]any{matchRow(id, "Tagged", "video", "file", "src", scopeTags, time.Unix(0, 0).UTC())},
		text:  [][]any{{id, "unused description", []string{"Alpha", "redbar", "Beta"}}},
	}
	res, err := Search(context.Background(), store, Request{
		ChannelIDs: []pgtype.UUID{searchUUID(1)},
		Layers:     []Layer{{Scope: scopeTags, Query: "redbar"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hits[0].Snippet != "redbar" {
		t.Fatalf("snippet = %q", res.Hits[0].Snippet)
	}
}

func TestSearchNoHitsSkipsFollowUps(t *testing.T) {
	store := &searchStore{}
	res, err := Search(context.Background(), store, Request{
		ChannelIDs: []pgtype.UUID{searchUUID(1)},
		Layers:     []Layer{{Scope: scopeTitle, Query: "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Partial || res.Matched != 0 || len(res.Hits) != 0 || len(res.Months) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if len(store.calls) != 2 {
		t.Fatalf("calls = %d, want timeout + match", len(store.calls))
	}
}

func TestSearchNilStore(t *testing.T) {
	_, err := Search(context.Background(), nil, Request{
		ChannelIDs: []pgtype.UUID{searchUUID(1)},
		Layers:     []Layer{{Scope: scopeTitle, Query: "hello"}},
	})
	if err == nil {
		t.Fatal("expected nil store error")
	}
}

func searchUUID(n int) pgtype.UUID {
	var id pgtype.UUID
	id.Valid = true
	id.Bytes[14] = byte(n >> 8)
	id.Bytes[15] = byte(n)
	return id
}

func matchRow(id pgtype.UUID, title, format, media, src, scope string, upload time.Time) []any {
	return []any{id, title, format, media, src, pgtype.Date{Time: upload, Valid: true}, scope}
}

type recorded struct {
	sql  string
	args []any
}

type searchStore struct {
	calls []recorded
	match [][]any
	month [][]any
	cues  [][]any
	chat  [][]any
	text  [][]any
}

func (f *searchStore) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.calls = append(f.calls, recorded{sql: sql, args: args})
	return &searchRows{rows: f.rowsFor(sql)}, nil
}

func (f *searchStore) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return errRow{err: errors.New("queryrow unused")}
}

func (f *searchStore) rowsFor(sql string) [][]any {
	switch {
	case strings.HasPrefix(strings.TrimSpace(sql), StatementTimeoutSQL):
		return nil
	case strings.Contains(sql, "to_char(upload_date"):
		return f.month
	case strings.Contains(sql, "t.cues"):
		return f.cues
	case strings.Contains(sql, "DISTINCT ON"):
		return f.chat
	case strings.Contains(sql, "v.description") && strings.Contains(sql, "v.tags") && !strings.Contains(sql, "websearch_to_tsquery"):
		return f.text
	default:
		return f.match
	}
}

type errRow struct{ err error }

func (e errRow) Scan(dest ...any) error { return e.err }

type searchRows struct {
	rows [][]any
	n    int
	cur  int
	err  error
}

func (f *searchRows) Close() {}

func (f *searchRows) Err() error { return f.err }

func (f *searchRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }

func (f *searchRows) FieldDescriptions() []pgconn.FieldDescription { return nil }

func (f *searchRows) Next() bool {
	if f.n >= len(f.rows) {
		return false
	}
	f.cur = f.n
	f.n++
	return true
}

func (f *searchRows) Scan(dest ...any) error {
	row := f.rows[f.cur]
	if len(dest) != len(row) {
		return errors.New("scan arity")
	}
	for i := range dest {
		if err := assign(dest[i], row[i]); err != nil {
			return err
		}
	}
	return nil
}

func (f *searchRows) Values() ([]any, error) { return nil, nil }

func (f *searchRows) RawValues() [][]byte { return nil }

func (f *searchRows) Conn() *pgx.Conn { return nil }

func assign(dest, src any) error {
	dv := reflect.ValueOf(dest)
	if dv.Kind() != reflect.Ptr || dv.IsNil() {
		return errors.New("scan dest")
	}
	elem := dv.Elem()
	if src == nil {
		elem.Set(reflect.Zero(elem.Type()))
		return nil
	}
	sv := reflect.ValueOf(src)
	if !sv.Type().AssignableTo(elem.Type()) {
		return errors.New("scan type")
	}
	elem.Set(sv)
	return nil
}
