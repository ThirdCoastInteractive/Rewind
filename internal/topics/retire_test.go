package topics

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestRetirePredicate(t *testing.T) {
	sql := retireUnderThresholdSQL()
	lower := strings.ToLower(sql)
	if strings.Contains(lower, "delete ") || strings.Contains(lower, "delete\t") {
		t.Fatal("retire must not delete rows, revisions, or moments")
	}
	for _, kind := range []string{"user", "human", "agent", "person"} {
		if !strings.Contains(sql, "'"+kind+"'") {
			t.Fatalf("hand-written kind %s missing from predicate", kind)
		}
	}
	for _, retireable := range []string{"system", "resolver", "wiki", "stub"} {
		if strings.Contains(handWrittenKindList(), "'"+retireable+"'") {
			t.Fatalf("predicate treats %s as hand-written", retireable)
		}
	}
	for _, want := range []string{
		"p.tree = 'topic'",
		"p.status = 'stub'",
		"SET status = 'archived'",
		"split_part(btrim(coalesce(p.updated_by, '')), ':', 1)",
		"r.actor_kind",
		"t.origin",
		"wiki_revisions",
		"topic_tags",
		"NOT EXISTS (",
		"g.moment_count < $2",
		"g.channel_count < $3",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("predicate missing %q\n%s", want, sql)
		}
	}
	for _, tree := range []string{"'creator'", "'channel'", "'clipping'"} {
		if strings.Contains(sql, tree) {
			t.Fatalf("predicate names %s; only topic pages may be archived", tree)
		}
	}
	if strings.Contains(sql, "moment_count < 8") || strings.Contains(sql, "channel_count < 2") {
		t.Fatal("threshold must come from the store, which defaults to 8 moments and 2 channels")
	}
	list := handWrittenKindList()
	if strings.Count(sql, "NOT IN ("+list+")") != 1 {
		t.Fatal("updated_by must exclude hand-written kinds once")
	}
	rest := strings.ReplaceAll(sql, "NOT IN ("+list+")", "")
	if strings.Count(rest, "IN ("+list+")") != 2 {
		t.Fatal("actor_kind and topics.origin must keep hand-written kinds")
	}
}

func TestTombstoneRetiredShape(t *testing.T) {
	if underThresholdReason != "under_threshold" {
		t.Fatalf("reason = %q", underThresholdReason)
	}
	slugs := mustNamedQuery(t, "TombstoneRetiredSlugs")
	aliases := mustNamedQuery(t, "TombstoneRetiredAliases")
	for _, sql := range []string{slugs, aliases} {
		lower := strings.ToLower(sql)
		if strings.Contains(lower, "delete ") {
			t.Fatal("tombstone must not delete")
		}
		if !strings.Contains(sql, "INSERT INTO topic_tombstones (tenant_id, key, slug, reason)") {
			t.Fatalf("tombstone insert shape:\n%s", sql)
		}
		if !strings.Contains(sql, "ON CONFLICT (tenant_id, key) DO NOTHING") {
			t.Fatalf("tombstone must be idempotent:\n%s", sql)
		}
		if !strings.Contains(sql, "$3") {
			t.Fatal("reason must be bound, not hard-coded into the insert")
		}
	}
	if !strings.Contains(slugs, "unnest($2::text[])") {
		t.Fatal("slug tombstone must key the retired slug")
	}
	if !strings.Contains(aliases, "a.alias_norm") || !strings.Contains(aliases, "a.topic_slug") {
		t.Fatal("alias tombstone must record alias_norm -> topic_slug")
	}
}

func mustNamedQuery(t *testing.T, name string) string {
	t.Helper()
	sql, err := db.NamedQuery(name)
	if err != nil {
		t.Fatal(err)
	}
	return sql
}

func TestRefreshAllTagsKeepsCountingTombstonedSlugs(t *testing.T) {
	for _, oneSlug := range []bool{false, true} {
		sql := tagUpsertSQL(oneSlug)
		if strings.Contains(sql, "topic_tombstones") || strings.Contains(sql, "wiki_pages") {
			t.Fatalf("refreshAllTags must keep counting a tombstoned slug:\n%s", sql)
		}
		if !strings.Contains(sql, "context_window_topics") || !strings.Contains(sql, "moment_count") {
			t.Fatal("refreshAllTags must recount moments")
		}
		for _, col := range []string{"title", "moment_count", "channel_count", "last_moment_at"} {
			guard := "topic_tags." + col + " IS DISTINCT FROM EXCLUDED." + col
			if !strings.Contains(sql, guard) {
				t.Fatalf("refresh must skip unchanged %s rows:\n%s", col, sql)
			}
		}
	}
}
