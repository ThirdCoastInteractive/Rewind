package download

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/comments"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// liveChatFixture matches internal/comments/livechat_test.go.
const liveChatFixture = `{"replayChatItemAction":{"actions":[{"addChatItemAction":{"item":{"liveChatTextMessageRenderer":{"id":"x1","authorExternalChannelId":"UCchat","authorName":{"simpleText":"Chatty"},"message":{"runs":[{"text":"raid "},{"text":"now"}]},"timestampUsec":"1700000000000000"}}}}]}}`

type catalogChatGetter struct {
	calls int
	args  []string
	url   string
	info  *ytdlp.Info
	err   error
}

func (g *catalogChatGetter) GetInfo(_ context.Context, url string, extraArgs ...string) (*ytdlp.Info, error) {
	g.calls++
	g.url = url
	g.args = append([]string(nil), extraArgs...)
	if g.err != nil {
		return nil, g.err
	}
	return g.info, nil
}

type catalogChatStore struct {
	upserts []db.UpsertVideoCommentsFromJSONParams
}

func (s *catalogChatStore) UpsertVideoCommentsFromJSON(_ context.Context, arg *db.UpsertVideoCommentsFromJSONParams) error {
	if arg == nil {
		return nil
	}
	cp := *arg
	cp.CommentsJson = append([]byte(nil), arg.CommentsJson...)
	s.upserts = append(s.upserts, cp)
	return nil
}
func (s *catalogChatStore) RefreshVideoCommentCount(context.Context, pgtype.UUID) error {
	return nil
}
func (s *catalogChatStore) UpsertCommentersForVideo(context.Context, pgtype.UUID) error {
	return nil
}
func (s *catalogChatStore) AttachCommentersForVideo(context.Context, pgtype.UUID) (int64, error) {
	return 0, nil
}
func (s *catalogChatStore) RefreshCommenterStatsForVideo(context.Context, pgtype.UUID) error {
	return nil
}
func (s *catalogChatStore) UpsertCommenterNamesForVideo(context.Context, pgtype.UUID) error {
	return nil
}
func (s *catalogChatStore) LinkCommentersToChannelsForVideo(context.Context, pgtype.UUID) error {
	return nil
}
func (s *catalogChatStore) GetVideoByID(context.Context, pgtype.UUID) (*db.Video, error) {
	return nil, nil
}
func (s *catalogChatStore) CommentClassifyInputHash(context.Context, pgtype.UUID) (string, error) {
	return "catalog-chat-test", nil
}

type catalogChatML struct{}

func (catalogChatML) Enqueue(context.Context, plugin.Job) (string, error) { return "job", nil }

func catalogChatVideoID(t *testing.T) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	return id
}

func assertOneLiveChat(t *testing.T, st *catalogChatStore) {
	t.Helper()
	if len(st.upserts) != 1 {
		t.Fatalf("upserts=%d", len(st.upserts))
	}
	if st.upserts[0].Source != comments.LiveChatSource {
		t.Fatalf("source=%s", st.upserts[0].Source)
	}
	var rows []map[string]any
	if err := json.Unmarshal(st.upserts[0].CommentsJson, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["id"] != "x1" || rows[0]["text"] != "raid now" {
		t.Fatalf("rows=%#v", rows)
	}
}

func TestFetchCatalogLiveChatSkipsWatch(t *testing.T) {
	g := &catalogChatGetter{err: errors.New("getter must not run")}
	st := &catalogChatStore{}
	err := FetchCatalogLiveChat(context.Background(), st, g, catalogChatVideoID(t), "https://www.youtube.com/watch?v=abc")
	if err != nil {
		t.Fatal(err)
	}
	if g.calls != 0 {
		t.Fatalf("getter calls=%d", g.calls)
	}
	if len(st.upserts) != 0 {
		t.Fatalf("upserts=%d", len(st.upserts))
	}
}

func TestFetchCatalogLiveChatIngestsOne(t *testing.T) {
	plugin.Use(plugin.Set{ML: catalogChatML{}})
	t.Cleanup(plugin.Reset)

	g := &catalogChatGetter{info: &ytdlp.Info{Raw: []byte(liveChatFixture)}}
	st := &catalogChatStore{}
	page := "https://www.youtube.com/live/abc"
	if err := FetchCatalogLiveChat(context.Background(), st, g, catalogChatVideoID(t), page); err != nil {
		t.Fatal(err)
	}
	if g.calls != 1 {
		t.Fatalf("getter calls=%d", g.calls)
	}
	if g.url != page {
		t.Fatalf("url=%s", g.url)
	}
	for _, want := range []string{"--skip-download", "--sub-lang", "live_chat"} {
		found := false
		for _, arg := range g.args {
			if arg == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("args %q missing %s", g.args, want)
		}
	}
	assertOneLiveChat(t, st)
}

func TestFetchCatalogLiveChatStreamsURL(t *testing.T) {
	plugin.Use(plugin.Set{ML: catalogChatML{}})
	t.Cleanup(plugin.Reset)

	raw := []byte(`{"id":"abc","live_chat":` + liveChatFixture + `}`)
	g := &catalogChatGetter{info: &ytdlp.Info{Raw: raw}}
	st := &catalogChatStore{}
	if err := FetchCatalogLiveChat(context.Background(), st, g, catalogChatVideoID(t), "https://www.youtube.com/@foo/streams"); err != nil {
		t.Fatal(err)
	}
	if g.calls != 1 {
		t.Fatalf("getter calls=%d", g.calls)
	}
	assertOneLiveChat(t, st)
}

func TestFetchCatalogLiveChatEmptyReturnsNil(t *testing.T) {
	g := &catalogChatGetter{info: &ytdlp.Info{Raw: []byte(`{"id":"abc"}`)}}
	st := &catalogChatStore{}
	if err := FetchCatalogLiveChat(context.Background(), st, g, catalogChatVideoID(t), "https://www.youtube.com/live/abc"); err != nil {
		t.Fatal(err)
	}
	if g.calls != 1 {
		t.Fatalf("getter calls=%d", g.calls)
	}
	if len(st.upserts) != 0 {
		t.Fatalf("upserts=%d", len(st.upserts))
	}
}

func TestFetchCatalogLiveChatExtractorError(t *testing.T) {
	g := &catalogChatGetter{err: errors.New("yt-dlp failed")}
	st := &catalogChatStore{}
	err := FetchCatalogLiveChat(context.Background(), st, g, catalogChatVideoID(t), "https://www.youtube.com/live/abc")
	if !errors.Is(err, g.err) {
		t.Fatalf("err=%v", err)
	}
	if len(st.upserts) != 0 {
		t.Fatalf("upserts=%d", len(st.upserts))
	}
}

func TestFetchCatalogLiveChatSidecarPath(t *testing.T) {
	plugin.Use(plugin.Set{ML: catalogChatML{}})
	t.Cleanup(plugin.Reset)

	dir := t.TempDir()
	path := filepath.Join(dir, "abc.live_chat.json")
	if err := os.WriteFile(path, []byte(liveChatFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	quoted, err := json.Marshal(path)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"id":"abc","live_chat":` + string(quoted) + `}`)
	g := &catalogChatGetter{info: &ytdlp.Info{Raw: raw}}
	st := &catalogChatStore{}
	if err := FetchCatalogLiveChat(context.Background(), st, g, catalogChatVideoID(t), "https://www.youtube.com/live/abc"); err != nil {
		t.Fatal(err)
	}
	if g.calls != 1 {
		t.Fatalf("getter calls=%d", g.calls)
	}
	assertOneLiveChat(t, st)
}

func TestFetchVideoLiveChatExplicitWatchRequest(t *testing.T) {
	plugin.Use(plugin.Set{ML: catalogChatML{}})
	t.Cleanup(plugin.Reset)
	g := &catalogChatGetter{info: &ytdlp.Info{Raw: []byte(liveChatFixture)}}
	st := &catalogChatStore{}
	if err := FetchVideoLiveChat(context.Background(), st, g, catalogChatVideoID(t), "https://www.youtube.com/watch?v=abc"); err != nil {
		t.Fatal(err)
	}
	if g.calls != 1 {
		t.Fatalf("calls=%d", g.calls)
	}
	assertOneLiveChat(t, st)
	g.err = errors.New("manual fetch failed")
	if err := FetchVideoLiveChat(context.Background(), st, g, catalogChatVideoID(t), g.url); !errors.Is(err, g.err) {
		t.Fatalf("fetch failure swallowed: %v", err)
	}
}
