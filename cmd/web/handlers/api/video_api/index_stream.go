package video_api

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

func paginationFor(rows []*db.ListVideosPaginatedRow, page, pageSize int) components.Pagination {
	var total int64
	if len(rows) > 0 {
		total = rows[0].TotalCount
	}
	if pageSize < 1 {
		pageSize = 24
	}
	totalPages := int((total + int64(pageSize) - 1) / int64(pageSize))
	if totalPages < 1 {
		totalPages = 1
	}
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	return components.Pagination{
		CurrentPage: page,
		TotalPages:  totalPages,
		TotalItems:  int(total),
		PageSize:    pageSize,
		HasPrev:     page > 1,
		HasNext:     page < totalPages,
	}
}

func patchSearchSettled(sse *datastar.ServerSentEventGenerator, pagination components.Pagination, original int) error {
	values := map[string]any{"searching": false, "videoSearchHint": "", "videoResultCount": pagination.TotalItems}
	if pagination.CurrentPage != original {
		values["page"] = pagination.CurrentPage
	}
	payload, _ := json.Marshal(values)
	return sse.PatchSignals(payload)
}

// patchCatalog writes metadata suggestions. ctx belongs to the catalog request,
// so a disconnect cancels the query instead of leaving it running.
func patchCatalog(ctx context.Context, dbc *db.DatabaseConnection, sse *datastar.ServerSentEventGenerator, tsquery string, fieldCount int, requiredAssets []string, creatorID, channelRowID pgtype.UUID) error {
	catalog := []*db.ListCatalogCandidatesRow{}
	if tsquery != "" && fieldCount == 0 && len(requiredAssets) == 0 {
		rows, err := dbc.Queries(ctx).ListCatalogCandidates(ctx, &db.ListCatalogCandidatesParams{
			Tsquery: nullableString(tsquery), LibraryOnly: nullableBool(true), TenantID: db.OSSTenant(), CreatorID: creatorID, ChannelRowID: channelRowID, PageLimit: 25,
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.Error("failed to fetch catalog candidates", "error", err)
		} else {
			catalog = rows
		}
	}
	return sse.PatchElementTempl(templates.CatalogCandidates(catalog))
}

const readyClipScanCap = 2000

func withReadyClipAssets(required []string) []string {
	out := append([]string{}, required...)
	has := map[string]bool{}
	for _, name := range out {
		has[name] = true
	}
	for _, name := range []string{"transcript", "context"} {
		if !has[name] {
			out = append(out, name)
		}
	}
	return out
}

func readyClipMatches(ctx context.Context, q *db.Queries, rows []*db.ListLibraryMatchesRow) ([]*db.ListLibraryMatchesRow, error) {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		if row != nil && row.ID.Valid {
			ids = append(ids, row.ID)
		}
	}
	keep := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return nil, nil
	}
	transcripts, err := q.ListLibraryTranscriptSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	windows, err := q.ListLibraryCoverageSpans(ctx, ids)
	if err != nil {
		return nil, err
	}
	spans := map[uuid.UUID][]contextwindow.Span{}
	zones, err := q.ListProcessingDeadzonesForVideos(ctx, ids)
	if err != nil {
		return nil, err
	}
	skipped := map[uuid.UUID][]contextwindow.Span{}
	for _, zone := range zones {
		key := uuid.UUID(zone.VideoID.Bytes)
		skipped[key] = append(skipped[key], contextwindow.Span{Start: zone.StartSeconds, End: zone.EndSeconds})
	}
	for _, row := range windows {
		key := uuid.UUID(row.VideoID.Bytes)
		spans[key] = append(spans[key], contextwindow.Span{Start: row.StartTs, End: row.EndTs})
	}
	for _, tr := range transcripts {
		key := uuid.UUID(tr.VideoID.Bytes)
		if tr.HasSpeech == nil || tr.CueEnd == nil {
			keep[key] = clipReadyTranscript(tr.UnsummarizedText, tr.UnsummarizedCues, tr.Coverage, spans[key], skipped[key]...)
			continue
		}
		keep[key] = *tr.HasSpeech && contextwindow.MeasureFromCueEnd(*tr.CueEnd, tr.Coverage, spans[key], skipped[key]).Ready
	}
	ready := rows[:0]
	for _, row := range rows {
		if keep[uuid.UUID(row.ID.Bytes)] {
			ready = append(ready, row)
		}
	}
	return ready, nil
}

// clipReadyTranscript matches get_video_readiness for this grid: the transcript
// has speech, and context windows cover at least 95% of the eligible timeline.
func clipReadyTranscript(text string, cues, coverage []byte, windows []contextwindow.Span, skipped ...contextwindow.Span) bool {
	if !captions.TranscriptHasSpeech(text, cues) {
		return false
	}
	return contextwindow.MeasureExcluding(cues, coverage, windows, skipped).Ready
}
