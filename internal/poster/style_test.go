package poster

import (
	"reflect"
	"testing"
)

func TestResolveStyleOrder(t *testing.T) {
	size80 := 80.0
	size40 := 40.0
	width := 6.0
	rot := 12.0
	show := Style{
		Name:     "Anton",
		FontFile: "show.ttf",
		FontSize: &size80,
		Rotation: &rot,
		Outline:  &Outline{Width: &width, Color: str("#ffffff")},
		Fill:     &Fill{Top: str("#ff0000"), Bottom: str("#00ff00")},
	}
	person := Style{Outline: &Outline{Color: str("#010101")}}
	project := Style{FontSize: &size40}
	got := ResolveStyles(show, person, project)
	if got.Outline == nil || got.Outline.Color == nil || *got.Outline.Color != "#010101" {
		t.Fatalf("outline color %+v", got.Outline)
	}
	if got.Outline.Width == nil || *got.Outline.Width != width {
		t.Fatalf("outline width %+v", got.Outline)
	}
	if got.FontSize == nil || *got.FontSize != size40 {
		t.Fatalf("font size %+v", got.FontSize)
	}
	if got.Name != "Anton" || got.FontFile != "show.ttf" {
		t.Fatalf("show labels %+v", got)
	}
	if got.Fill == nil || got.Fill.Top == nil || *got.Fill.Top != "#ff0000" || got.Fill.Bottom == nil || *got.Fill.Bottom != "#00ff00" {
		t.Fatalf("fill %+v", got.Fill)
	}
	if got.Rotation == nil || *got.Rotation != rot {
		t.Fatalf("rotation %+v", got.Rotation)
	}

	blank := ""
	kept := ResolveStyles(show, Style{Outline: &Outline{Color: &blank}, FontFile: ""}, Style{})
	if kept.Outline == nil || kept.Outline.Color == nil || *kept.Outline.Color != "#ffffff" {
		t.Fatalf("empty color wiped the show %+v", kept.Outline)
	}
	if kept.FontSize == nil || *kept.FontSize != size80 || kept.FontFile != "show.ttf" {
		t.Fatalf("empty fields wiped the show %+v", kept)
	}
}

func TestParseStyleNull(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("null"), {}} {
		got, err := ParseStyle(raw)
		if err != nil || !reflect.DeepEqual(got, Style{}) {
			t.Fatalf("%q -> %+v %v", raw, got, err)
		}
	}
	got, err := ParseStyle([]byte(`{"name":"Bebas","font_size":50,"outline":{"width":3,"color":"#abc"}}`))
	if err != nil || got.Name != "Bebas" || got.FontSize == nil || *got.FontSize != 50 {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Outline == nil || got.Outline.Width == nil || *got.Outline.Width != 3 || got.Outline.Color == nil || *got.Outline.Color != "#abc" {
		t.Fatalf("outline %+v", got.Outline)
	}
}

func str(v string) *string { return &v }
