package download

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/comments"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// FetchCatalogLiveChat ingests yt-dlp live chat for one stream page.
// URLs without /live or /streams return nil and do not call the getter.
// This explicit fetch never writes the video file.
func FetchCatalogLiveChat(ctx context.Context, q comments.Store, getter comments.InfoGetter, videoID pgtype.UUID, pageURL string) error {
	if !catalogStreamPage(pageURL) {
		return nil
	}
	return FetchVideoLiveChat(ctx, q, getter, videoID, pageURL)
}

// FetchVideoLiveChat is an explicit per-video manual fetch, including watch URLs.
func FetchVideoLiveChat(ctx context.Context, q comments.Store, getter comments.InfoGetter, videoID pgtype.UUID, pageURL string) error {
	if getter == nil {
		return fmt.Errorf("catalog live chat: nil fetcher")
	}
	dir, err := os.MkdirTemp("", "rewind-catalog-chat-")
	if err != nil {
		return fmt.Errorf("catalog live chat: %w", err)
	}
	defer os.RemoveAll(dir)

	info, err := getter.GetInfo(ctx, pageURL, catalogLiveChatArgs(dir)...)
	if err != nil {
		return err
	}
	raw, err := catalogLiveChatPayload(info, dir)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return comments.IngestLiveChatJSON(ctx, q, videoID, raw)
}

func catalogStreamPage(pageURL string) bool {
	return strings.Contains(pageURL, "/live") || strings.Contains(pageURL, "/streams")
}

// catalogLiveChatArgs asks yt-dlp for chat only. GetInfo already skips the
// media download; -o stays in a temp dir so nothing lands in bin/download.
func catalogLiveChatArgs(dir string) []string {
	tmpl := filepath.Join(dir, "%(id)s.%(ext)s")
	return []string{
		"--skip-download",
		"--no-playlist",
		"--write-subs",
		"--sub-lang", "live_chat",
		"-o", tmpl,
	}
}

func catalogLiveChatPayload(info *ytdlp.Info, dir string) ([]byte, error) {
	var raw []byte
	if info != nil {
		raw = bytes.TrimSpace(info.Raw)
	}
	if b, err := explicitLiveChat(raw, dir); err != nil || len(b) > 0 {
		return b, err
	}
	if len(comments.LiveChatToComments(raw)) > 0 {
		return raw, nil
	}
	return readLiveChatSidecar(dir)
}

// explicitLiveChat reads a live_chat field or a subtitle sidecar path embedded
// in the info JSON. Chat bodies are left to LiveChatToComments.
func explicitLiveChat(raw []byte, dir string) ([]byte, error) {
	if len(raw) == 0 || raw[0] != '{' {
		return nil, nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil
	}
	if field, ok := env["live_chat"]; ok {
		if b, err := decodeLiveChatValue(field, dir); err != nil || len(b) > 0 {
			return b, err
		}
	}
	for _, key := range []string{"requested_subtitles", "subtitles"} {
		block, ok := env[key]
		if !ok || len(bytes.TrimSpace(block)) == 0 || string(block) == "null" {
			continue
		}
		var subs map[string]json.RawMessage
		if err := json.Unmarshal(block, &subs); err != nil {
			continue
		}
		entry, ok := subs["live_chat"]
		if !ok {
			continue
		}
		if b, err := decodeLiveChatValue(entry, dir); err != nil || len(b) > 0 {
			return b, err
		}
	}
	return nil, nil
}

func decodeLiveChatValue(field json.RawMessage, dir string) ([]byte, error) {
	field = bytes.TrimSpace(field)
	if len(field) == 0 || string(field) == "null" {
		return nil, nil
	}
	if field[0] == '"' {
		var s string
		if err := json.Unmarshal(field, &s); err != nil {
			return nil, fmt.Errorf("catalog live chat: %w", err)
		}
		return liveChatFromString(s, dir)
	}
	if len(comments.LiveChatToComments(field)) > 0 {
		return append([]byte(nil), field...), nil
	}
	if field[0] == '{' {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(field, &obj); err != nil {
			return nil, nil
		}
		for _, key := range []string{"data", "filepath", "filename", "path", "url"} {
			raw, ok := obj[key]
			if !ok {
				continue
			}
			b, err := decodeLiveChatValue(raw, dir)
			if err != nil || len(b) > 0 {
				return b, err
			}
		}
		return nil, nil
	}
	if field[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(field, &arr); err != nil {
			return nil, nil
		}
		for _, item := range arr {
			b, err := decodeLiveChatValue(item, dir)
			if err != nil || len(b) > 0 {
				return b, err
			}
		}
	}
	return nil, nil
}

func liveChatFromString(s, dir string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if s[0] == '{' || s[0] == '[' {
		if len(comments.LiveChatToComments([]byte(s))) > 0 {
			return []byte(s), nil
		}
		return decodeLiveChatValue(json.RawMessage(s), dir)
	}
	if strings.Contains(s, "://") {
		return nil, nil
	}
	candidates := []string{s}
	if dir != "" && !filepath.IsAbs(s) {
		candidates = append([]string{filepath.Join(dir, s)}, candidates...)
	}
	for _, path := range candidates {
		b, err := os.ReadFile(path)
		if err == nil {
			return b, nil
		}
		if os.IsNotExist(err) {
			continue
		}
		return nil, fmt.Errorf("read live chat sidecar: %w", err)
	}
	return nil, nil
}

func readLiveChatSidecar(dir string) ([]byte, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, nil
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.live_chat.json"))
	if err != nil {
		return nil, err
	}
	for _, path := range matches {
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read live chat sidecar: %w", err)
		}
		return b, nil
	}
	return nil, nil
}
