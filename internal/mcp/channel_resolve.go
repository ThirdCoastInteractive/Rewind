package mcp

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/channelid"
	"thirdcoast.systems/rewind/internal/db"
)

var (
	errChannelRequired = fmt.Errorf("channel id or uploader required")
	errChannelNotFound = fmt.Errorf("channel not found")
)

// resolveChannel is one archived channel considered by list_channel_videos.
type resolveChannel struct {
	ID         string
	Name       string
	Handle     string
	Platform   string
	Uploader   string
	Trigram    float64
	UploaderCI bool
}

type uploaderHit struct {
	ChannelID string
	Uploader  string
	Name      string
	Handle    string
	Platform  string
}

type channelPick struct {
	Winner  *resolveChannel
	Matches []resolveChannel
}

// channelResolveView is the display name and handle for a channel row.
// Kick and Twitch identity keys count as handles even without an @ prefix.
func channelResolveView(platform, uploader, identityKey, canonicalURL string) (name, handle string) {
	presented := channelid.Present(platform, uploader, identityKey, canonicalURL)
	name = presented.Name
	if name == "" {
		name = strings.TrimSpace(uploader)
	}
	handle = presented.Handle
	if handle == "" {
		switch strings.ToLower(strings.TrimSpace(platform)) {
		case "kick", "twitch":
			key := strings.TrimPrefix(strings.TrimSpace(identityKey), "@")
			if key != "" && !strings.ContainsAny(key, " /\\") && !strings.Contains(key, "://") {
				handle = "@" + key
			}
		}
	}
	return name, handle
}

func normalizeHandle(raw string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
}

func exactChannelName(query string, c resolveChannel) bool {
	q := strings.TrimSpace(query)
	if q == "" {
		return false
	}
	return q == strings.TrimSpace(c.Name) || q == strings.TrimSpace(c.Uploader)
}

func exactChannelHandle(query string, c resolveChannel) bool {
	q := normalizeHandle(query)
	h := normalizeHandle(c.Handle)
	return q != "" && h != "" && q == h
}

// pickChannel resolves a non-id query. The first tier with any hit wins.
// Several hits at that tier are matches, except fuzzy, which keeps the closest
// and returns matches only when the top score ties.
func pickChannel(query string, channels []resolveChannel, hits []uploaderHit) channelPick {
	if names := filterChannels(channels, func(c resolveChannel) bool { return exactChannelName(query, c) }); len(names) > 0 {
		return oneOrMany(names)
	}
	if handles := filterChannels(channels, func(c resolveChannel) bool { return exactChannelHandle(query, c) }); len(handles) > 0 {
		return oneOrMany(handles)
	}
	if ci := uploaderCICandidates(query, hits); len(ci) > 0 {
		return oneOrMany(ci)
	}
	return pickFuzzy(query, channels)
}

func filterChannels(channels []resolveChannel, keep func(resolveChannel) bool) []resolveChannel {
	var out []resolveChannel
	seen := map[string]bool{}
	for _, c := range channels {
		if !keep(c) {
			continue
		}
		key := c.ID
		if key == "" {
			key = c.Platform + "\n" + c.Name + "\n" + c.Handle
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

func uploaderCICandidates(query string, hits []uploaderHit) []resolveChannel {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	byID := map[string]resolveChannel{}
	var bare *resolveChannel
	for _, hit := range hits {
		if !strings.EqualFold(strings.TrimSpace(hit.Uploader), q) {
			continue
		}
		if hit.ChannelID == "" {
			if bare == nil {
				bare = &resolveChannel{Name: hit.Uploader, Uploader: hit.Uploader, UploaderCI: true}
			}
			continue
		}
		name := hit.Name
		if name == "" {
			name = hit.Uploader
		}
		byID[hit.ChannelID] = resolveChannel{
			ID: hit.ChannelID, Name: name, Handle: hit.Handle, Platform: hit.Platform, Uploader: hit.Uploader,
		}
	}
	if len(byID) > 0 {
		out := make([]resolveChannel, 0, len(byID))
		for _, c := range byID {
			out = append(out, c)
		}
		return out
	}
	if bare != nil {
		return []resolveChannel{*bare}
	}
	return nil
}

func pickFuzzy(query string, channels []resolveChannel) channelPick {
	type scored struct {
		c        resolveChannel
		contains bool
		score    float64
	}
	var hits []scored
	for _, c := range channels {
		contains, score := channelFuzzyRank(query, c)
		if !contains && score < 0.3 {
			continue
		}
		hits = append(hits, scored{c: c, contains: contains, score: score})
	}
	if len(hits) == 0 {
		return channelPick{}
	}
	preferContains := false
	for _, hit := range hits {
		if hit.contains {
			preferContains = true
			break
		}
	}
	if preferContains {
		filtered := hits[:0]
		for _, hit := range hits {
			if hit.contains {
				filtered = append(filtered, hit)
			}
		}
		hits = filtered
	}
	best := hits[0].score
	for _, hit := range hits[1:] {
		if hit.score > best {
			best = hit.score
		}
	}
	var top []resolveChannel
	seen := map[string]bool{}
	for _, hit := range hits {
		if math.Abs(hit.score-best) > 1e-6 {
			continue
		}
		key := hit.c.ID
		if key == "" {
			key = hit.c.Platform + "\n" + hit.c.Name
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		top = append(top, hit.c)
	}
	return oneOrMany(top)
}

func channelFuzzyRank(query string, c resolveChannel) (contains bool, score float64) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false, 0
	}
	score = c.Trigram
	for _, field := range []string{c.Name, c.Uploader, strings.TrimPrefix(c.Handle, "@")} {
		field = strings.ToLower(strings.TrimSpace(field))
		if field == "" {
			continue
		}
		if strings.Contains(field, q) {
			contains = true
		}
		if s := trigramDice(q, field); s > score {
			score = s
		}
	}
	return contains, score
}

func trigramDice(a, b string) float64 {
	ta := charTrigrams(a)
	tb := charTrigrams(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	totalA, totalB := 0, 0
	for gram, n := range ta {
		totalA += n
		if m := tb[gram]; m < n {
			inter += m
		} else {
			inter += n
		}
	}
	for _, n := range tb {
		totalB += n
	}
	if totalA+totalB == 0 {
		return 0
	}
	return 2 * float64(inter) / float64(totalA+totalB)
}

func charTrigrams(s string) map[string]int {
	runes := []rune(s)
	out := map[string]int{}
	if len(runes) < 3 {
		return out
	}
	for i := 0; i+3 <= len(runes); i++ {
		out[string(runes[i:i+3])]++
	}
	return out
}

func oneOrMany(rows []resolveChannel) channelPick {
	if len(rows) == 0 {
		return channelPick{}
	}
	rows = append([]resolveChannel(nil), rows...)
	sortResolveChannels(rows)
	if len(rows) == 1 {
		winner := rows[0]
		return channelPick{Winner: &winner}
	}
	return channelPick{Matches: rows}
}

func sortResolveChannels(rows []resolveChannel) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ID != rows[j].ID {
			return rows[i].ID < rows[j].ID
		}
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].Platform < rows[j].Platform
	})
}

func channelMatchJSON(rows []resolveChannel) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, c := range rows {
		out = append(out, map[string]any{
			"id":       c.ID,
			"name":     c.Name,
			"handle":   c.Handle,
			"platform": c.Platform,
		})
	}
	return out
}

func loadChannelPick(ctx context.Context, q *db.Queries, query string) (channelPick, error) {
	rows, err := q.SearchChannelsForResolve(ctx, query)
	if err != nil {
		return channelPick{}, err
	}
	channels := make([]resolveChannel, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		if row == nil || !row.ID.Valid {
			continue
		}
		id := uuidString(row.ID)
		if seen[id] {
			continue
		}
		seen[id] = true
		name, handle := channelResolveView(row.Platform, row.Uploader, row.IdentityKey, row.CanonicalURL)
		channels = append(channels, resolveChannel{
			ID: id, Platform: row.Platform, Name: name, Handle: handle, Uploader: row.Uploader, Trigram: row.Similarity,
		})
	}
	videoRows, err := q.ListVideoUploaderChannelsCI(ctx, query)
	if err != nil {
		return channelPick{}, err
	}
	hits := make([]uploaderHit, 0, len(videoRows))
	for _, row := range videoRows {
		if row == nil {
			continue
		}
		name, handle := channelResolveView(row.Platform, row.Uploader, row.IdentityKey, row.CanonicalURL)
		if strings.TrimSpace(name) == "" {
			name = row.VideoUploader
		}
		id := ""
		if row.ChannelRowID.Valid {
			id = uuidString(row.ChannelRowID)
		}
		hits = append(hits, uploaderHit{
			ChannelID: id, Uploader: row.VideoUploader, Name: name, Handle: handle, Platform: row.Platform,
		})
	}
	return pickChannel(query, channels, hits), nil
}

func resolveChannelForList(ctx context.Context, q *db.Queries, raw string) (*resolvedChannel, []map[string]any, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil, false, errChannelRequired
	}
	if _, err := parseUUID(raw); err == nil {
		resolved, err := lookupChannel(ctx, q, raw)
		return resolved, nil, false, err
	}
	pick, err := loadChannelPick(ctx, q, raw)
	if err != nil {
		return nil, nil, false, err
	}
	if len(pick.Matches) > 0 {
		return nil, channelMatchJSON(pick.Matches), false, nil
	}
	if pick.Winner == nil {
		return nil, nil, false, errChannelNotFound
	}
	if pick.Winner.ID == "" {
		name := strings.TrimSpace(pick.Winner.Uploader)
		if name == "" {
			name = strings.TrimSpace(pick.Winner.Name)
		}
		return &resolvedChannel{Overview: &db.GetChannelOverviewRow{Uploader: name}}, nil, true, nil
	}
	id, err := parseUUID(pick.Winner.ID)
	if err != nil {
		return nil, nil, false, err
	}
	resolved, err := channelFromID(ctx, q, id)
	return resolved, nil, false, err
}

func channelFromID(ctx context.Context, q *db.Queries, id pgtype.UUID) (*resolvedChannel, error) {
	ch, err := q.GetChannel(ctx, id)
	if err != nil || ch == nil {
		return nil, errChannelNotFound
	}
	ov, _ := q.GetChannelOverview(ctx, ch.Uploader)
	return &resolvedChannel{Row: ch, Overview: ov}, nil
}
