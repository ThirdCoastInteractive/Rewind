package comments

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"thirdcoast.systems/rewind/pkg/utils/commentfmt"
)

// LiveChatSource is the commenters.source for YouTube live-chat replay rows.
// It is distinct from the video's canonical host so the same channel UC is a
// different commenter when they wrote a video comment vs chat.
const LiveChatSource = "youtube.com/live_chat"

// KickLiveChatSource is the commenters.source for Kick chat replay rows.
const KickLiveChatSource = "kick.com/live_chat"

// TwitchLiveChatSource is the commenters.source for Twitch chat replay rows.
const TwitchLiveChatSource = "twitch.tv/live_chat"

// LiveChatSourceIn is the SQL literal list of every live-chat comment source.
const LiveChatSourceIn = `'youtube.com/live_chat', 'kick.com/live_chat', 'twitch.tv/live_chat'`

// LiveChatToComments converts a yt-dlp live_chat.json payload (NDJSON, array,
// or a single replay object) into yt-dlp-shaped comment objects.
func LiveChatToComments(raw []byte) []map[string]any {
	_, rows := ParseLiveChat(raw)
	return rows
}

// ParseLiveChat returns the commenter source and the normalized rows.
// YouTube keeps its renderer walk. Kick and Twitch lines are the message
// objects yt-dlp writes, one JSON value per line, with time_in_seconds set.
func ParseLiveChat(raw []byte) (string, []map[string]any) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", nil
	}
	var objs []json.RawMessage
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &objs); err != nil {
			return "", nil
		}
	} else {
		for _, line := range bytes.Split(raw, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			objs = append(objs, json.RawMessage(line))
		}
	}
	out := make([]map[string]any, 0)
	seen := map[string]bool{}
	source := ""
	for _, obj := range objs {
		var top map[string]any
		_ = json.Unmarshal(obj, &top)
		rows := liveChatRows(obj, top)
		if len(rows) == 0 {
			continue
		}
		if source == "" {
			source = liveChatRowSource(top, rows)
		}
		for _, c := range rows {
			id, _ := c["id"].(string)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, c)
		}
	}
	return source, out
}

func liveChatRows(obj json.RawMessage, top map[string]any) []map[string]any {
	if c := kickChatComment(top); c != nil {
		return []map[string]any{c}
	}
	if c := twitchChatComment(top); c != nil {
		return []map[string]any{c}
	}
	return extractLiveChatComments(obj)
}

func liveChatRowSource(top map[string]any, rows []map[string]any) string {
	if kickChatComment(top) != nil {
		return KickLiveChatSource
	}
	if twitchChatComment(top) != nil {
		return TwitchLiveChatSource
	}
	if len(rows) > 0 {
		return LiveChatSource
	}
	return ""
}

func extractLiveChatComments(raw json.RawMessage) []map[string]any {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	var out []map[string]any
	walkLiveChat(env, &out)
	return out
}

func walkLiveChat(v any, out *[]map[string]any) {
	switch t := v.(type) {
	case map[string]any:
		if c := liveChatComment(t); c != nil {
			*out = append(*out, c)
			return
		}
		for _, child := range t {
			walkLiveChat(child, out)
		}
	case []any:
		for _, child := range t {
			walkLiveChat(child, out)
		}
	}
}

// Paid YouTube chat renderers. Ticker copies of the same id are dropped by
// LiveChatToComments, so a Super Chat pinned across the top is stored once.
var liveChatPaidRenderers = []struct {
	key  string
	kind string
}{
	{"liveChatPaidMessageRenderer", "super_chat"},
	{"liveChatPaidStickerRenderer", "super_sticker"},
	{"liveChatMembershipItemRenderer", "membership"},
	{"liveChatSponsorshipsGiftPurchaseAnnouncementRenderer", "membership_gift"},
	{"liveChatSponsorshipsGiftRedemptionAnnouncementRenderer", "membership_gift"},
}

func liveChatComment(m map[string]any) map[string]any {
	kind := "message"
	renderer, _ := m["liveChatTextMessageRenderer"].(map[string]any)
	if renderer == nil {
		for _, paid := range liveChatPaidRenderers {
			if r, ok := m[paid.key].(map[string]any); ok {
				renderer = r
				kind = paid.kind
				break
			}
		}
	}
	if renderer == nil {
		return nil
	}
	id, _ := renderer["id"].(string)
	authorID, _ := renderer["authorExternalChannelId"].(string)
	if id == "" || strings.TrimSpace(authorID) == "" {
		return nil
	}
	author := liveChatRunsText(renderer["authorName"])
	amount := strings.TrimSpace(liveChatRunsText(renderer["purchaseAmountText"]))
	text := liveChatVisibleText(kind, liveChatRunsText(renderer["message"]), liveChatHeaderText(renderer), amount)
	var ts float64
	switch v := renderer["timestampUsec"].(type) {
	case string:
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			ts = n / 1e6
		}
	case float64:
		ts = v / 1e6
	}
	out := map[string]any{
		"id":         id,
		"parent":     "root",
		"text":       text,
		"author":     author,
		"author_id":  authorID,
		"author_url": "https://www.youtube.com/channel/" + authorID,
		"timestamp":  ts,
		"kind":       kind,
	}
	if amount != "" {
		out["amount_text"] = amount
	}
	return out
}

func liveChatVisibleText(kind, message, header, amount string) string {
	text := strings.TrimSpace(message)
	if text == "" {
		text = strings.TrimSpace(header)
	}
	if text == "" {
		switch kind {
		case "super_sticker":
			text = "Super Sticker"
		case "membership":
			text = "New member"
		case "membership_gift":
			text = "Membership gift"
		}
	}
	if amount != "" && !strings.Contains(text, amount) {
		if text != "" {
			return amount + " · " + text
		}
		return amount
	}
	return text
}

func liveChatHeaderText(renderer map[string]any) string {
	if s := strings.TrimSpace(liveChatRunsText(renderer["headerPrimaryText"])); s != "" {
		return s
	}
	if s := strings.TrimSpace(liveChatRunsText(renderer["headerSubtext"])); s != "" {
		return s
	}
	header, _ := renderer["header"].(map[string]any)
	if header == nil {
		return ""
	}
	for _, v := range header {
		hm, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if s := strings.TrimSpace(liveChatRunsText(hm["primaryText"])); s != "" {
			return s
		}
	}
	return ""
}

func kickChatComment(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	sender, _ := m["sender"].(map[string]any)
	if sender == nil {
		return nil
	}
	if _, ok := m["created_at"]; !ok {
		return nil
	}
	if _, ok := m["content"]; !ok {
		return nil
	}
	id, _ := m["id"].(string)
	authorID := jsonScalarID(sender["id"])
	if authorID == "" {
		authorID = jsonScalarID(m["user_id"])
	}
	username, _ := sender["username"].(string)
	username = strings.TrimSpace(commentfmt.NormalizeEmotes(username))
	if id == "" || authorID == "" || username == "" {
		return nil
	}
	slug, _ := sender["slug"].(string)
	slug = strings.TrimSpace(slug)
	if slug == "" {
		slug = username
	}
	kind, _ := m["type"].(string)
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "message"
	}
	text, _ := m["content"].(string)
	out := map[string]any{
		"id":         id,
		"parent":     "root",
		"text":       strings.TrimSpace(text),
		"author":     username,
		"author_id":  authorID,
		"author_url": "https://kick.com/" + slug,
		"timestamp":  unixSeconds(m["created_at"]),
		"kind":       kind,
	}
	if off, ok := jsonFloat(m["time_in_seconds"]); ok {
		out["time_in_seconds"] = off
	}
	return out
}

func twitchChatComment(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	if _, ok := m["contentOffsetSeconds"]; !ok {
		return nil
	}
	commenter, _ := m["commenter"].(map[string]any)
	if commenter == nil {
		return nil
	}
	id, _ := m["id"].(string)
	authorID := jsonScalarID(commenter["id"])
	login, _ := commenter["login"].(string)
	login = strings.TrimSpace(login)
	author, _ := commenter["displayName"].(string)
	author = strings.TrimSpace(author)
	if author == "" {
		author = login
	}
	if id == "" || authorID == "" || author == "" {
		return nil
	}
	out := map[string]any{
		"id":         id,
		"parent":     "root",
		"text":       twitchMessageText(m["message"]),
		"author":     author,
		"author_id":  authorID,
		"author_url": "https://www.twitch.tv/" + login,
		"timestamp":  unixSeconds(m["createdAt"]),
		"kind":       "message",
	}
	if login == "" {
		delete(out, "author_url")
	}
	if off, ok := jsonFloat(m["time_in_seconds"]); ok {
		out["time_in_seconds"] = off
	} else if off, ok := jsonFloat(m["contentOffsetSeconds"]); ok {
		out["time_in_seconds"] = off
	}
	return out
}

func twitchMessageText(v any) string {
	message, _ := v.(map[string]any)
	if message == nil {
		return ""
	}
	fragments, _ := message["fragments"].([]any)
	var b strings.Builder
	for _, fragment := range fragments {
		fm, _ := fragment.(map[string]any)
		if fm == nil {
			continue
		}
		if s, ok := fm["text"].(string); ok {
			b.WriteString(s)
		}
	}
	return strings.TrimSpace(b.String())
}

func jsonScalarID(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case json.Number:
		return t.String()
	default:
		return ""
	}
}

func jsonFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case json.Number:
		n, err := t.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func unixSeconds(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		t = strings.TrimSpace(t)
		if t == "" {
			return 0
		}
		if n, err := strconv.ParseFloat(t, 64); err == nil && !strings.ContainsAny(t, "-T:") {
			return n
		}
		if ts, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return float64(ts.UnixNano()) / 1e9
		}
	}
	return 0
}

func liveChatRunsText(v any) string {
	m, _ := v.(map[string]any)
	if m == nil {
		return ""
	}
	if s, ok := m["simpleText"].(string); ok {
		return s
	}
	runs, _ := m["runs"].([]any)
	var b strings.Builder
	for _, r := range runs {
		rm, _ := r.(map[string]any)
		if rm == nil {
			continue
		}
		if s, ok := rm["text"].(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}
