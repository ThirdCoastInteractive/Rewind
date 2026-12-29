package wiki

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// SpecialRow is one line of a special-page report. Bodies stay in the database.
type SpecialRow struct {
	Tree      string
	Slug      string
	Title     string
	Revision  int32
	UpdatedAt time.Time
	Metric    string
	Detail    string
}

// SpecialInput is the query string for reports that take a filter.
type SpecialInput struct {
	Tree   string
	From   string
	Prefix string
	Actor  string
	Slug   string
}

// SpecialOutput is a capped report page.
type SpecialOutput struct {
	Rows     []SpecialRow
	Capped   bool
	Limit    int
	NextFrom string
	Pending  bool
	Tree     string
	Prefix   string
	Actor    string
	Slug     string
}

// SpecialStat is one labeled count. Href is empty when no report exists for it.
type SpecialStat struct {
	Label string
	Count int64
	Href  string
}

type specialRunner func(context.Context, *db.Queries, pgtype.UUID, SpecialInput, int32) (SpecialOutput, error)

var specialRunners = map[string]specialRunner{
	"empty":            runEmpty,
	"short":            runShort,
	"long":             runLong,
	"dead-end":         runDeadEnd,
	"orphaned":         runOrphaned,
	"wanted":           runWanted,
	"fewest-revisions": runFewest,
	"stale":            runStale,
	"no-topic-link":    runNoTopic,
	"all-pages":        runAllPages,
	"prefix":           runPrefix,
	"most-linked":      runMostLinked,
	"new-pages":        runNewPages,
	"recent-changes":   runRecent,
	"contributions":    runContributions,
	"what-links-here":  runWhatLinks,
}

// SpecialReport runs one capped report for the caller's tenant.
func (s *Store) SpecialReport(ctx context.Context, name string, in SpecialInput) (SpecialOutput, error) {
	run, ok := specialRunners[name]
	if !ok {
		return SpecialOutput{}, ErrNotFound
	}
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return SpecialOutput{}, err
	}
	return run(ctx, s.db.Queries(ctx), tenant, in, int32(SpecialLimit(name)))
}

// RandomPage returns one existing page, or ErrNotFound when the vault is empty.
func (s *Store) RandomPage(ctx context.Context) (string, string, error) {
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return "", "", err
	}
	row, err := s.db.Queries(ctx).GetRandomWikiPage(ctx, tenant)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", ErrNotFound
		}
		return "", "", err
	}
	return row.Tree, row.Slug, nil
}

// SpecialStats counts pages, links, and revisions for the caller's tenant.
func (s *Store) SpecialStats(ctx context.Context) ([]SpecialStat, error) {
	tenant, err := s.tenantFor(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.db.Queries(ctx).WikiSpecialStats(ctx, tenant)
	if err != nil {
		return nil, err
	}
	return []SpecialStat{
		{Label: "Pages", Count: row.Pages, Href: SpecialURL("all-pages")},
		{Label: "Creator pages", Count: row.CreatorPages, Href: SpecialURL("all-pages") + "?tree=creator"},
		{Label: "Channel pages", Count: row.ChannelPages, Href: SpecialURL("all-pages") + "?tree=channel"},
		{Label: "Clipping pages", Count: row.ClippingPages, Href: SpecialURL("all-pages") + "?tree=clipping"},
		{Label: "Topic pages", Count: row.TopicPages, Href: SpecialURL("all-pages") + "?tree=topic"},
		{Label: "Revisions", Count: row.Revisions, Href: SpecialURL("recent-changes")},
		{Label: "Links", Count: row.Links},
		{Label: "Empty pages", Count: row.EmptyPages, Href: SpecialURL("empty")},
		{Label: "Dead-end pages", Count: row.DeadEndPages, Href: SpecialURL("dead-end")},
		{Label: "Orphaned pages", Count: row.OrphanedPages, Href: SpecialURL("orphaned")},
		{Label: "Wanted pages", Count: row.WantedPages, Href: SpecialURL("wanted")},
	}, nil
}

func runEmpty(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiEmptyPages(ctx, &db.ListWikiEmptyPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiEmptyPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, formatSpecialTime(r.UpdatedAt), "")
	}), nil
}

func runShort(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiShortPages(ctx, &db.ListWikiShortPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiShortPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, revText(r.Metric), "")
	}), nil
}

func runLong(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiLongPages(ctx, &db.ListWikiLongPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiLongPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, revText(r.Metric), "")
	}), nil
}

func runDeadEnd(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiDeadEndPages(ctx, &db.ListWikiDeadEndPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiDeadEndPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, formatSpecialTime(r.UpdatedAt), "")
	}), nil
}

func runOrphaned(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiOrphanedPages(ctx, &db.ListWikiOrphanedPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiOrphanedPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, formatSpecialTime(r.UpdatedAt), "")
	}), nil
}

func runWanted(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiWantedPages(ctx, &db.ListWikiWantedPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiWantedPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, pgtype.Timestamptz{}, revText(r.Metric), "")
	}), nil
}

func runFewest(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiFewestRevisionPages(ctx, &db.ListWikiFewestRevisionPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiFewestRevisionPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, revText(r.Revision), formatSpecialTime(r.UpdatedAt))
	}), nil
}

func runStale(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiStalePages(ctx, &db.ListWikiStalePagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiStalePagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, formatSpecialTime(r.UpdatedAt), revText(r.Revision))
	}), nil
}

func runNoTopic(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiPagesWithoutTopicLink(ctx, &db.ListWikiPagesWithoutTopicLinkParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiPagesWithoutTopicLinkRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, formatSpecialTime(r.UpdatedAt), "")
	}), nil
}

func runAllPages(ctx context.Context, q *db.Queries, tenant pgtype.UUID, in SpecialInput, limit int32) (SpecialOutput, error) {
	tree := cleanTree(in.Tree)
	fromTree, fromSlug, ok := SplitPageCursor(in.From)
	if !ok {
		fromTree, fromSlug = "", ""
	}
	rows, err := q.ListWikiAllPages(ctx, &db.ListWikiAllPagesParams{
		TenantID: tenant, Tree: tree, FromTree: fromTree, FromSlug: fromSlug, PageLimit: limit,
	})
	if err != nil {
		return SpecialOutput{}, err
	}
	out := mapRows(rows, limit, true, func(r *db.ListWikiAllPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, revText(r.Revision), formatSpecialTime(r.UpdatedAt))
	})
	out.Tree = tree
	// "Showing the first N" is only true on the first page. Later pages still link onward.
	if ok {
		out.Capped = false
	}
	return out, nil
}

func runPrefix(ctx context.Context, q *db.Queries, tenant pgtype.UUID, in SpecialInput, limit int32) (SpecialOutput, error) {
	prefix := strings.ToLower(strings.TrimSpace(in.Prefix))
	tree := cleanTree(in.Tree)
	if prefix == "" {
		return SpecialOutput{Limit: int(limit), Pending: true, Prefix: prefix, Tree: tree}, nil
	}
	rows, err := q.ListWikiPagesByPrefix(ctx, &db.ListWikiPagesByPrefixParams{
		TenantID: tenant, Tree: tree, Pattern: LikePrefixPattern(prefix), PageLimit: limit,
	})
	if err != nil {
		return SpecialOutput{}, err
	}
	out := mapRows(rows, limit, false, func(r *db.ListWikiPagesByPrefixRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, revText(r.Revision), formatSpecialTime(r.UpdatedAt))
	})
	out.Prefix = prefix
	out.Tree = tree
	return out, nil
}

func runMostLinked(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiMostLinkedPages(ctx, &db.ListWikiMostLinkedPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiMostLinkedPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, revText(r.Metric), formatSpecialTime(r.UpdatedAt))
	}), nil
}

func runNewPages(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiNewPages(ctx, &db.ListWikiNewPagesParams{TenantID: tenant, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiNewPagesRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.CreatedAt, formatSpecialTime(r.CreatedAt), revText(r.Revision))
	}), nil
}

func runRecent(ctx context.Context, q *db.Queries, tenant pgtype.UUID, _ SpecialInput, limit int32) (SpecialOutput, error) {
	return runLog(ctx, q, tenant, "", limit)
}

func runContributions(ctx context.Context, q *db.Queries, tenant pgtype.UUID, in SpecialInput, limit int32) (SpecialOutput, error) {
	actor := strings.TrimSpace(in.Actor)
	out, err := runLog(ctx, q, tenant, actor, limit)
	if err != nil {
		return SpecialOutput{}, err
	}
	out.Actor = actor
	return out, nil
}

func runLog(ctx context.Context, q *db.Queries, tenant pgtype.UUID, actor string, limit int32) (SpecialOutput, error) {
	rows, err := q.ListWikiRevisionLog(ctx, &db.ListWikiRevisionLogParams{TenantID: tenant, Actor: actor, PageLimit: limit})
	if err != nil {
		return SpecialOutput{}, err
	}
	return mapRows(rows, limit, false, func(r *db.ListWikiRevisionLogRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.CreatedAt, formatSpecialTime(r.CreatedAt), changeDetail(r.Revision, r.Summary, r.ActorKind, r.ActorID))
	}), nil
}

func runWhatLinks(ctx context.Context, q *db.Queries, tenant pgtype.UUID, in SpecialInput, limit int32) (SpecialOutput, error) {
	tree := cleanTree(in.Tree)
	slug := Slug(in.Slug)
	if tree == "" || slug == "" {
		return SpecialOutput{Limit: int(limit), Pending: true, Tree: tree, Slug: slug}, nil
	}
	rows, err := q.ListWikiWhatLinksHere(ctx, &db.ListWikiWhatLinksHereParams{
		TenantID: tenant, Tree: tree, Slug: slug, PageLimit: limit,
	})
	if err != nil {
		return SpecialOutput{}, err
	}
	out := mapRows(rows, limit, false, func(r *db.ListWikiWhatLinksHereRow) SpecialRow {
		return stampRow(r.Tree, r.Slug, r.Title, r.Revision, r.UpdatedAt, revText(r.Revision), formatSpecialTime(r.UpdatedAt))
	})
	out.Tree = tree
	out.Slug = slug
	return out, nil
}

func mapRows[T any](rows []*T, limit int32, next bool, pick func(*T) SpecialRow) SpecialOutput {
	out := make([]SpecialRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, pick(r))
	}
	return capRows(out, int(limit), next)
}

func capRows(rows []SpecialRow, limit int, next bool) SpecialOutput {
	out := SpecialOutput{Rows: rows, Limit: limit}
	if limit > 0 && len(rows) >= limit {
		out.Capped = true
		if next {
			last := rows[len(rows)-1]
			out.NextFrom = last.Tree + "/" + last.Slug
		}
	}
	return out
}

func stampRow(tree, slug, title string, rev int32, at pgtype.Timestamptz, metric, detail string) SpecialRow {
	title = strings.TrimSpace(title)
	if title == "" {
		title = slug
	}
	var when time.Time
	if at.Valid {
		when = at.Time
	}
	return SpecialRow{
		Tree: tree, Slug: slug, Title: title, Revision: rev,
		UpdatedAt: when, Metric: metric, Detail: detail,
	}
}

func formatSpecialTime(t pgtype.Timestamptz) string {
	if !t.Valid || t.Time.IsZero() {
		return ""
	}
	return t.Time.UTC().Format("2006-01-02 15:04")
}

func revText(n int32) string {
	return strconv.FormatInt(int64(n), 10)
}

func changeDetail(rev int32, summary, kind, id string) string {
	parts := []string{"rev " + revText(rev)}
	if s := strings.TrimSpace(summary); s != "" {
		parts = append(parts, s)
	}
	actor := strings.Trim(strings.TrimSpace(kind)+"/"+strings.TrimSpace(id), "/")
	if actor != "" {
		parts = append(parts, actor)
	}
	return strings.Join(parts, " · ")
}
