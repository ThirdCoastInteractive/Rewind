package thumbs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
)

func TestTemplateDraftLockedProjectWritesNothing(t *testing.T) {
	locked := true
	err := ProjectLockError(&locked, nil)
	if err == nil || err.Error() != "project thumbnail is locked" {
		t.Fatalf("locked = %v", err)
	}
	open := false
	if err = ProjectLockError(&open, nil); err != nil {
		t.Fatalf("unlocked = %v", err)
	}
	if err = ProjectLockError(nil, nil); err != nil {
		t.Fatalf("nil lock = %v", err)
	}
	queryErr := errors.New("lock query failed")
	if err = ProjectLockError(nil, queryErr); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v", err)
	}

	actor := Actor{UserID: pgtype.UUID{Valid: true}, Kind: "bot", Name: "test"}
	ctx := context.Background()
	if _, err = (*Service)(nil).SaveTemplateRender(ctx, actor, pgtype.UUID{Valid: true}, "giant_face", []byte{0xff}, 1920, 1080, "HOOK", true); err != ErrNotFound {
		t.Fatalf("nil service = %v", err)
	}
	bare := &Service{db: &db.DatabaseConnection{}}
	if _, err = bare.SaveTemplateRender(ctx, actor, pgtype.UUID{Valid: true}, "giant_face", []byte{0xff}, 1920, 1080, "HOOK", false); err != ErrNotFound {
		t.Fatalf("nil pool = %v", err)
	}
	if _, err = bare.SaveTemplateRender(ctx, actor, pgtype.UUID{Valid: true}, "giant_face", nil, 1920, 1080, "HOOK", false); err == nil || err.Error() != "image bytes are required" {
		t.Fatalf("empty bytes = %v", err)
	}
}

func TestEditorStubMatchesTemplateDocumentOnly(t *testing.T) {
	for _, size := range [][2]int{{1280, 720}, {1920, 1080}, {1080, 1920}} {
		_, raw, err := TemplateEditorDocument("TONIGHT", size[0], size[1])
		if err != nil {
			t.Fatal(err)
		}
		if !IsEditorStub(raw) {
			t.Fatalf("%dx%d template document was not a stub", size[0], size[1])
		}
	}
	real := []byte(`{"size":[1280,720],"layers":[{"type":"bar","box":[0,0,1280,720],"color":"#111111"},{"type":"frame","box":[0,0,640,720]}]}`)
	if IsEditorStub(real) {
		t.Fatal("a frame layer was treated as the template placeholder")
	}
	shifted, err := editorSpec("hook", 1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err = json.Unmarshal(shifted, &spec); err != nil {
		t.Fatal(err)
	}
	layers := spec["layers"].([]any)
	layers[0].(map[string]any)["color"] = "#ffffff"
	changed, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if IsEditorStub(changed) {
		t.Fatal("a white bar was treated as the template placeholder")
	}
}

func TestTemplateEditorSpecParses(t *testing.T) {
	for _, tc := range []struct {
		w, h   int
		preset string
		sw, sh int
	}{
		{1920, 1080, "long", 1920, 1080},
		{1280, 720, "yt", 1280, 720},
		{1080, 1920, "short", 1080, 1920},
		// ParseSpec rejects 1080x1080, so the editor document falls back to 1920x1080.
		{1080, 1080, "long", 1920, 1080},
	} {
		preset, raw, err := TemplateEditorDocument("HOOK", tc.w, tc.h)
		if err != nil {
			t.Fatalf("%dx%d: %v", tc.w, tc.h, err)
		}
		if preset != tc.preset {
			t.Fatalf("%dx%d preset %s", tc.w, tc.h, preset)
		}
		spec, err := poster.ParseSpec(raw)
		if err != nil {
			t.Fatalf("%dx%d parse: %v", tc.w, tc.h, err)
		}
		if len(spec.Size) != 2 || spec.Size[0] != tc.sw || spec.Size[1] != tc.sh {
			t.Fatalf("%dx%d size %#v", tc.w, tc.h, spec.Size)
		}
		if len(spec.Layers) != 2 || spec.Layers[0].Type != "bar" || spec.Layers[1].Type != "text" {
			t.Fatalf("%dx%d layers %#v", tc.w, tc.h, spec.Layers)
		}
		if len(spec.Layers[1].Words) == 0 || spec.Layers[1].Words[0][0] == nil || !strings.Contains(*spec.Layers[1].Words[0][0], "HOOK") {
			t.Fatalf("%dx%d words %#v", tc.w, tc.h, spec.Layers[1].Words)
		}
	}
}
