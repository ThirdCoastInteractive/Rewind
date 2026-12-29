package youtube

import (
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThumbnailRepairOnlyUpdatesOwnedVideo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EXPORTS_DIR", dir)
	path := filepath.Join(dir, "cover.jpg")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = jpeg.Encode(f, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, channel string
		status        int
		want          string
	}{
		{"owned", "ours", 200, ""}, {"unowned", "other", 200, "not owned"}, {"rejected", "ours", 403, "HTTP 403 (forbidden)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					io.WriteString(w, `{"access_token":"test"}`)
				case "/channels":
					io.WriteString(w, `{"items":[{"id":"ours"}]}`)
				case "/videos":
					if r.Method != "GET" {
						t.Error("must never mutate/reupload video")
					}
					io.WriteString(w, `{"items":[{"id":"existing","snippet":{"channelId":"`+tc.channel+`"}}]}`)
				case "/thumbnails/set":
					posts++
					if r.Method != "POST" || r.URL.Query().Get("videoId") != "existing" {
						t.Error("wrong thumbnail target")
					}
					w.WriteHeader(tc.status)
					io.WriteString(w, `{"error":{"errors":[{"reason":"forbidden","message":"private upstream detail"}]}}`)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			client := Client{HTTP: srv.Client(), TokenURL: srv.URL + "/token", APIBase: srv.URL}
			err := client.UpdateThumbnail(t.Context(), testAccount(), "existing", path)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err=%v", err)
			}
			if tc.channel == "other" && posts != 0 || tc.channel == "ours" && posts != 1 {
				t.Fatalf("thumbnail requests=%d", posts)
			}
			if err != nil && strings.Contains(err.Error(), "private upstream detail") {
				t.Fatal("unbounded upstream error exposed")
			}
		})
	}
}

func TestThumbnailRepairRejectsInvalidLocalFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EXPORTS_DIR", dir)
	path := filepath.Join(dir, "cover.jpg")
	if err := os.WriteFile(path, []byte("not an image"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateThumbnailFile(path); err == nil {
		t.Fatal("invalid image accepted")
	}
	if err := validateThumbnailFile(path + "-missing"); err == nil {
		t.Fatal("missing image accepted")
	}
}

func TestThumbnailPathOutsideExportsIsRejected(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	t.Setenv("EXPORTS_DIR", root)
	path := filepath.Join(outside, "cover.jpg")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = jpeg.Encode(f, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = validateThumbnailFile(path); err == nil || !strings.Contains(err.Error(), "exports directory") {
		t.Fatalf("outside path err = %v", err)
	}
}
