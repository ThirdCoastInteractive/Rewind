package creative

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/library"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/pkg/audiobeds"
)

func init() {
	register("preview", "Bounded audio (MP3, up to 30s) or video (MP4, up to 12s). source=item or archive UUID, optional start_us, duration_us, video=true.", false, preview)
	register("library", "Find existing Rewind images and audio beds with optional q. Returns media items ready for put.", false, mediaLibrary)
	register("upload", "Store media bytes once and return blob and mime for item.data. Parameters media (base64, max 8 MiB decoded), mime.", true, upload)
}

var blobPattern = regexp.MustCompile(`^[a-f0-9]{64}[.](mp3|wav|m4a|ogg|flac|mp4|webm|jpg|png|webp)$`)
var extensions = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "audio/mpeg": "mp3", "audio/wav": "wav", "audio/mp4": "m4a", "audio/ogg": "ogg", "audio/flac": "flac", "video/mp4": "mp4", "video/webm": "webm"}

func (s Service) blobDir() string {
	return filepath.Join(poster.ExportsDir(), ".creative", s.TenantID.String(), s.UserID.String())
}
func (s Service) Source(ctx context.Context, p Project, id string) (string, error) {
	missing := errors.New("media unavailable")
	if !s.UserID.Valid || !s.TenantID.Valid {
		return "", missing
	}
	id, err := musicSource(p, id)
	if err != nil {
		return "", err
	}
	if it, ok := p.Items[id]; ok {
		if key := vstr(it.Data, "blob"); key != "" {
			if !blobPattern.MatchString(key) {
				return "", missing
			}
			path := filepath.Join(s.blobDir(), key)
			if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() {
				return path, nil
			}
			return "", missing
		}
		if key := vstr(it.Data, "library_version_id"); key != "" {
			uid, err := projectID(key)
			if err != nil {
				return "", missing
			}
			q := s.DB.Queries(ctx)
			v, err := q.GetLibraryVersion(ctx, uid)
			if err != nil {
				return "", missing
			}
			a, err := q.GetLibraryAsset(ctx, v.AssetID)
			if err != nil || a.OwnerID.Valid && a.OwnerID != s.UserID {
				return "", missing
			}
			return v.Path, nil
		}
		if key := vstr(it.Data, "bed_id"); key != "" {
			if bed, ok := audiobeds.Lookup(key); ok {
				return bed.Path, nil
			}
			return "", missing
		}
		id = vstr(it.Data, "video_id")
	}
	uid, err := projectID(id)
	if err != nil || s.AllowVideo != nil && !s.AllowVideo(uid.String()) {
		return "", missing
	}
	row, err := s.DB.Queries(ctx).GetVideoPreviewMetadataByTenant(ctx, &db.GetVideoPreviewMetadataByTenantParams{ID: uid, TenantID: s.TenantID})
	if err != nil {
		return "", missing
	}
	path := ""
	if row.VideoPath != nil {
		path = *row.VideoPath
	}
	asset, err := frames.Resolve(uid.String(), path, 0)
	if err != nil || asset.File == "" {
		return "", missing
	}
	return asset.File, nil
}
func mediaMIME(data []byte, hint string) string {
	m := http.DetectContentType(data)
	if m == "audio/wave" || m == "audio/x-wav" {
		return "audio/wav"
	}
	if m == "application/ogg" {
		return "audio/ogg"
	}
	if m == "video/mp4" && hint == "audio/mp4" {
		return hint
	}
	if len(data) > 12 {
		if bytes.HasPrefix(data, []byte("fLaC")) {
			return "audio/flac"
		}
		if string(data[4:8]) == "ftyp" && strings.HasPrefix(string(data[8:12]), "M4A") {
			return "audio/mp4"
		}
		if data[0] == 0xff && data[1]&0xe6 == 0xe2 {
			return "audio/mpeg"
		}
	}
	return m
}

const MaxUpload = 256 << 20

func (s Service) SaveBlob(ctx context.Context, data []byte, mime string) (string, error) {
	key, _, e := s.StoreMedia(ctx, bytes.NewReader(data), mime)
	return key, e
}
func (s Service) StoreMedia(ctx context.Context, r io.Reader, hint string) (string, string, error) {
	if !s.UserID.Valid || !s.TenantID.Valid {
		return "", "", errors.New("login required")
	}
	head := make([]byte, 512)
	n, e := io.ReadFull(r, head)
	if e != nil && e != io.ErrUnexpectedEOF {
		return "", "", errors.New("empty media")
	}
	m := mediaMIME(head[:n], hint)
	ext := extensions[m]
	if ext == "" {
		return "", "", errors.New("unsupported media, use MP3, WAV, M4A, Ogg, FLAC, MP4, WebM, JPEG, PNG or WebP")
	}
	dir := s.blobDir()
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", "", e
	}
	f, e := os.CreateTemp(dir, ".upload-*")
	if e != nil {
		return "", "", e
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	count, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(io.MultiReader(bytes.NewReader(head[:n]), r), MaxUpload+1))
	closeErr := f.Close()
	if count > MaxUpload || e != nil || closeErr != nil || ctx.Err() != nil {
		return "", "", errors.New("upload failed or exceeds 256 MiB")
	}
	key := fmt.Sprintf("%x.%s", h.Sum(nil), ext)
	dest := filepath.Join(dir, key)
	if _, e = os.Stat(dest); errors.Is(e, os.ErrNotExist) {
		e = os.Rename(f.Name(), dest)
	}
	if e != nil {
		return "", "", e
	}
	return key, m, nil
}
func upload(ctx context.Context, s Service, _ Project, a map[string]any) (Result, error) {
	var in struct {
		Media []byte
		MIME  string
	}
	raw, e := json.Marshal(a)
	if e != nil || len(raw) > 12<<20 || json.Unmarshal(raw, &in) != nil || len(in.Media) > 8<<20 {
		return Result{}, errors.New("supply base64 media up to 8 MiB")
	}
	key, m, e := s.StoreMedia(ctx, bytes.NewReader(in.Media), in.MIME)
	return Result{Value: map[string]string{"blob": key, "mime": m}}, e
}
func mediaLibrary(ctx context.Context, s Service, _ Project, a map[string]any) (Result, error) {
	q := strings.ToLower(vstr(a, "q"))
	vs, e := library.New(s.DB, poster.ExportsDir()).Search(ctx, "", "", q, s.UserID)
	if e != nil {
		return Result{}, e
	}
	items := []Item{}
	for _, v := range vs {
		items = append(items, Item{ID: "image-" + v.ID.String(), Kind: "media", Name: v.Title, Status: "draft", Data: map[string]any{"library_version_id": v.ID.String(), "mime": "image/png"}})
	}
	for _, b := range audiobeds.List() {
		if strings.Contains(strings.ToLower(b.Name), q) {
			items = append(items, Item{ID: "bed-" + b.ID, Kind: "media", Name: b.Name, Status: "draft", Data: map[string]any{"bed_id": b.ID, "mime": "audio/" + strings.TrimPrefix(b.Ext, ".")}})
		}
	}
	return Result{Value: items}, nil
}
func preview(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var in struct {
		Source   string
		Start    int64 `json:"start_us"`
		Duration int64 `json:"duration_us"`
		Video    bool
	}
	if err := audioDecode(a, &in); err != nil {
		return Result{}, err
	}
	if in.Duration == 0 {
		in.Duration = 5e6
	}
	if in.Start < 0 || in.Start > 7*86400e6 || in.Duration < 50000 || in.Duration > 30e6 || in.Video && in.Duration > 12e6 {
		return Result{}, errors.New("select 0.05–30s of audio or up to 12s of video")
	}
	path, err := s.Source(ctx, p, in.Source)
	if err != nil {
		return Result{}, err
	}
	args := audioInput(path, in.Start, in.Duration)
	mime := "audio/mpeg"
	if in.Video {
		mime = "video/mp4"
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?", "-vf", "scale=480:270:force_original_aspect_ratio=decrease:force_divisible_by=2,fps=20", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "veryfast", "-crf", "27", "-ac", "2", "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4")
	} else {
		args = append(args, "-vn", "-ac", "2", "-b:a", "128k", "-f", "mp3")
	}
	out, err := renderExcerpt(ctx, args)
	return Result{Media: out, MIME: mime, Value: in}, err
}
func renderExcerpt(ctx context.Context, args []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	args = append([]string{"-nostdin", "-v", "error"}, args...)
	data, e := exec.CommandContext(ctx, "ffmpeg", append(args, "-fs", "12000000", "pipe:1")...).Output()
	if e != nil || len(data) < 256 || len(data) >= 12000000 {
		return nil, errors.New("cannot render this range, check the source, streams and duration")
	}
	return data, nil
}
