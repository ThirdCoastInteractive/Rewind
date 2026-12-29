package db

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	transcriptCacheTTL      = time.Minute
	transcriptCacheEntries  = 64
	transcriptCacheMaxBytes = 256 << 10
)

type transcriptKey struct {
	tenant pgtype.UUID
	query  string
}

type transcriptEntry struct {
	revision string
	hits     []byte // Immutable JSON triples of video ID, score and winning transcript ID.
	expires  time.Time
}

type transcriptCache struct {
	mu      sync.Mutex
	entries map[transcriptKey]transcriptEntry
}

func (c *transcriptCache) get(key transcriptKey, revision string, now time.Time) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || e.revision != revision || !now.Before(e.expires) {
		return nil, false
	}
	return e.hits, true
}

func (c *transcriptCache) put(key transcriptKey, revision string, hits []byte, now time.Time) {
	if len(key.query) > 4096 || len(hits) > transcriptCacheMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[transcriptKey]transcriptEntry)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= transcriptCacheEntries {
		var oldest transcriptKey
		var firstExpiry time.Time
		for k, e := range c.entries {
			if firstExpiry.IsZero() || e.expires.Before(firstExpiry) {
				oldest, firstExpiry = k, e.expires
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = transcriptEntry{revision, hits, now.Add(transcriptCacheTTL)}
}

// A result set is immutable after insertion. Only reuse it in a snapshot
// with the same database revision and a key that includes the user, tenant,
// membership scope, filters, and ordering.
type libraryEntry[T any] struct {
	value    T
	revision string
	expires  time.Time
}
type libraryCache[T any] struct {
	mu      sync.Mutex
	entries map[string]libraryEntry[T]
}

func (c *libraryCache[T]) get(key, revision string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || e.revision != revision || !time.Now().Before(e.expires) {
		var zero T
		return zero, false
	}
	return e.value, true
}
func (c *libraryCache[T]) put(key, revision string, value T) {
	if len(key) > 8192 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]libraryEntry[T])
	}
	if len(c.entries) >= 64 {
		var oldest string
		var expiry time.Time
		for k, e := range c.entries {
			if expiry.IsZero() || e.expires.Before(expiry) {
				oldest, expiry = k, e.expires
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = libraryEntry[T]{value, revision, time.Now().Add(time.Minute)}
}

// Keep the cost of filling an ordered cache entry bounded even on very
// large libraries. Above this threshold fetch the requested range directly.
const maxLibraryMatches int32 = 4096

type LibraryPageOptions struct {
	// Ready filters the first ReadyLimit matches inside the read snapshot.
	Ready      func(context.Context, *Queries, []*ListLibraryMatchesRow) ([]*ListLibraryMatchesRow, error)
	ReadyLimit int32
	// OnCards is called only for uncached transcript excerpts.
	OnCards func([]*ListVideosPaginatedRow) error
}

// Only ordering, inclusion and excerpt inputs need to invalidate a page.
// Card details (including clip counts and saved state) are always fetched live.
func (p *ListVideosPaginatedParams) dependencies(ready bool) []string {
	deps := []string{"videos"}
	if p.MineUserID.Valid {
		deps = append(deps, "user_videos")
	}
	if p.CreatorID.Valid {
		deps = append(deps, "channels", "video_shows")
	}
	if len(p.TagIds) > 0 {
		deps = append(deps, "video_tags")
	}
	sort, _ := p.SortOrder.(string)
	if (p.HasClips != nil && *p.HasClips) || sort == "most-clips" || sort == "recently-clipped" {
		deps = append(deps, "clips")
	}
	if (p.HasMarkers != nil && *p.HasMarkers) || sort == "most-markers" || sort == "recently-marked" {
		deps = append(deps, "markers")
	}
	if len(p.RequiredAssets) > 0 {
		deps = append(deps, "assets")
	}
	// Mixed field clauses can search chapters and transcripts regardless of source.
	mixed := len(p.FieldClauses) > 2
	searches := func(source string) bool { return p.Tsquery != nil && (p.SearchIn == nil || *p.SearchIn == source) }
	if ready || mixed || searches("chapter") || slices.Contains(p.RequiredAssets, "context") {
		deps = append(deps, "context_windows")
	}
	if ready || mixed || searches("transcript") || slices.Contains(p.RequiredAssets, "transcript") {
		deps = append(deps, "video_transcripts")
	}
	if searches("comments") {
		deps = append(deps, "video_comments")
	}
	if ready {
		deps = append(deps, "library_transcript_summary", "video_processing_deadzones")
	}
	return deps
}

func (db *DatabaseConnection) ListLibraryVideos(ctx context.Context, p *ListVideosPaginatedParams) ([]*ListVideosPaginatedRow, error) {
	return db.LibraryPage(ctx, p, LibraryPageOptions{})
}

func (db *DatabaseConnection) LibraryPage(ctx context.Context, p *ListVideosPaginatedParams, opt LibraryPageOptions) ([]*ListVideosPaginatedRow, error) {
	if !p.TenantID.Valid || p.PageLimit <= 0 {
		return db.Queries(ctx).ListVideosPaginated(ctx, p)
	}
	params := *p
	params.PageOffset, params.PageLimit = 0, 0
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	key := string(encoded) + ":" + strconv.Itoa(int(opt.ReadyLimit))
	pageKey := key + ":" + strconv.Itoa(int(p.PageOffset)) + ":" + strconv.Itoa(int(p.PageLimit))
	var rows []*ListVideosPaginatedRow
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err = pgx.BeginTxFunc(ctx, db.Pool, opts, func(tx pgx.Tx) error {
		q := New(tx)
		searchTranscript := p.SearchIn != nil && *p.SearchIn == "transcript" && p.Tsquery != nil && *p.Tsquery != ""
		if err := q.UseLibrarySearchPlan(ctx, searchTranscript); err != nil {
			return err
		}
		revision, err := q.LibraryPageRevision(ctx, p.dependencies(opt.Ready != nil))
		if err != nil {
			return err
		}
		hits, cached := db.pageMatches.get(key, revision)
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.Bool("search.page_hit", cached))
		offset := max(0, int(p.PageOffset))
		var total int64
		if !cached {
			args := p.matches()
			args.PageOffset = 0
			args.PageLimit = maxLibraryMatches
			if opt.Ready != nil {
				args.PageLimit = opt.ReadyLimit
			}
			if searchTranscript {
				args.TranscriptHits, err = db.transcriptHits(ctx, q, transcriptKey{p.TenantID, *p.Tsquery})
				if err != nil {
					return err
				}
			}
			hits, err = q.ListLibraryMatches(ctx, args)
			if err != nil {
				return err
			}
			if opt.Ready != nil {
				hits, err = opt.Ready(ctx, q, hits)
				if err != nil {
					return err
				}
			}
			if opt.Ready == nil && len(hits) > 0 && hits[0].TotalCount > int64(len(hits)) {
				total = hits[0].TotalCount
				if offset+int(p.PageLimit) > len(hits) {
					args.PageOffset, args.PageLimit = p.PageOffset, p.PageLimit
					hits, err = q.ListLibraryMatches(ctx, args)
					if err != nil {
						return err
					}
					offset = 0
				}
			} else {
				db.pageMatches.put(key, revision, hits)
			}
		}
		if total == 0 {
			total = int64(len(hits))
		}
		if offset >= len(hits) {
			return nil
		}
		page := hits[offset:min(len(hits), offset+int(p.PageLimit))]
		cardParams := *p
		excerpts, warm := db.pageExcerpts.get(pageKey, revision)
		span.SetAttributes(attribute.Bool("search.excerpt_hit", warm))
		transcript := searchTranscript && p.Query != nil && (p.DeferTranscriptSnippets == nil || !*p.DeferTranscriptSnippets)
		if warm {
			cardParams.Tsquery = nil
		} else if transcript {
			cardParams.DeferTranscriptSnippets = &transcript
		}
		rows, err = q.cards(ctx, &cardParams, page, total)
		if err != nil || len(rows) == 0 {
			return err
		}
		if warm {
			for _, row := range rows {
				row.SearchMatchSnippet = excerpts[row.ID]
			}
			return nil
		}
		if transcript {
			if opt.OnCards != nil {
				if err := opt.OnCards(rows); err != nil {
					return err
				}
			}
			ids := make([]pgtype.UUID, 0, len(page))
			videos := make(map[pgtype.UUID]pgtype.UUID, len(page))
			for _, match := range page {
				ids = append(ids, match.TranscriptID)
				videos[match.TranscriptID] = match.ID
			}
			snippets, err := q.ListMatchedTranscriptExcerpts(ctx, &ListMatchedTranscriptExcerptsParams{
				TranscriptIds: ids, Tsquery: *p.Tsquery, RawQuery: *p.Query,
			})
			if err != nil {
				return err
			}
			excerpts = make(map[pgtype.UUID]string, len(snippets))
			for _, snippet := range snippets {
				excerpts[videos[snippet.TranscriptID]] = snippet.Snippet
			}
			for _, row := range rows {
				row.SearchMatchSnippet = excerpts[row.ID]
			}
		} else if p.Tsquery != nil {
			excerpts = make(map[pgtype.UUID]string, len(rows))
			for _, row := range rows {
				excerpts[row.ID] = row.SearchMatchSnippet
			}
		}
		if excerpts != nil {
			size := 0
			for _, s := range excerpts {
				size += len(s)
			}
			if size <= transcriptCacheMaxBytes {
				db.pageExcerpts.put(pageKey, revision, excerpts)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (db *DatabaseConnection) transcriptHits(ctx context.Context, q *Queries, key transcriptKey) ([]byte, error) {
	revision, err := q.LibraryTranscriptRevision(ctx, key.tenant)
	if err != nil {
		return nil, err
	}
	hits, cached := db.transcriptCache.get(key, revision, time.Now())
	trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("search.cache_hit", cached))
	if !cached {
		hits, err = q.LibraryTranscriptHits(ctx, &LibraryTranscriptHitsParams{TenantID: key.tenant, Tsquery: key.query})
		if err != nil {
			return nil, err
		}
		db.transcriptCache.put(key, revision, hits, time.Now())
	}
	return hits, nil
}
