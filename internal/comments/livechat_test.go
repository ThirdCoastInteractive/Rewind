package comments

import (
	"testing"
	"time"
)

func TestLiveChatToCommentsExtractsAuthor(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"replayChatItemAction":{"actions":[{"addChatItemAction":{"item":{"liveChatTextMessageRenderer":{"id":"x1","authorExternalChannelId":"UCchat","authorName":{"simpleText":"Chatty"},"message":{"runs":[{"text":"raid "},{"text":"now"}]},"timestampUsec":"1700000000000000"}}}}]}}`)
	got := LiveChatToComments(raw)
	if len(got) != 1 {
		t.Fatalf("len=%d", len(got))
	}
	if got[0]["author_id"] != "UCchat" || got[0]["text"] != "raid now" {
		t.Fatalf("%#v", got[0])
	}
	if CommenterKey(got[0]["author_id"].(string), got[0]["author_url"].(string)) != "UCchat" {
		t.Fatal("commenter key")
	}
}

func TestLiveChatToCommentsNDJSON(t *testing.T) {
	t.Parallel()
	raw := []byte("{\"liveChatTextMessageRenderer\":{\"id\":\"a\",\"authorExternalChannelId\":\"UCone\",\"message\":{\"simpleText\":\"hi\"}}}\n{\"liveChatTextMessageRenderer\":{\"id\":\"b\",\"authorExternalChannelId\":\"UCtwo\",\"message\":{\"simpleText\":\"yo\"}}}\n")
	got := LiveChatToComments(raw)
	if len(got) != 2 {
		t.Fatalf("len=%d %#v", len(got), got)
	}
	if got[0]["kind"] != "message" || got[1]["kind"] != "message" {
		t.Fatalf("kind %#v %#v", got[0]["kind"], got[1]["kind"])
	}
}

func TestLiveChatToCommentsKeepsSuperChatAmount(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"liveChatPaidMessageRenderer":{"id":"paid1","authorExternalChannelId":"UCpaid","authorName":{"simpleText":"@TonsMoreCowbell"},"purchaseAmountText":{"simpleText":"$1.99"},"message":{"runs":[{"text":"Hey Jer are you rich or poor today? Pick one. "}]},"timestampUsec":"1790899261495595"}}`)
	got := LiveChatToComments(raw)
	if len(got) != 1 {
		t.Fatalf("len=%d", len(got))
	}
	if got[0]["kind"] != "super_chat" || got[0]["amount_text"] != "$1.99" {
		t.Fatalf("%#v", got[0])
	}
	if got[0]["text"] != "$1.99 · Hey Jer are you rich or poor today? Pick one." {
		t.Fatalf("text %q", got[0]["text"])
	}
}

func TestLiveChatToCommentsPaidStickerMembershipAndGift(t *testing.T) {
	t.Parallel()
	raw := []byte(`[
		{"liveChatPaidStickerRenderer":{"id":"sticker1","authorExternalChannelId":"UCs","authorName":{"simpleText":"StickerFan"},"purchaseAmountText":{"simpleText":"CA$5.00"}}},
		{"liveChatMembershipItemRenderer":{"id":"mem1","authorExternalChannelId":"UCm","authorName":{"simpleText":"Member"},"headerSubtext":{"simpleText":"Welcome to the members!"}}},
		{"liveChatSponsorshipsGiftPurchaseAnnouncementRenderer":{"id":"gift1","authorExternalChannelId":"UCg","authorName":{"simpleText":"Gifter"},"header":{"liveChatSponsorshipsHeaderRenderer":{"primaryText":{"simpleText":"Gifted 5 memberships"}}}}}
	]`)
	got := LiveChatToComments(raw)
	if len(got) != 3 {
		t.Fatalf("len=%d %#v", len(got), got)
	}
	if got[0]["kind"] != "super_sticker" || got[0]["text"] != "CA$5.00 · Super Sticker" || got[0]["amount_text"] != "CA$5.00" {
		t.Fatalf("sticker %#v", got[0])
	}
	if got[1]["kind"] != "membership" || got[1]["text"] != "Welcome to the members!" {
		t.Fatalf("membership %#v", got[1])
	}
	if got[2]["kind"] != "membership_gift" || got[2]["text"] != "Gifted 5 memberships" {
		t.Fatalf("gift %#v", got[2])
	}
}

func TestLiveChatToCommentsKickAndTwitch(t *testing.T) {
	t.Parallel()
	raw := []byte("" +
		`{"id":"k1","chat_id":668,"user_id":114978469,"content":"[emote:1:KEKW] hi","type":"message","created_at":"2026-10-04T08:10:01Z","sender":{"id":114978469,"slug":"craigo","username":"CraigoTV"},"time_in_seconds":41508}` + "\n" +
		`{"id":"t1","contentOffsetSeconds":27,"createdAt":"2026-10-04T17:54:24.827Z","commenter":{"id":"41411991","login":"muhmed2","displayName":"Muhmed2"},"message":{"fragments":[{"text":"LETS"},{"text":"GO"}]},"time_in_seconds":27}` + "\n")
	source, got := ParseLiveChat(raw)
	if source != KickLiveChatSource {
		t.Fatalf("source %s", source)
	}
	if len(got) != 2 {
		t.Fatalf("len=%d %#v", len(got), got)
	}
	if got[0]["author"] != "CraigoTV" || got[0]["author_id"] != "114978469" || got[0]["text"] != "[emote:1:KEKW] hi" {
		t.Fatalf("kick %#v", got[0])
	}
	if got[0]["author_url"] != "https://kick.com/craigo" || got[0]["time_in_seconds"] != float64(41508) {
		t.Fatalf("kick meta %#v", got[0])
	}
	if got[0]["timestamp"] != float64(time.Date(2026, 10, 4, 8, 10, 1, 0, time.UTC).Unix()) {
		t.Fatalf("kick time %#v", got[0]["timestamp"])
	}
	if got[1]["author"] != "Muhmed2" || got[1]["author_id"] != "41411991" || got[1]["text"] != "LETSGO" {
		t.Fatalf("twitch %#v", got[1])
	}
	if got[1]["author_url"] != "https://www.twitch.tv/muhmed2" || got[1]["time_in_seconds"] != float64(27) {
		t.Fatalf("twitch meta %#v", got[1])
	}
	twitchOnly := []byte(`{"id":"t2","contentOffsetSeconds":3.5,"createdAt":"2026-10-04T17:54:24Z","commenter":{"id":"9","login":"a","displayName":"A"},"message":{"fragments":[{"text":"yo"}]}}`)
	source, got = ParseLiveChat(twitchOnly)
	if source != TwitchLiveChatSource || len(got) != 1 || got[0]["time_in_seconds"] != 3.5 {
		t.Fatalf("twitch only %s %#v", source, got)
	}
}

func TestKickDisplayNameDropsEmoteCodes(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"id":"k2","content":"hi","type":"message","created_at":"2026-10-04T08:10:01Z","sender":{"id":7,"slug":"milo","username":"[emote:6039839:kinocasinogamingmilomugshot][emote:6039839:kinocasinogamingmilomugshot]"},"time_in_seconds":1}`)
	_, got := ParseLiveChat(raw)
	if len(got) != 1 {
		t.Fatalf("len=%d", len(got))
	}
	if got[0]["author"] != "kinocasinogamingmilomugshot x2" {
		t.Fatalf("author %#v", got[0]["author"])
	}
	if got[0]["text"] != "hi" || got[0]["author_url"] != "https://kick.com/milo" {
		t.Fatalf("row %#v", got[0])
	}
}

func TestLiveChatToCommentsDropsTickerDuplicate(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"a":{"liveChatPaidMessageRenderer":{"id":"same","authorExternalChannelId":"UCx","authorName":{"simpleText":"A"},"purchaseAmountText":{"simpleText":"$2.00"},"message":{"simpleText":"hello"}}},"b":{"liveChatTickerPaidMessageItemRenderer":{"amount":{"simpleText":"$2.00"},"showItemEndpoint":{"showLiveChatItemEndpoint":{"renderer":{"liveChatPaidMessageRenderer":{"id":"same","authorExternalChannelId":"UCx","authorName":{"simpleText":"A"},"purchaseAmountText":{"simpleText":"$2.00"},"message":{"simpleText":"hello"}}}}}}}}`)
	got := LiveChatToComments(raw)
	if len(got) != 1 {
		t.Fatalf("len=%d %#v", len(got), got)
	}
	if got[0]["text"] != "$2.00 · hello" {
		t.Fatalf("%#v", got[0])
	}
}
