package topics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Store resolves and persists topic binds against Postgres.
type Store struct {
	db        *db.DatabaseConnection
	threshold Threshold
}

func scopedTenant(ctx context.Context) (pgtype.UUID, bool) {
	raw, scoped := plugin.TenantScope(ctx)
	if scoped {
		tenant := db.ParseTenant(raw)
		if !tenant.Valid || tenant == (pgtype.UUID{}) || zeroTenant(tenant) {
			return pgtype.UUID{}, false
		}
		return tenant, true
	}
	if plugin.LiveIngest() != nil {
		return pgtype.UUID{}, false
	}
	return db.OSSTenant(), true
}

func zeroTenant(u pgtype.UUID) bool {
	for _, b := range u.Bytes {
		if b != 0 {
			return false
		}
	}
	return true
}

// New returns a Store bound to dbc. Auto tags promote at the default threshold.
func New(dbc *db.DatabaseConnection) *Store {
	return &Store{db: dbc, threshold: DefaultThreshold()}
}

type dbCatalog struct {
	ctx   context.Context
	q     *db.Queries
	mem   *memCat
	store *Store
}

func (s *Store) catalog(ctx context.Context) *dbCatalog {
	return &dbCatalog{ctx: ctx, q: s.db.Queries(ctx), mem: newMem("", ""), store: s}
}

func (c *dbCatalog) Lookup(norm string) (string, string, bool) {
	if slug, title, ok := c.mem.Lookup(norm); ok {
		return slug, title, true
	}
	tenant := wiki.TenantFromContext(c.ctx)
	row, err := c.q.GetTopicByAlias(c.ctx, &db.GetTopicByAliasParams{TenantID: tenant, AliasNorm: norm})
	if err == nil {
		c.mem.EnsureTopic(row.Slug, row.Title, row.Origin)
		c.mem.EnsureAlias(norm, row.Slug, norm, "seed")
		return row.Slug, row.Title, true
	}
	if c.store != nil {
		if slug, title, ok := c.store.lookupTombstone(c.ctx, norm); ok {
			c.mem.EnsureTopic(slug, title, OriginSystem)
			c.mem.EnsureAlias(norm, slug, norm, "seed")
			return slug, title, true
		}
	}
	return "", "", false
}

func (c *dbCatalog) EnsureTopic(slug, title, origin string) (string, bool) {
	if t, ok := c.mem.title[slug]; ok {
		if c.store != nil && writtenOrigin(origin) {
			if _, err := c.store.EnsureWrittenTopic(c.ctx, slug, t); err != nil {
				slog.Warn("ensure written topic", "slug", slug, "error", err)
			}
		}
		return t, false
	}
	tenant := wiki.TenantFromContext(c.ctx)
	row, err := c.q.UpsertTopic(c.ctx, &db.UpsertTopicParams{TenantID: tenant, Slug: slug, Title: title, Origin: origin})
	if err != nil {
		slog.Warn("upsert topic", "slug", slug, "error", err)
		return title, false
	}
	_, created := c.mem.EnsureTopic(row.Slug, row.Title, row.Origin)
	if c.store != nil {
		if err := c.store.touchTag(c.ctx, tenant, row.Slug, row.Title); err != nil && !db.IsUndefinedColumnErr(err) {
			slog.Warn("touch topic tag", "slug", slug, "error", err)
		}
		if writtenOrigin(origin) {
			if _, err := c.store.EnsureWrittenTopic(c.ctx, row.Slug, row.Title); err != nil {
				slog.Warn("ensure written topic", "slug", slug, "error", err)
			}
		}
	}
	return row.Title, created
}

func (c *dbCatalog) EnsureAlias(norm, slug, raw, source string) {
	c.mem.EnsureAlias(norm, slug, raw, source)
	if err := c.q.InsertTopicAlias(c.ctx, &db.InsertTopicAliasParams{
		TenantID:  wiki.TenantFromContext(c.ctx),
		AliasNorm: norm, TopicSlug: slug, Raw: raw, Source: source,
	}); err != nil {
		slog.Warn("insert topic alias", "alias", norm, "error", err)
	}
}

// SeedWiki loads topic-tree wiki pages into the catalog.
func (s *Store) SeedWiki(ctx context.Context) error {
	if _, ok := scopedTenant(ctx); !ok {
		return fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil {
		return nil
	}
	q := s.db.Queries(ctx)
	pages, err := q.ListWikiPages(ctx, &db.ListWikiPagesParams{TenantID: wiki.TenantFromContext(ctx), Tree: wiki.TreeTopic})
	if err != nil {
		return err
	}
	cat := s.catalog(ctx)
	for _, p := range pages {
		if p == nil {
			continue
		}
		cat.EnsureTopic(p.Slug, p.Title, "wiki")
		for _, a := range aliasesFor(p.Slug, p.Title) {
			cat.EnsureAlias(a.Norm, p.Slug, a.Raw, a.Source)
		}
	}
	return nil
}

// BindWindow resolves one chapter window and writes binds. Call SeedWiki first
// when wiki topic pages may have changed.
func (s *Store) BindWindow(ctx context.Context, id pgtype.UUID, title string, topicLabels, entities []string) error {
	if _, ok := scopedTenant(ctx); !ok {
		return fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil || !id.Valid {
		return nil
	}
	q := s.db.Queries(ctx)
	tenant := wiki.TenantFromContext(ctx)
	window, err := q.GetContextWindow(ctx, id)
	if err != nil {
		return err
	}
	video, err := q.GetVideoByID(ctx, window.VideoID)
	if err != nil || video.TenantID != tenant {
		return fmt.Errorf("topic window tenant mismatch")
	}
	cat := s.catalog(ctx)
	binds := Resolve(Window{Title: title, Topics: topicLabels, Entities: entities}, cat)
	prev, err := s.boundSlugs(ctx, tenant, id)
	if err != nil {
		return err
	}
	if err := q.DeleteWindowTopics(ctx, &db.DeleteWindowTopicsParams{TenantID: tenant, WindowID: id}); err != nil {
		return err
	}
	slugs := append([]string{}, prev...)
	for _, b := range binds {
		if err := q.BindWindowTopic(ctx, &db.BindWindowTopicParams{
			TenantID: tenant,
			WindowID: id, TopicSlug: b.Slug, Raw: b.Raw, MatchKind: b.MatchKind,
		}); err != nil {
			return err
		}
		slugs = append(slugs, b.Slug)
	}
	if err := s.syncSlugs(ctx, tenant, slugs); err != nil {
		return err
	}
	return q.MarkWindowTopicsResolved(ctx, id)
}

// Backfill resolves unbound live chapter windows in batches.
func (s *Store) Backfill(ctx context.Context, limit int32) (int, error) {
	if _, ok := scopedTenant(ctx); !ok {
		return 0, fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil {
		return 0, nil
	}
	if limit <= 0 {
		limit = 50
	}
	q := s.db.Queries(ctx)
	rows, err := q.ListWindowsForTopicBind(ctx, &db.ListWindowsForTopicBindParams{TenantID: wiki.TenantFromContext(ctx), PageLimit: limit})
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, s.EnsureStubs(ctx)
	}
	n := 0
	for _, row := range rows {
		if row == nil {
			continue
		}
		rowCtx := ctx
		if plugin.LiveIngest() != nil {
			video, verr := q.GetVideoByID(ctx, row.VideoID)
			if verr != nil || !video.TenantID.Valid || video.TenantID == (pgtype.UUID{}) {
				return n, fmt.Errorf("topic window %s has no Live tenant", row.ID)
			}
			rowCtx = plugin.WithTenantScope(ctx, video.TenantID.String(), true)
		}
		if err := s.BindWindow(rowCtx, row.ID, row.Title, row.Topics, row.Entities); err != nil {
			return n, err
		}
		n++
	}
	if err := s.EnsureStubs(ctx); err != nil {
		return n, err
	}
	return n, nil
}

// EnsureStubs refreshes the tag index, tombstones archived topic pages, and
// opens a wiki page only for tags at or above the promotion threshold.
func (s *Store) EnsureStubs(ctx context.Context) error {
	if _, ok := scopedTenant(ctx); !ok {
		return fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil {
		return nil
	}
	tenant := wiki.TenantFromContext(ctx)
	if err := s.tombstoneArchived(ctx, tenant); err != nil {
		return err
	}
	refreshed, err := s.refreshAllTags(ctx, tenant)
	if err != nil {
		return err
	}
	// Counts only change on a reconcile or on the slugs BindWindow already promoted.
	if !refreshed {
		return nil
	}
	return s.promoteReady(ctx, tenant)
}

// CatalogPrompt is a compact list of known topic titles for the context-window model.
func CatalogPrompt(ctx context.Context, q *db.Queries) string {
	if _, ok := scopedTenant(ctx); !ok {
		return ""
	}
	if q == nil {
		return ""
	}
	rows, err := q.ListTopics(ctx, &db.ListTopicsParams{TenantID: wiki.TenantFromContext(ctx), PageLimit: 200})
	if err != nil || len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Known durable topics (prefer these names when they apply; do not invent close paraphrases):\n")
	n := 0
	for _, t := range rows {
		if t == nil || IsYearBucket(t.Slug) || IsYearBucket(t.Title) {
			continue
		}
		b.WriteString("- ")
		b.WriteString(t.Title)
		b.WriteString("\n")
		n++
		if n == 80 {
			break
		}
	}
	if n == 0 {
		return ""
	}
	return strings.TrimRight(b.String(), "\n")
}

// ArchiveSummary is the live evidence payload for a topic wiki page / MCP.
type ArchiveSummary struct {
	Slug         string          `json:"slug"`
	Title        string          `json:"title"`
	WindowCount  int64           `json:"window_count"`
	ChannelCount int64           `json:"channel_count"`
	Windows      []ArchiveWindow `json:"windows"`
	Related      []RelatedTopic  `json:"related"`
}

// ArchiveWindow is one bound chapter window.
type ArchiveWindow struct {
	ID             string  `json:"id"`
	VideoID        string  `json:"video_id"`
	Title          string  `json:"title"`
	VideoTitle     string  `json:"video_title"`
	Uploader       string  `json:"uploader"`
	Start          float64 `json:"start"`
	End            float64 `json:"end"`
	MatchKind      string  `json:"match_kind"`
	MatchScore     float64 `json:"match_score"`
	MatchReason    string  `json:"match_reason"`
	SuggestedTopic string  `json:"suggested_topic"`
	SuggestedLabel string  `json:"suggested_label"`
	Kept           bool    `json:"kept"`
	UploadDate     string  `json:"upload_date,omitempty"`
	URI            string  `json:"uri"`
	WebPath        string  `json:"web_path"`
}

// RelatedTopic is a co-occurring catalog identity.
type RelatedTopic struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
	Count int64  `json:"count"`
}

// LoadArchive returns inferred evidence for a topic slug.
func (s *Store) LoadArchive(ctx context.Context, slug string, limit int32) (ArchiveSummary, error) {
	out := ArchiveSummary{Slug: slug}
	if _, ok := scopedTenant(ctx); !ok {
		return out, fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil || slug == "" {
		return out, nil
	}
	if limit <= 0 {
		limit = 40
	}
	q := s.db.Queries(ctx)
	tenant := wiki.TenantFromContext(ctx)
	if t, err := q.GetTopic(ctx, &db.GetTopicParams{TenantID: tenant, Slug: slug}); err == nil && t != nil {
		out.Title = t.Title
	}
	if n, err := q.CountTopicWindows(ctx, &db.CountTopicWindowsParams{TenantID: tenant, Slug: slug}); err == nil {
		out.WindowCount = n
	}
	if n, err := q.CountTopicChannels(ctx, &db.CountTopicChannelsParams{TenantID: tenant, Slug: slug}); err == nil {
		out.ChannelCount = n
	}
	rows, err := q.ListTopicWindows(ctx, &db.ListTopicWindowsParams{TenantID: tenant, Slug: slug, PageLimit: limit})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	for _, r := range rows {
		if r == nil {
			continue
		}
		vid := uuidString(r.VideoID)
		uploaded := ""
		if r.UploadDate.Valid {
			uploaded = r.UploadDate.Time.Format("2006-01-02")
		}
		out.Windows = append(out.Windows, ArchiveWindow{
			ID: uuidString(r.ID), VideoID: vid, Title: r.Title, VideoTitle: r.VideoTitle,
			Uploader: r.Uploader, Start: r.StartTs, End: r.EndTs, MatchKind: r.MatchKind,
			MatchScore: r.MatchScore, MatchReason: r.MatchReason,
			SuggestedTopic: r.SuggestedTopic, SuggestedLabel: r.SuggestedLabel, Kept: r.Kept,
			UploadDate: uploaded,
			URI:        "rewind://video/" + vid, WebPath: fmt.Sprintf("/videos/%s?t=%.3f", vid, r.StartTs),
		})
	}
	rel, err := q.ListRelatedTopics(ctx, &db.ListRelatedTopicsParams{TenantID: tenant, Slug: slug})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	for _, r := range rel {
		if r == nil {
			continue
		}
		out.Related = append(out.Related, RelatedTopic{Slug: r.Slug, Title: r.Title, Count: r.N})
	}
	return out, nil
}

// LoadCrossClips returns one tight moment per video so a topic page can follow
// the subject across sources. The chapter list stays on LoadArchive.
func (s *Store) LoadCrossClips(ctx context.Context, slug string) ([]CrossClip, error) {
	if _, ok := scopedTenant(ctx); !ok {
		return nil, fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil || slug == "" {
		return nil, nil
	}
	rows, err := s.db.Queries(ctx).ListTopicShorts(ctx, &db.ListTopicShortsParams{
		TenantID: wiki.TenantFromContext(ctx),
		Slug:     slug,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	in := make([]CrossClip, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		in = append(in, CrossClip{
			ID: uuidString(r.ID), VideoID: uuidString(r.VideoID),
			Title: r.Title, Hook: r.Hook, VideoTitle: r.VideoTitle, Uploader: r.Uploader,
			ChannelKey: uuidString(r.ChannelRowID), Start: r.StartTs, End: r.EndTs,
		})
	}
	return PickCrossClips(in, 6), nil
}

func uuidString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
