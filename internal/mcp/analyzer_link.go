package mcp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/db"
)

func init() {
	searchChannelFn = searchCreatorChannels
}

// searchCreatorChannels runs analyzer search across every channel of the creator.
// A channel with no creator searches that channel alone.
func searchCreatorChannels(ctx context.Context, dbc *db.DatabaseConnection, req channelSearchRequest) (any, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("analyzer search is not linked")
	}
	ids, err := creatorSearchChannels(ctx, dbc.Queries(ctx), req)
	if err != nil {
		return nil, err
	}
	layers, err := mcpLayers(req.Layers)
	if err != nil {
		return nil, err
	}
	from, err := mcpDate(req.DateFrom)
	if err != nil {
		return nil, err
	}
	to, err := mcpDate(req.DateTo)
	if err != nil {
		return nil, err
	}
	res, err := analyzer.Search(ctx, dbc, analyzer.Request{
		ChannelIDs:   ids,
		Layers:       layers,
		From:         from,
		To:           to,
		Formats:      mcpFormats(req.Formats),
		Availability: mcpClean(req.Availability),
	})
	if errors.Is(err, analyzer.ErrEmptyQuery) {
		return map[string]any{"hits": []any{}, "matched": 0, "partial": false}, nil
	}
	if err != nil {
		return nil, err
	}
	return mapSearch(res), nil
}

func creatorSearchChannels(ctx context.Context, q *db.Queries, req channelSearchRequest) ([]pgtype.UUID, error) {
	if req.ChannelID != "" {
		var id pgtype.UUID
		if err := id.Scan(req.ChannelID); err == nil && id.Valid {
			ch, err := q.GetChannel(ctx, id)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil, errors.New("channel not found")
				}
				return nil, err
			}
			return channelsForCreator(ctx, q, ch)
		}
	}
	if strings.TrimSpace(req.Name) == "" {
		return nil, errors.New("channel name or channel id is required")
	}
	overview, err := q.GetChannelOverview(ctx, strings.TrimSpace(req.Name))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("channel not found")
		}
		return nil, err
	}
	ch := channelFromOverview(ctx, q, overview)
	if ch == nil {
		return nil, errors.New("channel not found")
	}
	return channelsForCreator(ctx, q, ch)
}

func channelsForCreator(ctx context.Context, q *db.Queries, ch *db.Channel) ([]pgtype.UUID, error) {
	if ch == nil || !ch.ID.Valid {
		return nil, errors.New("channel not found")
	}
	if !ch.CreatorID.Valid {
		return []pgtype.UUID{ch.ID}, nil
	}
	list, err := q.ListChannelsByCreator(ctx, ch.CreatorID)
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, 0, len(list))
	for _, item := range list {
		if item != nil && item.ID.Valid {
			ids = append(ids, item.ID)
		}
	}
	if len(ids) == 0 {
		return []pgtype.UUID{ch.ID}, nil
	}
	return ids, nil
}

func mcpLayers(in []channelSearchLayer) ([]analyzer.Layer, error) {
	groups := map[string]int{}
	next := 0
	var out []analyzer.Layer
	for _, layer := range in {
		scope := mcpScope(layer.Scope)
		if scope == "" {
			return nil, fmt.Errorf("unknown scope %q", layer.Scope)
		}
		label := strings.TrimSpace(layer.Group)
		g, ok := groups[label]
		if !ok {
			g = next
			groups[label] = g
			next++
		}
		if query := strings.TrimSpace(layer.Query); query != "" {
			out = append(out, analyzer.Layer{Group: g, Scope: scope, Query: query})
		}
		if exclude := strings.TrimSpace(layer.Exclude); exclude != "" {
			out = append(out, analyzer.Layer{Group: g, Scope: scope, Query: exclude, Exclude: true})
		}
	}
	return out, nil
}

func mcpScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", "spoken", "transcript", "transcripts":
		return "spoken"
	case "chat", "live chat", "live_chat":
		return "chat"
	case "title", "description", "tags":
		return strings.ToLower(strings.TrimSpace(scope))
	default:
		return ""
	}
}

func mcpDate(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return nil, fmt.Errorf("date %q", raw)
	}
	return &t, nil
}

func mcpFormats(in []string) []string {
	has := map[string]bool{}
	for _, raw := range in {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "video", "livestream", "short":
			has[strings.ToLower(strings.TrimSpace(raw))] = true
		}
	}
	if len(has) == 0 || len(has) >= 3 {
		return nil
	}
	var out []string
	for _, format := range []string{"video", "livestream", "short"} {
		if has[format] {
			out = append(out, format)
		}
	}
	return out
}

func mcpClean(in []string) []string {
	var out []string
	for _, raw := range in {
		raw = strings.TrimSpace(raw)
		if raw != "" {
			out = append(out, raw)
		}
	}
	return out
}

func mapSearch(res analyzer.Result) map[string]any {
	hits := make([]map[string]any, 0, len(res.Hits))
	for _, hit := range res.Hits {
		item := map[string]any{
			"title":   hit.Title,
			"format":  hit.Format,
			"media":   hit.Media,
			"scope":   hit.Scope,
			"snippet": hit.Snippet,
		}
		if hit.VideoID.Valid {
			item["video_id"] = hit.VideoID.String()
			if hit.Media == "file" {
				item["href"] = "/videos/" + hit.VideoID.String() + "?t=" + strconv.FormatFloat(hit.StartSec, 'f', 3, 64)
			}
		}
		if item["href"] == nil && hit.Src != "" {
			item["href"] = hit.Src
		}
		if !hit.Upload.IsZero() {
			item["upload_date"] = hit.Upload.Format("2006-01-02")
		}
		hits = append(hits, item)
	}
	return map[string]any{"hits": hits, "matched": res.Matched, "partial": res.Partial}
}
