package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

func TestResolveWikiQuery(t *testing.T) {
	got, err := resolveWikiQuery(" censor ", "")
	if err != nil || got != "censor" {
		t.Fatalf("query: %q %v", got, err)
	}
	got, err = resolveWikiQuery("", " censor ")
	if err != nil || got != "censor" {
		t.Fatalf("q: %q %v", got, err)
	}
	got, err = resolveWikiQuery(" censor ", "censor")
	if err != nil || got != "censor" {
		t.Fatalf("equal: %q %v", got, err)
	}
	got, err = resolveWikiQuery("censor", "  ")
	if err != nil || got != "censor" {
		t.Fatalf("blank alias: %q %v", got, err)
	}
	if got, err = resolveWikiQuery("  ", " "); err != nil || got != "" {
		t.Fatalf("unset: %q %v", got, err)
	}
	if _, err = resolveWikiQuery("censor", "other"); err == nil || err.Error() != "query and q differ" {
		t.Fatalf("differ: %v", err)
	}
	if _, err = resolveWikiQuery("Censor", "censor"); err == nil || err.Error() != "query and q differ" {
		t.Fatalf("case: %v", err)
	}
}

func TestWikiQueryAlias(t *testing.T) {
	prevStore := wikiStore
	prevList := listWikiPages
	t.Cleanup(func() {
		wikiStore = prevStore
		listWikiPages = prevList
	})

	search := &recordingWikiStore{}
	var listed []string
	listWikiPages = func(_ context.Context, _ *db.DatabaseConnection, f wiki.ListFilter) (wiki.ListResult, error) {
		listed = append(listed, f.Q)
		return wiki.ListResult{Pages: []wiki.Page{{Slug: "censor", Title: "Censor"}}, Total: 1}, nil
	}

	srv := newServer(nil)
	SetWikiStore(search)
	cs := connectClient(t, srv)
	tools := map[string]*mcpsdk.Tool{}
	for _, tool := range listAllTools(t, cs) {
		tools[tool.Name] = tool
	}
	for _, name := range []string{"wiki_search", "wiki_list"} {
		tool := tools[name]
		if tool == nil {
			t.Fatalf("missing %s", name)
		}
		if !strings.Contains(tool.Description, "query") || !strings.Contains(tool.Description, "q is an alias") {
			t.Fatalf("%s description: %q", name, tool.Description)
		}
		schema := decodeSchema(t, tool)
		props := schemaProps(t, schema)
		queryProp, _ := props["query"].(map[string]any)
		qProp, _ := props["q"].(map[string]any)
		if queryProp == nil || qProp == nil {
			t.Fatalf("%s properties: %#v", name, props)
		}
		queryDesc, _ := queryProp["description"].(string)
		qDesc, _ := qProp["description"].(string)
		if !strings.Contains(queryDesc, "q is an alias") || qDesc != "Alias for query." {
			t.Fatalf("%s query=%q q=%q", name, queryDesc, qDesc)
		}
		required := requiredSet(schema)
		if required["query"] || required["q"] {
			t.Fatalf("%s required %#v", name, required)
		}
	}

	ctx := context.Background()
	for _, args := range []map[string]any{{"query": "censor"}, {"q": "censor"}, {"query": " censor ", "q": "censor"}} {
		before := len(search.queries)
		text, isErr := callWikiTool(t, cs, "wiki_search", args)
		if isErr || !strings.Contains(text, `"slug": "censor"`) {
			t.Fatalf("args %v err=%v text=%s", args, isErr, text)
		}
		if len(search.queries) != before+1 || search.queries[len(search.queries)-1] != "censor" {
			t.Fatalf("args %v queries=%v", args, search.queries)
		}
	}
	if text, isErr := callWikiTool(t, cs, "wiki_search", map[string]any{"query": "censor", "q": "other"}); !isErr || !strings.Contains(text, "query and q differ") || len(search.queries) != 3 {
		t.Fatalf("conflict err=%v text=%s queries=%v", isErr, text, search.queries)
	}
	if text, isErr := callWikiTool(t, cs, "wiki_search", map[string]any{"query": "  "}); !isErr || !strings.Contains(text, "query is required") || len(search.queries) != 3 {
		t.Fatalf("empty err=%v text=%s queries=%v", isErr, text, search.queries)
	}

	for _, raw := range []string{`{"query":"censor"}`, `{"q":"censor"}`, `{"query":" censor ","q":"censor"}`} {
		var args wikiListArgs
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatal(err)
		}
		before := len(listed)
		res, _, err := wikiListMCP(&db.DatabaseConnection{})(ctx, nil, &args)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		body := wikiToolJSON(t, res)
		pages, _ := body["pages"].([]any)
		if len(pages) != 1 || len(listed) != before+1 || listed[len(listed)-1] != "censor" {
			t.Fatalf("%s pages=%v listed=%v", raw, pages, listed)
		}
	}
	if _, _, err := wikiListMCP(nil)(ctx, nil, &wikiListArgs{Query: "censor", Q: "other"}); err == nil || err.Error() != "query and q differ" || len(listed) != 3 {
		t.Fatalf("list conflict: %v listed=%v", err, listed)
	}
	res, _, err := wikiListMCP(&db.DatabaseConnection{})(ctx, nil, &wikiListArgs{})
	if err != nil || len(listed) != 4 || listed[3] != "" {
		t.Fatalf("empty list err=%v listed=%v", err, listed)
	}
	if wikiToolJSON(t, res)["total"] != 1.0 {
		t.Fatal("empty filter skipped the list path")
	}
}

type recordingWikiStore struct {
	archiveWikiStore
	queries []string
}

func (s *recordingWikiStore) Search(_ context.Context, q, tree string, creatorID pgtype.UUID) ([]WikiSearchHit, error) {
	if tree != "" || creatorID.Valid {
		return nil, fmt.Errorf("unexpected wiki search filter")
	}
	s.queries = append(s.queries, q)
	return []WikiSearchHit{{WikiPage: WikiPage{Tree: "topic", Slug: "censor", Title: "Censor"}}}, nil
}

func callWikiTool(t *testing.T, cs *mcpsdk.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	if res != nil {
		for _, content := range res.Content {
			if text, ok := content.(*mcpsdk.TextContent); ok {
				b.WriteString(text.Text)
			}
		}
	}
	return b.String(), res != nil && res.IsError
}
