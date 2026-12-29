package stitch

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPictureLookSpecs(t *testing.T) {
	gray, err := (PictureLook{Preset: "grayscale"}).Specs()
	if err != nil {
		t.Fatal(err)
	}
	if len(gray) != 1 || gray[0].Type != "grayscale" {
		t.Fatalf("grayscale specs = %+v", gray)
	}
	noir, err := (PictureLook{Preset: "noir"}).Specs()
	if err != nil {
		t.Fatal(err)
	}
	if len(noir) != 2 || noir[0].Type != "eq" || noir[0].Params["contrast"] != 1.2 || noir[1].Type != "grayscale" {
		t.Fatalf("noir specs = %+v", noir)
	}
	punch, err := (PictureLook{Preset: "punch"}).Specs()
	if err != nil {
		t.Fatal(err)
	}
	if len(punch) != 1 || punch[0].Type != "eq" || punch[0].Params["contrast"] != 1.12 || punch[0].Params["saturation"] != 1.1 {
		t.Fatalf("punch specs = %+v", punch)
	}
	if css := (PictureLook{Preset: "grayscale"}).PreviewCSS(); !strings.Contains(css, "grayscale(1)") {
		t.Fatalf("preview css = %q", css)
	}
}

func TestPictureLookRejectsUnsafeChain(t *testing.T) {
	if err := (PictureLook{Extra: "movie=file.mp4"}).Validate(); err == nil || !strings.Contains(err.Error(), "movie") {
		t.Fatalf("movie chain error = %v", err)
	}
	if err := (PictureLook{Preset: "sparkle"}).Validate(); err == nil {
		t.Fatal("unknown preset was accepted")
	}
}

func TestLookRecipesAreSafeChains(t *testing.T) {
	for _, chain := range []string{
		"hue=s=0",
		"eq=contrast=1.25:saturation=0.85",
		"gblur=sigma=1.5",
		"unsharp=5:5:0.8:5:5:0",
		"vibrance=intensity=0.5",
		"negate",
		"pixelize=w=20:h=20",
		"noise=alls=12:allf=t+u",
		"deband=1thr=0.03:2thr=0.03:3thr=0.03",
		"vignette=a=0.8",
	} {
		if err := (PictureLook{Extra: chain}).Validate(); err != nil {
			t.Fatalf("%s: %v", chain, err)
		}
	}
}

func TestAppendPictureFilters(t *testing.T) {
	out, err := AppendPictureFilters(nil, &PictureLook{Preset: "grayscale"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"grayscale"`) {
		t.Fatalf("appended filters = %s", out)
	}
	out, err = AppendPictureFilters(json.RawMessage(`[{"type":"sharpen","params":{"amount":0.4}}]`), &PictureLook{Preset: "sepia"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"sharpen"`) || !strings.Contains(string(out), `"sepia"`) {
		t.Fatalf("merged filters = %s", out)
	}
	if _, err = AppendPictureFilters(json.RawMessage(`{"type":"crop"}`), &PictureLook{Preset: "grayscale"}); err == nil || !strings.Contains(err.Error(), "cannot take a look") {
		t.Fatalf("non-array filter error = %v", err)
	}
	kept, err := AppendPictureFilters(json.RawMessage(`{"kept":true}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != `{"kept":true}` {
		t.Fatalf("empty look changed the saved filter: %s", kept)
	}
}
