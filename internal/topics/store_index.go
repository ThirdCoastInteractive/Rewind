package topics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/wiki"
)

// Full recounts reconcile titles, channel changes, deletes, and archive imports.
// Per-window binds already refresh the slugs they touch. Rewriting every tag
// once a minute was the multi-second write.
const topicTagReconcileInterval = 15 * time.Minute

var (
	topicTagReconcileMu sync.Mutex
	topicTagReconciled  = map[string]time.Time{}
)

func topicTagReconcileDue(last, now time.Time) bool {
	return last.IsZero() || now.Sub(last) >= topicTagReconcileInterval
}

func claimTopicTagReconcile(tenant pgtype.UUID, now time.Time) bool {
	topicTagReconcileMu.Lock()
	defer topicTagReconcileMu.Unlock()
	key := tenant.String()
	if !topicTagReconcileDue(topicTagReconciled[key], now) {
		return false
	}
	topicTagReconciled[key] = now
	return true
}

func clearTopicTagReconcile(tenant pgtype.UUID) {
	topicTagReconcileMu.Lock()
	defer topicTagReconcileMu.Unlock()
	delete(topicTagReconciled, tenant.String())
}

// TagRow is one index row plus whether a wiki page or tombstone exists.
type TagRow struct {
	Tag
	Tombstoned bool
	PageStatus string
}

// SetThreshold overrides when an auto-generated tag may become a wiki page.
func (s *Store) SetThreshold(th Threshold) {
	if s == nil {
		return
	}
	s.threshold = th.normalized()
}

// Threshold is the promotion gate for this store.
func (s *Store) Threshold() Threshold {
	return s.thresholdOrDefault()
}

func (s *Store) thresholdOrDefault() Threshold {
	if s == nil {
		return DefaultThreshold()
	}
	return s.threshold.normalized()
}

// EnsureWrittenTopic opens a wiki page for a person even under the threshold.
// A tombstoned or archived slug is counted in the index and left archived.
func (s *Store) EnsureWrittenTopic(ctx context.Context, slug, title string) (bool, error) {
	if _, ok := scopedTenant(ctx); !ok {
		return false, fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil {
		return false, fmt.Errorf("topic store is required")
	}
	slug = wiki.Slug(slug)
	title = strings.TrimSpace(title)
	if slug == "" {
		return false, fmt.Errorf("slug required")
	}
	if title == "" {
		title = slug
	}
	tenant := wiki.TenantFromContext(ctx)
	if _, err := s.db.Queries(ctx).UpsertTopic(ctx, &db.UpsertTopicParams{
		TenantID: tenant, Slug: slug, Title: title, Origin: OriginPerson,
	}); err != nil {
		return false, err
	}
	if err := sqlcQueries(s.db).StoreIndexEnsureWrittenTopicArgs(ctx, tenant, slug); err != nil {
		return false, err
	}
	if err := s.touchTag(ctx, tenant, slug, title); err != nil {
		return false, err
	}
	tag, err := s.loadTag(ctx, tenant, slug)
	if err != nil {
		return false, err
	}
	if tag.Title == "" {
		tag.Title = title
	}
	return s.considerPage(ctx, tenant, slug, title, OriginPerson, tag)
}

// ListTags returns the topic tag index, newest-counted first.
func (s *Store) ListTags(ctx context.Context, limit int) ([]TagRow, error) {
	if _, ok := scopedTenant(ctx); !ok {
		return nil, fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("topic store is required")
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	tenant := wiki.TenantFromContext(ctx)
	rows, err := sqlcQueries(s.db).StoreIndexListTagsArgs(ctx, tenant, limit)
	if err != nil {
		return nil, err
	}
	var out []TagRow
	for _, sqlcRow := range rows {
		var row TagRow
		var last *time.Time
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&row.Slug, sqlcRow.Slug); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&row.MomentCount, sqlcRow.MomentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&row.ChannelCount, sqlcRow.ChannelCount); err != nil {
				return err
			}
			if err := sqlcAssign(&last, sqlcRow.LastMomentAt); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Tombstoned, sqlcRow.Exists); err != nil {
				return err
			}
			if err := sqlcAssign(&row.PageStatus, sqlcRow.Status); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		if last != nil {
			row.LastMomentAt = *last
		}
		out = append(out, row)
	}
	return out, err
}

func (s *Store) touchTag(ctx context.Context, tenant pgtype.UUID, slug, title string) error {
	err := sqlcQueries(s.db).StoreIndexTouchTagArgs(ctx, tenant, slug, title)
	return err
}

func (s *Store) loadTag(ctx context.Context, tenant pgtype.UUID, slug string) (Tag, error) {
	var tag Tag
	var last *time.Time
	err := func() error {
		v, err := sqlcQueries(s.db).StoreIndexLoadTagArgs(ctx, tenant, slug)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&tag.Slug, v.Slug); err != nil {
			return err
		}
		if err = sqlcAssign(&tag.Title, v.Title); err != nil {
			return err
		}
		if err = sqlcAssign(&tag.MomentCount, v.MomentCount); err != nil {
			return err
		}
		if err = sqlcAssign(&tag.ChannelCount, v.ChannelCount); err != nil {
			return err
		}
		if err = sqlcAssign(&last, v.LastMomentAt); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return Tag{Slug: slug}, nil
	}
	if err != nil {
		return Tag{}, err
	}
	if last != nil {
		tag.LastMomentAt = *last
	}
	return tag, nil
}

func (s *Store) boundSlugs(ctx context.Context, tenant pgtype.UUID, window pgtype.UUID) ([]string, error) {
	rows, err := sqlcQueries(s.db).StoreIndexBoundSlugsArgs(ctx, tenant, window)
	if err != nil {
		return nil, err
	}
	var slugs []string
	for _, sqlcRow := range rows {
		var slug string
		if err := sqlcAssign(&slug, sqlcRow); err != nil {
			return nil, err
		}
		slugs = append(slugs, slug)
	}
	return slugs, err
}

func (s *Store) syncSlugs(ctx context.Context, tenant pgtype.UUID, slugs []string) error {
	if s == nil || s.db == nil {
		return nil
	}
	seen := map[string]struct{}{}
	for _, slug := range slugs {
		slug = strings.TrimSpace(slug)
		if slug == "" {
			continue
		}
		if _, ok := seen[slug]; ok {
			continue
		}
		seen[slug] = struct{}{}
		tag, err := s.refreshTag(ctx, tenant, slug)
		if err != nil {
			return err
		}
		if tag.Slug == "" {
			continue
		}
		// Recounts use the resolver gate. A person opens a page through
		// EnsureWrittenTopic; reaching the threshold opens it once here.
		if _, err := s.considerPage(ctx, tenant, tag.Slug, tag.Title, OriginResolver, tag); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) refreshTag(ctx context.Context, tenant pgtype.UUID, slug string) (Tag, error) {
	var tag Tag
	var last *time.Time
	err := s.db.QueryRow(ctx, tagUpsertSQL(true)+`
		RETURNING slug, title, moment_count, channel_count, last_moment_at`, tenant, slug).Scan(
		&tag.Slug, &tag.Title, &tag.MomentCount, &tag.ChannelCount, &last)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tag{}, nil
	}
	if err != nil {
		return Tag{}, fmt.Errorf("refresh topic tag %s: %w", slug, err)
	}
	if last != nil {
		tag.LastMomentAt = *last
	}
	return tag, nil
}

func (s *Store) refreshAllTags(ctx context.Context, tenant pgtype.UUID) (bool, error) {
	if !claimTopicTagReconcile(tenant, time.Now()) {
		return false, nil
	}
	if _, err := s.db.Exec(ctx, tagUpsertSQL(false), tenant); err != nil {
		clearTopicTagReconcile(tenant)
		return false, fmt.Errorf("refresh topic tags: %w", err)
	}
	return true, nil
}

// RefreshVideoTags recounts every slug bound to the video, including slugs that
// only remain on windows just marked stale. BindWindow refreshes the new window
// only, so a regenerated video would otherwise keep the dropped counts until
// the next full reconcile.
func (s *Store) RefreshVideoTags(ctx context.Context, videoID pgtype.UUID) error {
	if _, ok := scopedTenant(ctx); !ok {
		return fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil || !videoID.Valid {
		return nil
	}
	tenant := wiki.TenantFromContext(ctx)
	rows, err := s.db.Query(ctx, `
		SELECT DISTINCT cwt.topic_slug
		FROM context_window_topics cwt
		JOIN context_windows cw ON cw.id = cwt.window_id
		WHERE cw.video_id = $1 AND cwt.tenant_id = $2`, videoID, tenant)
	if err != nil {
		return fmt.Errorf("list video topic slugs: %w", err)
	}
	defer rows.Close()
	var slugs []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return err
		}
		slugs = append(slugs, slug)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return s.syncSlugs(ctx, tenant, slugs)
}

func (s *Store) tombstoneArchived(ctx context.Context, tenant pgtype.UUID) error {
	if _, err := s.db.Exec(ctx, `
		INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
		SELECT tenant_id, slug, slug, 'archived'
		FROM wiki_pages
		WHERE tenant_id = $1 AND tree = 'topic' AND status = 'archived'
		ON CONFLICT (tenant_id, key) DO NOTHING`, tenant); err != nil {
		return err
	}
	err := sqlcQueries(s.db).StoreIndexTombstoneArchived2Args(ctx, tenant)
	return err
}

func (s *Store) promoteReady(ctx context.Context, tenant pgtype.UUID) error {
	th := s.thresholdOrDefault()
	rows, err := sqlcQueries(s.db).StoreIndexPromoteReadyArgs(ctx, tenant, th.Moments, th.Channels)
	if err != nil {
		return err
	}
	type ready struct {
		slug, title       string
		moments, channels int
	}
	var pending []ready
	for _, sqlcRow := range rows {
		var r ready
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&r.slug, sqlcRow.Slug); err != nil {
				return err
			}
			if err := sqlcAssign(&r.title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&r.moments, sqlcRow.MomentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&r.channels, sqlcRow.ChannelCount); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		pending = append(pending, r)
	}
	if err != nil {
		return err
	}
	for _, r := range pending {
		tag := Tag{Slug: r.slug, Title: r.title, MomentCount: r.moments, ChannelCount: r.channels}
		if _, err := s.considerPage(ctx, tenant, r.slug, r.title, OriginResolver, tag); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) considerPage(ctx context.Context, tenant pgtype.UUID, slug, title, origin string, tag Tag) (bool, error) {
	if slug == "" {
		return false, nil
	}
	if title == "" {
		title = tag.Title
	}
	if title == "" {
		title = slug
	}
	tomb, err := s.isTombstoned(ctx, tenant, slug)
	if err != nil {
		return false, err
	}
	status, found, err := s.pageStatus(ctx, tenant, slug)
	if err != nil {
		return false, err
	}
	d := decide(origin, tag, pageState{Exists: found, Status: status}, tomb, s.thresholdOrDefault())
	if d.Tombstone {
		if err := s.writeTombstone(ctx, tenant, slug, "archived"); err != nil {
			return false, err
		}
	}
	if !d.CreatePage || !runtimecfg.Bool(ctx, runtimecfg.WikiAutomaticPages) {
		return false, nil
	}
	return s.insertPage(ctx, tenant, slug, title, origin)
}

func (s *Store) pageStatus(ctx context.Context, tenant pgtype.UUID, slug string) (string, bool, error) {
	var status string
	err := func() error {
		v, err := sqlcQueries(s.db).StoreIndexPageStatusArgs(ctx, tenant, slug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&status, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return status, true, nil
}

func (s *Store) isTombstoned(ctx context.Context, tenant pgtype.UUID, slug string) (bool, error) {
	var one int
	err := func() error {
		v, err := sqlcQueries(s.db).StoreIndexIsTombstonedArgs(ctx, tenant, slug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&one, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) writeTombstone(ctx context.Context, tenant pgtype.UUID, slug, reason string) error {
	if reason == "" {
		reason = "archived"
	}
	if err := sqlcQueries(s.db).StoreIndexWriteTombstoneArgs(ctx, tenant, slug, reason); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
		SELECT tenant_id, alias_norm, topic_slug, $3
		FROM topic_aliases
		WHERE tenant_id = $1 AND topic_slug = $2 AND alias_norm <> ''
		ON CONFLICT (tenant_id, key) DO NOTHING`, tenant, slug, reason)
	return err
}

func (s *Store) insertPage(ctx context.Context, tenant pgtype.UUID, slug, title, origin string) (bool, error) {
	actor := wiki.Actor{Kind: "system"}
	summary := "opened from context windows"
	if writtenOrigin(origin) {
		actor = wiki.Actor{Kind: "user", ID: "writer"}
		summary = "written by a person"
	}
	store := wiki.NewForTenant(s.db, tenant)
	_, err := store.Put(ctx, wiki.PutInput{
		Tree:             wiki.TreeTopic,
		Slug:             slug,
		Title:            title,
		Body:             "",
		ExpectedRevision: 0,
		Summary:          summary,
		Actor:            actor,
	})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, wiki.ErrDeleted) {
		if terr := s.writeTombstone(ctx, tenant, slug, "archived"); terr != nil {
			return false, terr
		}
		return false, nil
	}
	if errors.Is(err, wiki.ErrConflict) || db.IsUniqueViolationErr(err) {
		return false, nil
	}
	return false, err
}

func (s *Store) lookupTombstone(ctx context.Context, norm string) (string, string, bool) {
	if s == nil || s.db == nil {
		return "", "", false
	}
	tenant := wiki.TenantFromContext(ctx)
	var slug, title string
	err := func() error {
		v, err := sqlcQueries(s.db).StoreIndexLookupTombstoneArgs(ctx, tenant, norm)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&slug, v.Slug); err != nil {
			return err
		}
		if err = sqlcAssign(&title, v.Slug_2); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false
	}
	if err != nil {
		if !db.IsUndefinedColumnErr(err) {
			slog.Warn("topic tombstone lookup", "alias", norm, "error", err)
		}
		return "", "", false
	}
	if _, err := s.db.Queries(ctx).UpsertTopic(ctx, &db.UpsertTopicParams{
		TenantID: tenant, Slug: slug, Title: title, Origin: OriginSystem,
	}); err != nil {
		slog.Warn("restore tombstoned topic", "slug", slug, "error", err)
	}
	return slug, title, true
}

// Channel count is a channel row when the video has one, otherwise the uploader.
func tagUpsertSQL(oneSlug bool) string {
	inner := "cwt.tenant_id = $1"
	outer := "t.tenant_id = $1"
	if oneSlug {
		inner += " AND cwt.topic_slug = $2"
		outer += " AND t.slug = $2"
	} else {
		// ON CONFLICT still locks unchanged rows. Skip those before the full
		// sweep reaches INSERT, retaining the conflict guard for concurrent edits.
		outer += ` AND NOT EXISTS (
    SELECT 1 FROM topic_tag_summary prev
    WHERE prev.tenant_id = t.tenant_id AND prev.slug = t.slug
      AND prev.title = t.title
      AND prev.moment_count = COALESCE(agg.moment_count, 0)
      AND prev.channel_count = COALESCE(agg.channel_count, 0)
      AND prev.last_moment_at IS NOT DISTINCT FROM agg.last_moment_at
)`
	}
	return `
INSERT INTO topic_tags (tenant_id, slug, title, moment_count, channel_count, last_moment_at, updated_at)
SELECT t.tenant_id, t.slug, t.title,
       COALESCE(agg.moment_count, 0),
       COALESCE(agg.channel_count, 0),
       agg.last_moment_at,
       NOW()
FROM topics t
LEFT JOIN (
    SELECT cwt.tenant_id, cwt.topic_slug,
           count(*)::int AS moment_count,
           count(DISTINCT COALESCE(v.channel_row_id::text, NULLIF(lower(btrim(v.uploader)), '')))
               FILTER (WHERE v.channel_row_id IS NOT NULL OR btrim(coalesce(v.uploader, '')) <> '')::int AS channel_count,
           max(v.upload_date::timestamptz) AS last_moment_at
    FROM context_window_topics cwt
    JOIN context_windows cw ON cw.id = cwt.window_id AND NOT cw.stale AND cw.kind = 'window'
    JOIN videos v ON v.id = cw.video_id AND v.tenant_id = cwt.tenant_id
    WHERE ` + inner + `
    GROUP BY cwt.tenant_id, cwt.topic_slug
) agg ON agg.tenant_id = t.tenant_id AND agg.topic_slug = t.slug
WHERE ` + outer + `
ON CONFLICT (tenant_id, slug) DO UPDATE SET
    title = EXCLUDED.title,
    moment_count = EXCLUDED.moment_count,
    channel_count = EXCLUDED.channel_count,
    last_moment_at = EXCLUDED.last_moment_at,
    updated_at = NOW()
WHERE topic_tags.title IS DISTINCT FROM EXCLUDED.title
   OR topic_tags.moment_count IS DISTINCT FROM EXCLUDED.moment_count
   OR topic_tags.channel_count IS DISTINCT FROM EXCLUDED.channel_count
   OR topic_tags.last_moment_at IS DISTINCT FROM EXCLUDED.last_moment_at`
}
