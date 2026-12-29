package creative

import (
	"archive/zip"
	"bytes"
	"image"
	"image/png"
	"io"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCreativeProviderBundle(t *testing.T) {
	t.Setenv("EXPORTS_DIR", t.TempDir())
	s := Service{UserID: pgtype.UUID{Valid: true}, TenantID: db.OSSTenant()}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 64, 48))); err != nil {
		t.Fatal(err)
	}
	blob, _, err := s.StoreMedia(t.Context(), &img, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	p := visualTestProject()
	p.Items["first"].Data["blob"] = blob
	p.Items["job"] = Item{ID: "job", Kind: "generation", Status: "approved", Data: map[string]any{"provider": "video", "state": "uncertain", "reference_ids": []string{"first"}, "start_frame_id": "first", "end_frame_id": "first", "prompt": "Dawn", "job_id": "secret"}}
	a := map[string]any{"id": "job", "expected_revision": 3}
	r, err := visualPackage(t.Context(), s, p, a)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(r.Media), int64(len(r.Media)))
	if err != nil || len(z.File) != 2 {
		t.Fatal("expected a manifest and one unique image", err)
	}
	f, err := z.Open("request.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil || bytes.Contains(data, []byte("secret")) || bytes.Count(data, []byte("reference-01.jpg")) != 3 {
		t.Fatal(string(data), err)
	}
	p.Items["first"] = p.Items["bad"]
	if _, err = visualPackage(t.Context(), s, p, a); err == nil {
		t.Fatal("included a rejected reference")
	}
}
