package stitch

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

func TestOverlayRandomFontResolvesOnce(t *testing.T) {
	s := Snapshot{Document: mediaDoc(), Revision: 6}
	ov := Overlay{Kind: "text", Text: "COMING UP", EndUS: 900000, Opacity: 1, Visible: true, Width: 900, Height: 170, FontSize: 100}
	apply := func() Overlay {
		t.Helper()
		d, _, err := s.applyOperations([]Operation{{Type: "upsert_overlay", Overlay: &ov}})
		if err != nil {
			t.Fatal(err)
		}
		return d.Overlays[0]
	}
	first := apply()
	ov.Font = "Random"
	if !slices.Contains(overlayFontFamilies(), first.Font) || apply().Font != first.Font {
		t.Fatalf("default, Random and dry run disagree: %q", first.Font)
	}
	seen := map[string]bool{}
	for i := range 30 {
		s.ID = pgtype.UUID{Bytes: [16]byte{byte(i)}, Valid: true}
		seen[apply().Font] = true
	}
	if len(seen) < 3 {
		t.Fatalf("same teaser across projects lacks variety: %v", seen)
	}
	t.Logf("30 projects with identical teaser text picked %d distinct families", len(seen))
	s.Document.Overlays = []Overlay{first}
	ov = first
	ov.Text = "Later"
	ov.Font = ""
	if apply().Font != first.Font {
		t.Fatal("editing text changed the saved font")
	}
	ov.Font = RandomOverlayFont
	if apply().Font == first.Font {
		t.Fatal("selecting Random again kept the old font")
	}
	ov.Font = "Anton"
	if apply().Font != "Anton" {
		t.Fatal("explicit choice was replaced")
	}
}

func TestOverlayRandomFontShuffle(t *testing.T) {
	pool := overlayFontFamilies()
	if len(pool) < 9 || slices.Contains(pool, "Anton") {
		t.Fatalf("unexpected overlay font inventory: %v", pool)
	}
	t.Logf("Testing %d families: %v", len(pool), pool)
	var ops []Operation
	for i := range 2 * len(pool) {
		ov := Overlay{ID: fmt.Sprintf("card-%d", i), Kind: "text", Text: "COMING UP", EndUS: 900000, Width: 900, Height: 170, FontSize: 100, Opacity: 1, Visible: true}
		ops = append(ops, Operation{Type: "upsert_overlay", Overlay: &ov})
	}
	d, _, err := Apply(mediaDoc(), ops)
	if err != nil {
		t.Fatal(err)
	}
	for i, layer := range d.Overlays {
		if i > 0 && layer.Font == d.Overlays[i-1].Font {
			t.Fatalf("consecutive duplicate %s", layer.Font)
		}
		if i%len(pool) == 0 {
			var got []string
			for _, item := range d.Overlays[i : i+len(pool)] {
				got = append(got, item.Font)
			}
			slices.Sort(got)
			if !slices.Equal(got, pool) {
				t.Fatalf("incomplete shuffle: %v", got)
			}
		}
	}
	if _, err := BuildRenderSnapshot(d, RenderOptions{Scope: "all", Format: "mp4", Quality: "high", CaptionMode: "none"}); err != nil {
		t.Fatal(err)
	}
}

func TestOverlayRandomFontRerollCycle(t *testing.T) {
	doc := mediaDoc()
	layer := Overlay{ID: "teaser", Kind: "text", Text: "COMING UP", EndUS: 900000, Width: 900, Height: 170, FontSize: 100, Opacity: 1, Visible: true, Font: "random"}
	seen := map[string]bool{}
	for i := range overlayFontFamilies() {
		s := Snapshot{Document: doc, Revision: int64(i)}
		next, _, err := s.applyOperations([]Operation{{Type: "upsert_overlay", Overlay: &layer}})
		if err != nil {
			t.Fatal(err)
		}
		doc = next
		family := doc.Overlays[0].Font
		if seen[family] {
			t.Fatalf("reroll repeated %s before exhausting the pool", family)
		}
		seen[family] = true
	}
}

func TestOverlayRandomInstalledFamilies(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("FONTS_DIR", "fonts")
	before := overlayFontFamilies()
	data, err := os.ReadFile(typefaces.File("Bangers", false))
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range []string{"Tour Poster", "Tour Script", "BANGERS"} {
		dir := filepath.Join("fonts", "uploaded", strings.ToLower(family))
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		meta := fmt.Sprintf(`{"family":%q,"files":[{"weight":400,"style":"normal","path":"font.ttf"}]}`, family)
		if err := os.WriteFile(filepath.Join(dir, "family.json"), []byte(meta), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "font.ttf"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	got := overlayFontFamilies()
	if len(got) != len(before)+2 || !slices.Contains(got, "Tour Poster") || !slices.Contains(got, "Tour Script") {
		t.Fatalf("installed families not picked up exactly once: %v", got)
	}
	if !filepath.IsAbs(typefaces.File("Tour Poster", false)) {
		t.Fatal("relative font root must not be applied twice by snapshot rendering")
	}
}

func TestOverlayRandomFontKindsAndSnapshot(t *testing.T) {
	var ops []Operation
	for _, kind := range []string{"text", "callout", SourceTimestamp, DeadAirTally, "rectangle"} {
		ov := Overlay{ID: kind, Kind: kind, Text: "Test", EndUS: 900000, Width: 300, Height: 100, Opacity: 1, Visible: true, Font: "random", FontSize: 45}
		ops = append(ops, Operation{Type: "upsert_overlay", Overlay: &ov})
	}
	d, _, err := Apply(mediaDoc(), ops)
	if err != nil {
		t.Fatal(err)
	}
	var last string
	for _, ov := range d.Overlays {
		if ov.Kind == "rectangle" {
			if ov.Font != "" {
				t.Fatal("non-text layer kept random font")
			}
			continue
		}
		if !CaptionFontKnown(ov.Font) || ov.Font == last {
			t.Fatalf("unexpected %s font: %q after %q", ov.Kind, ov.Font, last)
		}
		last = ov.Font
	}
	snap, err := BuildRenderSnapshot(d, RenderOptions{Scope: "all", Format: "mp4", Quality: "high", CaptionMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	for i, ov := range d.Overlays {
		if snap.Document.Overlays[i].Font != ov.Font {
			t.Fatal("render changed overlay font")
		}
	}
}
