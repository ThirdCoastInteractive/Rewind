package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const minPartialBytes int64 = 1024

// salvagePartialCapture turns a stopped yt-dlp spool into one video file ingest
// will accept. yt-dlp leaves the growing capture as "<name>.<ext>.part". A
// short remux stub must not outrank that capture: ingest prefers ".mp4" over
// ".ts" even when the mp4 is only a few seconds.
func salvagePartialCapture(dir string) error {
	cands, err := captureCandidates(dir)
	if err != nil {
		return err
	}
	if len(cands) == 0 {
		return fmt.Errorf("no captured video in %s", dir)
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].size > cands[j].size })
	best := cands[0]
	if best.part {
		if _, err := os.Stat(best.final); err == nil {
			if err := os.Rename(best.final, best.final+".aside"); err != nil {
				return fmt.Errorf("set aside %s: %w", best.final, err)
			}
		}
		if err := os.Rename(best.path, best.final); err != nil {
			return fmt.Errorf("promote %s: %w", best.path, err)
		}
		best.path = best.final
	}
	for _, c := range cands[1:] {
		if c.part || c.path == best.path {
			continue
		}
		if _, err := os.Stat(c.path); err != nil {
			continue
		}
		if err := os.Rename(c.path, c.path+".aside"); err != nil {
			return fmt.Errorf("set aside %s: %w", c.path, err)
		}
	}
	return nil
}

type captureFile struct {
	path  string
	final string
	size  int64
	part  bool
}

func captureCandidates(dir string) ([]captureFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []captureFile
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		info, err := entry.Info()
		if err != nil || info.Size() < minPartialBytes {
			continue
		}
		base := name
		part := strings.HasSuffix(name, ".part")
		if part {
			base = strings.TrimSuffix(name, ".part")
		}
		if !partialVideoExt(strings.ToLower(filepath.Ext(base))) {
			continue
		}
		out = append(out, captureFile{
			path:  filepath.Join(dir, name),
			final: filepath.Join(dir, base),
			size:  info.Size(),
			part:  part,
		})
	}
	return out, nil
}

func partialVideoExt(ext string) bool {
	switch ext {
	case ".mp4", ".mkv", ".webm", ".avi", ".mov",
		".flv", ".wmv", ".mpg", ".mpeg", ".m4v",
		".ts", ".mts", ".m2ts", ".vob", ".3gp",
		".ogv", ".divx", ".asf", ".f4v", ".rm", ".rmvb":
		return true
	default:
		return false
	}
}

func firstInfoJSON(dir string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.info.json"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", errors.New("yt-dlp did not produce .info.json")
	}
	infoPath := matches[0]
	for _, p := range matches {
		if filepath.Base(p) == "page.info.json" {
			return p, nil
		}
	}
	return infoPath, nil
}

func prepareKeptSpool(ctx context.Context, dir string) error {
	if err := salvagePartialCapture(dir); err != nil {
		return err
	}
	if err := stampCapturedDuration(ctx, dir); err != nil {
		slog.Warn("could not record captured duration", "dir", dir, "error", err)
	}
	return nil
}

// stampCapturedDuration writes the captured file's length into info.json.
// A live info dump has no duration, and clearing is_live would make ingest
// reuse the channel page as videos.src.
func stampCapturedDuration(ctx context.Context, dir string) error {
	cands, err := captureCandidates(dir)
	if err != nil {
		return err
	}
	var video string
	var size int64
	for _, c := range cands {
		if c.part || c.size < size {
			continue
		}
		video = c.path
		size = c.size
	}
	if video == "" {
		return errors.New("no captured video")
	}
	probe, err := ffmpeg.Probe(ctx, video)
	if err != nil {
		return err
	}
	if probe.Duration <= 0 {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.info.json"))
	if err != nil {
		return err
	}
	for _, p := range matches {
		if err := patchInfoDurationFile(p, probe.Duration); err != nil {
			return err
		}
	}
	return nil
}

func patchInfoDurationFile(path string, seconds float64) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	patched, err := patchInfoDuration(raw, seconds)
	if err != nil {
		return err
	}
	return os.WriteFile(path, patched, 0o644)
}

func patchInfoDuration(raw []byte, seconds float64) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	doc["duration"] = seconds
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
