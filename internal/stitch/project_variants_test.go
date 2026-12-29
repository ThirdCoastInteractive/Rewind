package stitch

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func variantFixture() []byte {
	return []byte(`{"A":{"title":"live","thumbnail_asset_id":"asset-a"},"B":{"title":"alt","thumbnail_asset_id":"asset-b"},"C":{"title":"third","thumbnail_asset_id":"asset-c"}}`)
}

func TestApplyProjectVariantBLeavesA(t *testing.T) {
	thumb := "asset-b2"
	_, got, err := ApplyProjectVariant(variantFixture(), "B", nil, &thumb)
	if err != nil {
		t.Fatal(err)
	}
	if got.A.Title != "live" || got.A.ThumbnailAssetID != "asset-a" {
		t.Fatalf("A changed: %+v", got.A)
	}
	if got.B.Title != "alt" || got.B.ThumbnailAssetID != "asset-b2" {
		t.Fatalf("B partial update wiped the other field: %+v", got.B)
	}
	if got.C.Title != "third" || got.C.ThumbnailAssetID != "asset-c" {
		t.Fatalf("C changed: %+v", got.C)
	}
}

func TestApplyProjectVariantPartialDoesNotWipe(t *testing.T) {
	title := "alt-2"
	_, got, err := ApplyProjectVariant(variantFixture(), "b", &title, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.B.Title != "alt-2" || got.B.ThumbnailAssetID != "asset-b" {
		t.Fatalf("nil thumbnail wiped B: %+v", got.B)
	}
	if got.A.Title != "live" || got.A.ThumbnailAssetID != "asset-a" {
		t.Fatalf("A changed: %+v", got.A)
	}
	empty := ""
	_, cleared, err := ApplyProjectVariant(variantFixture(), "B", nil, &empty)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.B.ThumbnailAssetID != "" || cleared.B.Title != "alt" || cleared.A.ThumbnailAssetID != "asset-a" {
		t.Fatalf("empty thumbnail cleared another field: %+v", cleared)
	}
}

func TestProjectVariantsReadBackAllThree(t *testing.T) {
	title := "only-c"
	out, got, err := ApplyProjectVariant(variantFixture(), "C", &title, nil)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseProjectVariants(out)
	if err != nil {
		t.Fatal(err)
	}
	if parsed != got {
		t.Fatalf("read back %+v, wrote %+v", parsed, got)
	}
	if parsed.A.Title != "live" || parsed.B.Title != "alt" || parsed.C.Title != "only-c" || parsed.C.ThumbnailAssetID != "asset-c" {
		t.Fatalf("slots = %+v", parsed)
	}
	again, err := ParseProjectVariants([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if again.A.Title != "" || again.B.ThumbnailAssetID != "" || again.C.Title != "" {
		t.Fatalf("empty doc = %+v", again)
	}
}

func TestVariantThumbnailAssetParsesUUID(t *testing.T) {
	id := "cdb19886-3957-574e-8a8c-bbbad390e460"
	doc := []byte(`{"A":{"title":"","thumbnail_asset_id":"` + id + `"},"B":{"title":"","thumbnail_asset_id":""},"C":{"title":"","thumbnail_asset_id":"asset-c"}}`)
	got, ok := VariantThumbnailAsset(doc, "A")
	if !ok {
		t.Fatal("missing A pin")
	}
	var want pgtype.UUID
	if err := want.Scan(id); err != nil || got != want {
		t.Fatalf("pin = %v want %v (%v)", got, want, err)
	}
	if _, ok = VariantThumbnailAsset(doc, "B"); ok {
		t.Fatal("empty B pin was accepted")
	}
	if _, ok = VariantThumbnailAsset(doc, "C"); ok {
		t.Fatal("non-uuid C pin was accepted")
	}
}

func TestApplyProjectVariantDefaultEditsA(t *testing.T) {
	title := "renamed"
	_, got, err := ApplyProjectVariant(variantFixture(), "", &title, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.A.Title != "renamed" || got.A.ThumbnailAssetID != "asset-a" {
		t.Fatalf("default variant did not edit only A's title: %+v", got.A)
	}
	if got.B.Title != "alt" || got.B.ThumbnailAssetID != "asset-b" || got.C.Title != "third" {
		t.Fatalf("default variant touched another slot: %+v", got)
	}
	_, explicit, err := ApplyProjectVariant(variantFixture(), "A", &title, nil)
	if err != nil {
		t.Fatal(err)
	}
	if explicit.A != got.A || explicit.B != got.B || explicit.C != got.C {
		t.Fatalf("explicit A = %+v, default = %+v", explicit, got)
	}
}

func TestProjectVariantJSONShape(t *testing.T) {
	out, _, err := ApplyProjectVariant(nil, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"A":{"title":"","thumbnail_asset_id":""},"B":{"title":"","thumbnail_asset_id":""},"C":{"title":"","thumbnail_asset_id":""}}`
	if string(out) != want {
		t.Fatalf("shape %s", out)
	}
	if _, _, err = ApplyProjectVariant(variantFixture(), "D", nil, nil); err == nil {
		t.Fatal("variant D accepted")
	}
}

func TestOverlayVariantAOnlyWhenEmpty(t *testing.T) {
	stored := ProjectVariants{
		B: VariantFields{Title: "alt", ThumbnailAssetID: "asset-b"},
		C: VariantFields{Title: "third", ThumbnailAssetID: "asset-c"},
	}
	got := OverlayVariantA(stored, "Live title", "asset-live")
	if got.A.Title != "Live title" || got.A.ThumbnailAssetID != "asset-live" {
		t.Fatalf("empty A was not overlaid: %+v", got.A)
	}
	if got.B != stored.B || got.C != stored.C {
		t.Fatalf("overlay touched B or C: %+v", got)
	}
	stored.A = VariantFields{Title: "custom", ThumbnailAssetID: "asset-a"}
	got = OverlayVariantA(stored, "Live title", "asset-live")
	if got.A.Title != "custom" || got.A.ThumbnailAssetID != "asset-a" {
		t.Fatalf("non-empty A was replaced: %+v", got.A)
	}
}
