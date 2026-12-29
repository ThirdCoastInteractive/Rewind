package ytdlp

import (
	"context"
	"testing"
)

func TestCommentsAndChatRequireExplicitFetch(t *testing.T) {
	var args []string
	c := New()
	c.execFn = func(_ context.Context, _ string, actual ...string) ([]byte, []byte, error) {
		args = append([]string(nil), actual...)
		return []byte(`{"id":"fixture"}`), nil, nil
	}
	has := func(flag string) bool {
		for _, arg := range args {
			if arg == flag {
				return true
			}
		}
		return false
	}
	if err := c.Download(context.Background(), "https://example.com/video", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !has("--no-write-comments") || has("--write-comments") || has("en.*,live_chat") {
		t.Fatalf("ordinary download collected discussion: %v", args)
	}
	if !has("--write-subs") || !has("--write-auto-subs") || !has("en.*") {
		t.Fatal("English captions were disabled")
	}
	if _, err := c.GetInfo(context.Background(), "https://example.com/video"); err != nil {
		t.Fatal(err)
	}
	if !has("--no-write-comments") || has("--write-comments") {
		t.Fatal("metadata fetch requested comments")
	}
	if err := c.WriteComments(context.Background(), "https://example.com/video", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !has("--write-comments") {
		t.Fatal("explicit manual comment fetch disabled")
	}
	if _, err := c.GetInfo(context.Background(), "https://example.com/video", "--write-comments"); err != nil {
		t.Fatal(err)
	}
	enable, disable := -1, -1
	for index, arg := range args {
		if arg == "--write-comments" {
			enable = index
		}
		if arg == "--no-write-comments" {
			disable = index
		}
	}
	if enable <= disable {
		t.Fatal("explicit request did not override metadata default")
	}
}
