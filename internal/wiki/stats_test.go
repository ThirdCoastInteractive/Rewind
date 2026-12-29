package wiki

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestRefreshTopicStatsSQLCoversZeroWindows(t *testing.T) {
	sql := mustNamedQuery(t, "RefreshTopicStats")
	for _, cte := range []string{"base AS", "agg AS", "tops AS", "samples AS", "asked AS"} {
		if !strings.Contains(sql, cte) {
			t.Fatalf("missing %s", cte)
		}
	}
	for _, frag := range []string{
		"count(*)::int AS window_count",
		"count(DISTINCT uploader) FILTER (WHERE uploader <> '')::int AS channel_count",
		"count(DISTINCT video_id)::int AS episode_count",
		"round(coalesce(sum(GREATEST(end_ts - start_ts, 0)), 0))::int AS runtime_seconds",
		"count(*) FILTER (WHERE kept OR match_score >= 0.6)::int AS confident_count",
		"count(*) FILTER (WHERE NOT kept AND match_score < 0.6 AND suggested_topic <> '')::int AS weak_count",
		"max(upload_date::timestamptz) AS last_moment_at",
		"NOT cw.stale AND cw.kind = 'window'",
		"WHERE ord <= 3",
		"ORDER BY tenant_id, topic_slug, count(*) DESC, uploader",
		"FROM asked u",
		"LEFT JOIN agg a",
		"window_count = coalesce(a.window_count, 0)",
		"channel_count = coalesce(a.channel_count, 0)",
		"episode_count = coalesce(a.episode_count, 0)",
		"runtime_seconds = coalesce(a.runtime_seconds, 0)",
		"confident_count = coalesce(a.confident_count, 0)",
		"weak_count = coalesce(a.weak_count, 0)",
		"last_moment_at = a.last_moment_at",
		"top_channel = coalesce(t.top_channel, '')",
		"top_channel_count = coalesce(t.top_channel_count, 0)",
		"sample_titles = coalesce(s.sample_titles, '')",
		"p.tree = 'topic'",
	} {
		if !strings.Contains(sql, frag) {
			t.Fatalf("missing %s", frag)
		}
	}
	if strings.Contains(sql, "status") {
		t.Fatal("refresh must not change status")
	}
	if strings.Contains(sql, "FROM agg a") {
		t.Fatal("driving the update from agg skips a slug with zero windows")
	}
}

func TestRefreshSlugsDropsBlanksAndDupes(t *testing.T) {
	got := refreshSlugs([]string{"Ella Langley", "ella-langley", " ", "!!!"})
	if len(got) != 1 || got[0] != "ella-langley" {
		t.Fatalf("%v", got)
	}
}

func TestRefreshTopicStatsSkipsEmptyAndRejectsNilTx(t *testing.T) {
	s := New(nil)
	ctx := context.Background()
	if err := s.RefreshTopicStats(ctx, nil, pgtype.UUID{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshTopicStats(ctx, nil, pgtype.UUID{}, []string{" ", "!!!"}); err != nil {
		t.Fatal(err)
	}
	err := s.RefreshTopicStats(ctx, nil, pgtype.UUID{}, []string{"ella-langley"})
	if err == nil || !strings.Contains(err.Error(), "transaction") {
		t.Fatalf("%v", err)
	}
}

func TestMomentMatchPredicate(t *testing.T) {
	countSQL := mustNamedQuery(t, "CountBoundMoments")
	keepSQL := mustNamedQuery(t, "KeepMoments")
	moveSQL := mustNamedQuery(t, "MoveMoments")
	if !strings.Contains(countSQL, boundMomentsWhere) {
		t.Fatal(countSQL)
	}
	if !strings.Contains(keepSQL, boundMomentsWhere) {
		t.Fatal(keepSQL)
	}
	if !strings.Contains(moveSQL, "tenant_id = $1 AND topic_slug = $2 AND window_id = ANY($5::uuid[])") {
		t.Fatal(moveSQL)
	}
	lower := strings.ToLower(countSQL)
	if strings.Contains(lower, "insert") || strings.Contains(lower, "update") || strings.Contains(lower, "delete") {
		t.Fatal(countSQL)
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
