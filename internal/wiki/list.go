package wiki

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// ListFilter is the wiki_list query. Empty Status excludes archived pages.
type ListFilter struct {
	Tree          string
	Prefix        string
	Depth         int
	Q             string
	Status        []string
	Author        string
	MinWindows    int
	MinChannels   int
	CreatorID     pgtype.UUID
	ChannelID     pgtype.UUID
	Sort          string
	Cursor        int
	Limit         int
	IncludeHidden bool
	WeakOnly      bool
}

// ListBucket is one jump-bar group for the active sort.
type ListBucket struct {
	Key   string
	Label string
	Count int
}

// ListResult is one page of wiki_list plus the counts the index needs.
type ListResult struct {
	Pages          []Page
	Total          int
	CountsByStatus map[string]int
	MaxWindows     int
	Buckets        []ListBucket
	// NextCursor is the next offset when HasMore is true, and 0 when the page
	// is finished. 0 is also the first-page offset, so callers must read HasMore.
	NextCursor int
	// HasMore is true only when a row exists past this page.
	HasMore bool
}

// List returns vault pages for the topic index, sibling trees, and the API.
func (s *Store) List(ctx context.Context, f ListFilter) (ListResult, error) {
	var out ListResult
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return out, err
	}
	if f.Limit <= 0 {
		f.Limit = 200
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	if f.Cursor < 0 {
		f.Cursor = 0
	}
	where, args := listWhere(tenant, f, false)
	countWhere, countArgs := listWhere(tenant, f, true)

	rows, err := s.db.Query(ctx, `
		SELECT slug, title, tree, status, hidden, window_count, channel_count, episode_count,
		       top_channel, top_channel_count, last_moment_at, updated_at, updated_by, revision,
		       sample_titles, weak_count, confident_count, runtime_seconds,
		       nights, stitch_links, timestamp_count, wiki_link_count
		FROM wiki_pages
		WHERE `+where+`
		ORDER BY `+listOrder(f.Sort)+`
		LIMIT $`+fmt.Sprint(len(args)+1)+` OFFSET $`+fmt.Sprint(len(args)+2),
		append(args, f.Limit, f.Cursor)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			p         Page
			last, upd pgtype.Timestamptz
			samples   string
			windows   int32
			channels  int32
			episodes  int32
			topN      int32
			rev       int32
			weak      int32
			confident int32
			runtime   int32
			nights    int32
			stitches  int32
			stamps    int32
			links     int32
		)
		if err := rows.Scan(
			&p.Slug, &p.Title, &p.Tree, &p.Status, &p.Hidden,
			&windows, &channels, &episodes, &p.TopChannel, &topN,
			&last, &upd, &p.UpdatedBy, &rev, &samples,
			&weak, &confident, &runtime, &nights, &stitches, &stamps, &links,
		); err != nil {
			return out, err
		}
		p.WindowCount = int(windows)
		p.ChannelCount = int(channels)
		p.EpisodeCount = int(episodes)
		p.TopChannelCount = int(topN)
		p.Revision = rev
		p.WeakCount = int(weak)
		p.ConfidentCount = int(confident)
		p.RuntimeSeconds = int(runtime)
		p.Nights = int(nights)
		p.StitchLinks = int(stitches)
		p.TimestampCount = int(stamps)
		p.WikiLinkCount = int(links)
		if last.Valid {
			p.LastMomentAt = last.Time
		}
		if upd.Valid {
			p.UpdatedAt = upd.Time
		}
		if samples != "" {
			p.SampleTitles = strings.Split(samples, "\n")
		}
		out.Pages = append(out.Pages, p)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM wiki_pages WHERE `+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	out.NextCursor, out.HasMore = listPageCursor(f.Cursor, len(out.Pages), out.Total)
	statusRows, err := s.db.Query(ctx, `SELECT status, count(*) FROM wiki_pages WHERE `+countWhere+` GROUP BY status`, countArgs...)
	if err != nil {
		return out, err
	}
	defer statusRows.Close()
	out.CountsByStatus = map[string]int{}
	for statusRows.Next() {
		var status string
		var n int
		if err := statusRows.Scan(&status, &n); err != nil {
			return out, err
		}
		out.CountsByStatus[status] = n
	}
	if err := s.db.QueryRow(ctx, `SELECT coalesce(max(window_count), 0) FROM wiki_pages WHERE `+where, args...).Scan(&out.MaxWindows); err != nil {
		return out, err
	}
	out.Buckets, err = s.listBuckets(ctx, f.Sort, where, args)
	return out, err
}

func (s *Store) listBuckets(ctx context.Context, sort, where string, args []any) ([]ListBucket, error) {
	switch canonicalSort(sort) {
	case "title":
		// # is a real column in the subquery. Postgres will not resolve a
		// SELECT alias inside an ORDER BY expression.
		rows, err := s.db.Query(ctx, `
			SELECT letter, count(*)
			FROM (
				SELECT CASE
				         WHEN title ~ '^[0-9]' OR title !~ '^[A-Za-z]' THEN '#'
				         ELSE upper(left(title, 1))
				       END AS letter
				FROM wiki_pages
				WHERE `+where+`
			) letters
			GROUP BY letter
			ORDER BY (letter = '#') ASC, letter ASC`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var buckets []ListBucket
		for rows.Next() {
			var b ListBucket
			if err := rows.Scan(&b.Key, &b.Count); err != nil {
				return nil, err
			}
			b.Label = b.Key
			buckets = append(buckets, b)
		}
		return buckets, rows.Err()
	case "recent":
		var n int
		if err := s.db.QueryRow(ctx, `SELECT count(*) FROM wiki_pages WHERE `+where, args...).Scan(&n); err != nil {
			return nil, err
		}
		return []ListBucket{{Key: "recent", Label: "Updated recently", Count: n}}, nil
	default:
		var b50, b15, b5, b1, b0 int
		err := s.db.QueryRow(ctx, `
			SELECT
				count(*) FILTER (WHERE window_count >= 50),
				count(*) FILTER (WHERE window_count BETWEEN 15 AND 49),
				count(*) FILTER (WHERE window_count BETWEEN 5 AND 14),
				count(*) FILTER (WHERE window_count BETWEEN 1 AND 4),
				count(*) FILTER (WHERE window_count <= 0)
			FROM wiki_pages WHERE `+where, args...).Scan(&b50, &b15, &b5, &b1, &b0)
		if err != nil {
			return nil, err
		}
		return []ListBucket{
			{Key: "50+", Label: "50+ moments", Count: b50},
			{Key: "15–49", Label: "15–49", Count: b15},
			{Key: "5–14", Label: "5–14", Count: b5},
			{Key: "1–4", Label: "1–4", Count: b1},
			{Key: "0", Label: "0", Count: b0},
		}, nil
	}
}

// listPageCursor is the offset of the next page. hasMore is true only when a
// row exists past this page. A finished page returns 0, the same offset as the
// first page, so callers must read hasMore.
func listPageCursor(cursor, n, total int) (next int, hasMore bool) {
	if cursor < 0 {
		cursor = 0
	}
	if n < 0 {
		n = 0
	}
	if total < 0 {
		total = 0
	}
	if cursor+n < total {
		return cursor + n, true
	}
	return 0, false
}

func canonicalSort(sort string) string {
	switch sort {
	case "recent", "last_moment_desc":
		return "recent"
	case "title", "title_az", "az", "a":
		return "title"
	case "updated", "updated_desc":
		return "updated"
	default:
		return "windows"
	}
}

func listOrder(sort string) string {
	switch canonicalSort(sort) {
	case "recent":
		return "last_moment_at DESC NULLS LAST, slug ASC"
	case "title":
		return "(title ~ '^[0-9]') ASC, lower(title) ASC, slug ASC"
	case "updated":
		return "updated_at DESC, slug ASC"
	default:
		return "window_count DESC, channel_count DESC, slug ASC"
	}
}

// listWhere builds a parameterized predicate. skipStatus keeps every status so
// the index can say how many stubs are hidden.
func listWhere(tenant pgtype.UUID, f ListFilter, skipStatus bool) (string, []any) {
	args := []any{tenant}
	parts := []string{"tenant_id = $1"}
	add := func(cond string, val any) {
		args = append(args, val)
		parts = append(parts, fmt.Sprintf(cond, len(args)))
	}
	if f.Tree != "" {
		add("tree = $%d", f.Tree)
	}
	if f.Prefix != "" {
		prefix := escapeLike(f.Prefix)
		if f.Depth == 1 {
			args = append(args, f.Prefix, prefix+"/%", prefix+"/%/%")
			n := len(args)
			parts = append(parts, fmt.Sprintf("(slug = $%d OR (slug LIKE $%d ESCAPE '\\' AND slug NOT LIKE $%d ESCAPE '\\'))", n-2, n-1, n))
		} else {
			args = append(args, f.Prefix, prefix+"/%")
			n := len(args)
			parts = append(parts, fmt.Sprintf("(slug = $%d OR slug LIKE $%d ESCAPE '\\')", n-1, n))
		}
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		add("position(lower($%d) in lower(title)) > 0", q)
	}
	if !skipStatus {
		if len(f.Status) == 0 {
			parts = append(parts, "status <> 'archived'")
		} else {
			add("status = ANY($%d::text[])", f.Status)
		}
	}
	if !f.IncludeHidden {
		parts = append(parts, "NOT hidden")
	}
	switch {
	case f.Author == "system":
		parts = append(parts, "(updated_by = '' OR updated_by = 'system' OR updated_by LIKE 'system:%')")
	case f.Author == "human":
		parts = append(parts, "updated_by LIKE 'user:%'")
	case f.Author == "agent":
		parts = append(parts, "updated_by LIKE 'agent:%'")
	case f.Author != "":
		add("updated_by = $%d", f.Author)
	}
	if f.MinWindows > 0 {
		add("window_count >= $%d", f.MinWindows)
	}
	if f.MinChannels > 0 {
		add("channel_count >= $%d", f.MinChannels)
	}
	if f.CreatorID.Valid {
		add("creator_id = $%d", f.CreatorID)
	}
	if f.ChannelID.Valid {
		add("channel_id = $%d", f.ChannelID)
	}
	if f.WeakOnly {
		parts = append(parts, "weak_count > 0")
	}
	return strings.Join(parts, " AND "), args
}

// Home is the wiki landing snapshot. Counts come from the same rows as wiki_list.
type Home struct {
	Recent     []Page
	Covered    []Page
	Roots      []RootCount
	Weak       []Page
	ByTree     map[string]map[string]int
	WeakTopics int
	MaxWindows int
}

// RootCount is one clipping-guide root and how many pages sit under it.
type RootCount struct {
	Slug  string
	Count int
}

// TreeCounts is status counts per tree, including archived and excluding hidden rows.
func (s *Store) TreeCounts(ctx context.Context) (map[string]map[string]int, error) {
	out := map[string]map[string]int{}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := sqlcQueries(s.db).ListTreeCountsArgs(ctx, tenant)
	if err != nil {
		return nil, err
	}
	for _, sqlcRow := range rows {
		var tree, status string
		var n int
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&tree, sqlcRow.Tree); err != nil {
				return err
			}
			if err := sqlcAssign(&status, sqlcRow.Status); err != nil {
				return err
			}
			if err := sqlcAssign(&n, sqlcRow.Count); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		if out[tree] == nil {
			out[tree] = map[string]int{}
		}
		out[tree][status] = n
	}
	return out, err
}

// StubExamples returns a few stub titles, number-led ones first, for the hidden-stubs note.
func (s *Store) StubExamples(ctx context.Context, tree string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 3
	}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := sqlcQueries(s.db).ListStubExamplesArgs(ctx, tenant, tree, limit)
	if err != nil {
		return nil, err
	}
	var titles []string
	for _, sqlcRow := range rows {
		var title string
		if err := sqlcAssign(&title, sqlcRow); err != nil {
			return nil, err
		}
		titles = append(titles, title)
	}
	return titles, err
}

// LoadHome reads the landing tiles without scanning video rows.
func (s *Store) LoadHome(ctx context.Context) (Home, error) {
	var home Home
	byTree, err := s.TreeCounts(ctx)
	if err != nil {
		return home, err
	}
	home.ByTree = byTree
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return home, err
	}

	recent, err := s.scanPages(ctx, `
		SELECT slug, title, tree, status, hidden, window_count, channel_count, episode_count,
		       top_channel, top_channel_count, last_moment_at, updated_at, updated_by, revision,
		       sample_titles, weak_count, confident_count, runtime_seconds,
		       nights, stitch_links, timestamp_count, wiki_link_count
		FROM wiki_pages
		WHERE tenant_id = $1 AND status <> 'archived' AND NOT hidden
		  AND updated_by <> 'system' AND updated_by NOT LIKE 'system:%'
		ORDER BY updated_at DESC
		LIMIT 10`, tenant)
	if err != nil {
		return home, err
	}
	home.Recent = recent

	covered, err := s.scanPages(ctx, `
		SELECT slug, title, tree, status, hidden, window_count, channel_count, episode_count,
		       top_channel, top_channel_count, last_moment_at, updated_at, updated_by, revision,
		       sample_titles, weak_count, confident_count, runtime_seconds,
		       nights, stitch_links, timestamp_count, wiki_link_count
		FROM wiki_pages
		WHERE tenant_id = $1 AND tree = 'topic' AND status IN ('thin', 'real') AND NOT hidden
		ORDER BY window_count DESC, channel_count DESC, slug ASC
		LIMIT 18`, tenant)
	if err != nil {
		return home, err
	}
	home.Covered = covered
	if len(covered) > 0 {
		home.MaxWindows = covered[0].WindowCount
	}

	rootRows, err := sqlcQueries(s.db).ListLoadHomeArgs(ctx, tenant)
	if err != nil {
		return home, err
	}
	for _, sqlcRow := range rootRows {
		var root RootCount
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&root.Slug, sqlcRow.Root); err != nil {
				return err
			}
			if err := sqlcAssign(&root.Count, sqlcRow.Count); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return home, err
		}
		home.Roots = append(home.Roots, root)
	}
	if err != nil {
		return home, err
	}

	weak, err := s.scanPages(ctx, `
		SELECT slug, title, tree, status, hidden, window_count, channel_count, episode_count,
		       top_channel, top_channel_count, last_moment_at, updated_at, updated_by, revision,
		       sample_titles, weak_count, confident_count, runtime_seconds,
		       nights, stitch_links, timestamp_count, wiki_link_count
		FROM wiki_pages
		WHERE tenant_id = $1 AND tree = 'topic' AND weak_count > 0
		  AND status <> 'archived' AND NOT hidden
		ORDER BY weak_count DESC, title ASC
		LIMIT 5`, tenant)
	if err != nil {
		return home, err
	}
	home.Weak = weak
	if err := func() error {
		v, err := sqlcQueries(s.db).ListLoadHome2Args(ctx, tenant)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&home.WeakTopics, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return home, err
	}
	return home, nil
}

func (s *Store) scanPages(ctx context.Context, query string, args ...any) ([]Page, error) {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []Page
	for rows.Next() {
		var (
			p                                                                Page
			last, upd                                                        pgtype.Timestamptz
			samples                                                          string
			windows, channels, episodes, topN, rev, weak, confident, runtime int32
			nights, stitches, stamps, links                                  int32
		)
		if err := rows.Scan(
			&p.Slug, &p.Title, &p.Tree, &p.Status, &p.Hidden,
			&windows, &channels, &episodes, &p.TopChannel, &topN,
			&last, &upd, &p.UpdatedBy, &rev, &samples,
			&weak, &confident, &runtime, &nights, &stitches, &stamps, &links,
		); err != nil {
			return nil, err
		}
		p.WindowCount = int(windows)
		p.ChannelCount = int(channels)
		p.EpisodeCount = int(episodes)
		p.TopChannelCount = int(topN)
		p.Revision = rev
		p.WeakCount = int(weak)
		p.ConfidentCount = int(confident)
		p.RuntimeSeconds = int(runtime)
		p.Nights = int(nights)
		p.StitchLinks = int(stitches)
		p.TimestampCount = int(stamps)
		p.WikiLinkCount = int(links)
		if last.Valid {
			p.LastMomentAt = last.Time
		}
		if upd.Valid {
			p.UpdatedAt = upd.Time
		}
		if samples != "" {
			p.SampleTitles = strings.Split(samples, "\n")
		}
		pages = append(pages, p)
	}
	return pages, rows.Err()
}

// TreeTotal is the visible page count for one tree, excluding archived and hidden rows.
func TreeTotal(counts map[string]int) int {
	n := 0
	for status, count := range counts {
		if status == StatusArchived {
			continue
		}
		n += count
	}
	return n
}

// CoverageTotal is thin plus real: topics with a body or with real coverage.
func CoverageTotal(counts map[string]int) int {
	return counts[StatusThin] + counts[StatusReal]
}

// RecentWhen formats a timestamp for the wiki home. Zero is blank.
func RecentWhen(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return t.UTC().Format("Jan 2")
	}
	return t.In(loc).Format("Jan 2, 3:04 PM")
}
