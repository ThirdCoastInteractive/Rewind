package db

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"
)

// Keep one input for web, MCP and other callers. Internal candidate IDs and
// scores are deliberately excluded from the public query parameters.
type ListVideosPaginatedParams struct {
	LibraryUserID           pgtype.UUID
	DeferTranscriptSnippets *bool

	Sources          []string
	FieldClauses     []byte
	RequiredAssets   []string
	Uploader         *string
	UploaderExcluded *bool
	ChannelID        *string
	CreatorID        pgtype.UUID
	ChannelRowID     pgtype.UUID
	DurationFilter   *string
	Tags             []string
	TagIds           []pgtype.UUID
	DateFrom         pgtype.Date
	DateType         *string
	DateTo           pgtype.Date
	HasClips         *bool
	HasMarkers       *bool
	TenantID         pgtype.UUID
	MineUserID       pgtype.UUID
	SortOrder        interface{}
	PageOffset       int32
	PageLimit        int32
	Tsquery          *string
	Query            *string
	SearchIn         *string
}
type ListVideosPaginatedRow = ListLibraryCardsRow

func (p *ListVideosPaginatedParams) matches() *ListLibraryMatchesParams {
	return &ListLibraryMatchesParams{
		Sources:          p.Sources,
		FieldClauses:     p.FieldClauses,
		RequiredAssets:   p.RequiredAssets,
		Uploader:         p.Uploader,
		UploaderExcluded: p.UploaderExcluded,
		ChannelID:        p.ChannelID,
		CreatorID:        p.CreatorID,
		ChannelRowID:     p.ChannelRowID,
		DurationFilter:   p.DurationFilter,
		Tags:             p.Tags,
		TagIds:           p.TagIds,
		DateFrom:         p.DateFrom,
		DateType:         p.DateType,
		DateTo:           p.DateTo,
		HasClips:         p.HasClips,
		HasMarkers:       p.HasMarkers,
		TenantID:         p.TenantID,
		MineUserID:       p.MineUserID,
		SortOrder:        p.SortOrder,
		PageOffset:       p.PageOffset,
		PageLimit:        p.PageLimit,
		Tsquery:          p.Tsquery,
		Query:            p.Query,
		SearchIn:         p.SearchIn,
	}
}

// Direct callers, including callers already inside a transaction, bypass
// the shared cache. Only hydrate the page that survives the filters.
func (q *Queries) ListVideosPaginated(ctx context.Context, p *ListVideosPaginatedParams) ([]*ListVideosPaginatedRow, error) {
	hits, err := q.ListLibraryMatches(ctx, p.matches())
	if err != nil || len(hits) == 0 {
		return nil, err
	}
	return q.cards(ctx, p, hits, hits[0].TotalCount)
}

func (q *Queries) cards(ctx context.Context, p *ListVideosPaginatedParams, hits []*ListLibraryMatchesRow, total int64) ([]*ListVideosPaginatedRow, error) {
	if len(hits) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(hits)
	if err != nil {
		return nil, err
	}
	return q.ListLibraryCards(ctx, &ListLibraryCardsParams{
		TenantID: p.TenantID, MineUserID: p.MineUserID, LibraryUserID: p.LibraryUserID, Matches: data, ResultCount: total,
		Query: p.Query, SearchIn: p.SearchIn, Tsquery: p.Tsquery, DeferTranscriptSnippets: p.DeferTranscriptSnippets,
	})
}
