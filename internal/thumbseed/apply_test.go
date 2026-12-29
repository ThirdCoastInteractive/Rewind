package thumbseed

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

var errNilArg = errors.New("nil params")

func TestTemplateParamsRoundTrip(t *testing.T) {
	tmpl := giantFaceTemplate()
	params, err := TemplateParams(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	if params.Key != "giant_face" || params.Name != "Giant face" || params.Description != "" || params.PreviewPath != "" {
		t.Fatalf("params: %+v", params)
	}
	if params.Tags != nil {
		t.Fatalf("tags: %#v", params.Tags)
	}
	got, err := thumbtmpl.ParseTemplate(params.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, tmpl) {
		t.Fatalf("round trip\n got %#v\nwant %#v", got, tmpl)
	}
	for _, aspect := range []string{thumbtmpl.Aspect16x9, thumbtmpl.Aspect9x16} {
		v, ok := got.Variants[aspect]
		if !ok {
			t.Fatalf("missing %s", aspect)
		}
		if len(v.Layers) != 2 {
			t.Fatalf("%s layers: %d", aspect, len(v.Layers))
		}
		if v.Layers[0].Type != thumbtmpl.LayerSubject || v.Layers[0].Slot != thumbtmpl.SlotSubject1 {
			t.Fatalf("%s subject: %+v", aspect, v.Layers[0])
		}
		if v.Layers[1].Type != thumbtmpl.LayerText || v.Layers[1].Text != "{hook}" || v.Layers[1].Shadow.Width != 0 {
			t.Fatalf("%s text: %+v", aspect, v.Layers[1])
		}
	}

	fake := &memStore{}
	if err := Apply(context.Background(), fake, []thumbtmpl.Template{tmpl}, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.templates) != 1 || len(fake.themes) != 0 {
		t.Fatalf("recorded templates=%d themes=%d", len(fake.templates), len(fake.themes))
	}
	if !bytes.Equal(fake.templates[0].Spec, params.Spec) {
		t.Fatal("fake did not record the spec")
	}
}

func TestTemplateParamsRejectsInvalid(t *testing.T) {
	_, err := TemplateParams(thumbtmpl.Template{SpecVersion: 1, Key: "giant_face", Name: "Giant face"})
	if err == nil {
		t.Fatal("template with no variants was accepted")
	}
}

func TestThemeParamsNullIDs(t *testing.T) {
	theme := comedyTheme()
	params, err := ThemeParams(theme)
	if err != nil {
		t.Fatal(err)
	}
	if params.Key != "comedy" || params.Name != "Comedy" {
		t.Fatalf("params: %+v", params)
	}
	if params.ShowCreatorID.Valid || params.ChannelID.Valid {
		t.Fatalf("ids should be null: creator=%+v channel=%+v", params.ShowCreatorID, params.ChannelID)
	}
	if params.ShowCreatorID != (pgtype.UUID{}) || params.ChannelID != (pgtype.UUID{}) {
		t.Fatalf("null ids: creator=%+v channel=%+v", params.ShowCreatorID, params.ChannelID)
	}
	got, err := thumbtmpl.ParseTheme(params.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, theme) {
		t.Fatalf("round trip\n got %#v\nwant %#v", got, theme)
	}
}

func TestThemeParamsUUIDs(t *testing.T) {
	const creatorID = "77dd420f-36ba-4a80-84d6-3cda5047ffae"
	const channelID = "db5cb04e-da58-4b15-a44d-13759023521d"
	theme := comedyTheme()
	theme.ShowCreatorID = creatorID
	theme.ChannelID = channelID
	params, err := ThemeParams(theme)
	if err != nil {
		t.Fatal(err)
	}
	wantCreator := pgtype.UUID{Bytes: uuid.MustParse(creatorID), Valid: true}
	wantChannel := pgtype.UUID{Bytes: uuid.MustParse(channelID), Valid: true}
	if params.ShowCreatorID != wantCreator {
		t.Fatalf("creator: %+v", params.ShowCreatorID)
	}
	if params.ChannelID != wantChannel {
		t.Fatalf("channel: %+v", params.ChannelID)
	}
	got, err := thumbtmpl.ParseTheme(params.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, theme) {
		t.Fatalf("round trip\n got %#v\nwant %#v", got, theme)
	}
}

func TestThemeParamsRejectsInvalidUUID(t *testing.T) {
	theme := comedyTheme()
	theme.ChannelID = "not-a-uuid"
	if _, err := ThemeParams(theme); err == nil {
		t.Fatal("invalid channel id was accepted")
	}
}

func TestApplyNilStore(t *testing.T) {
	err := Apply(context.Background(), nil, []thumbtmpl.Template{giantFaceTemplate()}, []thumbtmpl.Theme{comedyTheme()})
	if err == nil {
		t.Fatal("nil store was accepted")
	}
}

func TestApplyUpsertsThemeThenTemplate(t *testing.T) {
	tmpl := giantFaceTemplate()
	theme := comedyTheme()
	fake := &memStore{}
	if err := Apply(context.Background(), fake, []thumbtmpl.Template{tmpl}, []thumbtmpl.Theme{theme}); err != nil {
		t.Fatal(err)
	}
	if len(fake.themes) != 1 || len(fake.templates) != 1 {
		t.Fatalf("themes=%d templates=%d", len(fake.themes), len(fake.templates))
	}
	if len(fake.order) != 2 || fake.order[0] != "theme" || fake.order[1] != "template" {
		t.Fatalf("order: %#v", fake.order)
	}
	if fake.themes[0].Key != "comedy" || fake.templates[0].Key != "giant_face" {
		t.Fatalf("keys theme=%s template=%s", fake.themes[0].Key, fake.templates[0].Key)
	}
	if _, err := thumbtmpl.ParseTheme(fake.themes[0].Body); err != nil {
		t.Fatal(err)
	}
	if _, err := thumbtmpl.ParseTemplate(fake.templates[0].Spec); err != nil {
		t.Fatal(err)
	}
}

func giantFaceTemplate() thumbtmpl.Template {
	layers := []thumbtmpl.Layer{
		{
			Type:   thumbtmpl.LayerSubject,
			Slot:   thumbtmpl.SlotSubject1,
			Anchor: thumbtmpl.AnchorCenter,
			X:      0.5,
			Y:      0.46,
			W:      0.78,
			H:      0.9,
		},
		{
			Type:   thumbtmpl.LayerText,
			Slot:   thumbtmpl.SlotHook,
			Text:   "{hook}",
			Anchor: thumbtmpl.AnchorBottom,
			X:      0.5,
			Y:      0.9,
			W:      0.86,
			H:      0.22,
			Size:   thumbtmpl.HookDefaultSizeFrac,
			Shadow: thumbtmpl.FX{Width: 0},
		},
	}
	variant := thumbtmpl.Variant{
		Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#111111"},
		Layers:     layers,
	}
	return thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "giant_face",
		Name:        "Giant face",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: variant,
			thumbtmpl.Aspect9x16: variant,
		},
	}
}

func comedyTheme() thumbtmpl.Theme {
	return thumbtmpl.Theme{
		Key:     "comedy",
		Name:    "Comedy",
		Accent:  "#FFD400",
		Fill:    "#FFFFFF",
		Outline: "#111111",
		Fonts:   []string{"Anton"},
	}
}

type memStore struct {
	themes    []db.SeedShowThemeParams
	templates []db.UpsertThumbnailTemplateParams
	order     []string
}

func (m *memStore) SeedShowTheme(ctx context.Context, arg *db.SeedShowThemeParams) (*db.ShowTheme, error) {
	if arg == nil {
		return nil, errNilArg
	}
	m.themes = append(m.themes, *arg)
	m.order = append(m.order, "theme")
	return &db.ShowTheme{Key: arg.Key, Name: arg.Name, Body: arg.Body}, nil
}

func (m *memStore) UpsertThumbnailTemplate(ctx context.Context, arg *db.UpsertThumbnailTemplateParams) (*db.ThumbnailTemplate, error) {
	if arg == nil {
		return nil, errNilArg
	}
	m.templates = append(m.templates, *arg)
	m.order = append(m.order, "template")
	return &db.ThumbnailTemplate{Key: arg.Key, Name: arg.Name, Spec: arg.Spec}, nil
}
