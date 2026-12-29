package wiki

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestListWhereKeepsQueryTextOutOfTheSQL(t *testing.T) {
	tenant := pgtype.UUID{Valid: true}
	where, args := listWhere(tenant, ListFilter{
		Tree:   TreeTopic,
		Prefix: "kino_casino",
		Depth:  1,
		Q:      "ella",
		Author: "user:abc",
	}, false)
	if strings.Contains(where, "ella") || strings.Contains(where, "abc") || strings.Contains(where, "kino") {
		t.Fatalf("filter values leaked into SQL: %s", where)
	}
	if len(args) != 7 {
		t.Fatalf("args = %d (%v), where = %s", len(args), args, where)
	}
	// tenant, tree, exact prefix, like child, like grandchild, title query, author
	if args[2] != "kino_casino" || args[3] != `kino\_casino/%` || args[4] != `kino\_casino/%/%` {
		t.Fatalf("prefix args = %#v", args)
	}
	if args[5] != "ella" || args[6] != "user:abc" {
		t.Fatalf("query args = %#v", args)
	}
	if !strings.Contains(where, "slug = $3") || !strings.Contains(where, "LIKE $4") || !strings.Contains(where, "NOT LIKE $5") {
		t.Fatalf("depth-1 placeholders = %s", where)
	}
}

func TestListPageCursor(t *testing.T) {
	next, more := listPageCursor(0, 0, 0)
	if more || next != 0 {
		t.Fatalf("empty vault: next=%d more=%v", next, more)
	}
	next, more = listPageCursor(0, 200, 200)
	if more || next != 0 {
		t.Fatalf("exact page: next=%d more=%v", next, more)
	}
	next, more = listPageCursor(200, 50, 250)
	if more || next != 0 {
		t.Fatalf("finished: next=%d more=%v", next, more)
	}
	next, more = listPageCursor(0, 200, 201)
	if !more || next != 200 {
		t.Fatalf("another row: next=%d more=%v", next, more)
	}
	next, more = listPageCursor(0, 0, 3)
	if !more || next != 0 {
		t.Fatalf("rows exist and this page is empty: next=%d more=%v", next, more)
	}
}

func TestShortAuthor(t *testing.T) {
	if got := ShortAuthor("system:import"); got != "system" {
		t.Fatalf("system: %q", got)
	}
	if got := ShortAuthor("agent:agent:h:grok-bot"); got != "grok-bot" {
		t.Fatalf("agent: %q", got)
	}
	if got := ShortAuthor(""); got != "system" {
		t.Fatalf("empty: %q", got)
	}
}
