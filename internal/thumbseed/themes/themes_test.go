package themes

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestThemes(t *testing.T) {
	got := Themes()
	if len(got) != len(thumbtmpl.ThemeKeys) || len(thumbtmpl.ThemeKeys) != 9 {
		t.Fatalf("count %d catalog %d", len(got), len(thumbtmpl.ThemeKeys))
	}
	type want struct {
		name, creator, channel, accent, fill, outline string
		fonts, allowed                                []string
	}
	wants := []want{
		{
			name: "Kino Casino", creator: "77dd420f-36ba-4a80-84d6-3cda5047ffae", channel: "db5cb04e-da58-4b15-a44d-13759023521d",
			accent: "#E8B923", fill: "#FFFFFF", outline: "#14110A",
			fonts:   []string{"Anton", "Bangers"},
			allowed: []string{"giant_face", "reaction_inset", "tabloid", "meme_chaos", "callout", "vs_split", "scoreboard", "bobblehead"},
		},
		{
			name: "Redbar", creator: "6eb090b3-7aa3-4f0b-8726-ce7b1edefd61",
			accent: "#E10600", fill: "#FFFFFF", outline: "#111111",
			fonts:   []string{"Anton", "Archivo Black"},
			allowed: []string{"tabloid", "news_ticker", "callout", "evidence_board", "noir_accent", "giant_face", "quote_card", "minimal"},
		},
		{
			name: "Gomezsphere", creator: "397f9c2b-2bca-487f-a1c8-826b32592962",
			accent: "#F5C518", fill: "#FFFFFF", outline: "#1A1A1A",
			fonts:   []string{"Bangers", "Luckiest Guy"},
			allowed: []string{"quote_card", "giant_face", "reaction_inset", "meme_chaos", "minimal", "bobblehead", "callout", "before_after"},
		},
		{
			name: "Hate Watch", creator: "c03105cd-9dbd-4ab7-bfd1-0613d68b8001", channel: "8619efa5-6a46-48c2-a3dd-d8bf35985cc6",
			accent: "#FF3B30", fill: "#F4F1EA", outline: "#1C1C1C",
			fonts:   []string{"Archivo Black", "Anton"},
			allowed: []string{"evidence_board", "noir_accent", "tabloid", "callout", "news_ticker", "giant_face", "quote_card", "reaction_inset"},
		},
		{
			name: "ohnepixel", creator: "876890e2-0d03-44f4-a8c9-720db0dc319c",
			accent: "#21C45A", fill: "#FFFFFF", outline: "#0E1A12",
			fonts:   []string{"Oswald", "Anton"},
			allowed: []string{"scoreboard", "vs_split", "giant_face", "minimal", "closeup_glow", "news_ticker", "callout", "before_after"},
		},
		{
			name: "Ben Avery", creator: "74a8502f-a33f-4d24-8454-c7e2fa958eae", channel: "17733ca8-1959-40f1-9c37-492499c37643",
			accent: "#FF5A1F", fill: "#FFF8F0", outline: "#1B120E",
			fonts:   []string{"Montserrat ExtraBold", "Anton"},
			allowed: []string{"reaction_inset", "giant_face", "quote_card", "vs_split", "minimal", "meme_chaos", "callout", "bobblehead"},
		},
		{
			name: "Lemon", creator: "f0c9d193-bc99-4abc-83a8-3e8179d3bf63",
			accent: "#C6FF00", fill: "#FFFFFF", outline: "#111111",
			fonts:   []string{"Luckiest Guy", "Bangers"},
			allowed: []string{"meme_chaos", "bobblehead", "giant_face", "reaction_inset", "tabloid", "vs_split", "callout", "before_after"},
		},
		{
			name: "Quartering", creator: "4d86c2ff-a604-411a-a950-8ae3094bd481",
			accent: "#3D7EFF", fill: "#FFFFFF", outline: "#0D1B2A",
			fonts:   []string{"Oswald", "Archivo Black"},
			allowed: []string{"news_ticker", "callout", "giant_face", "evidence_board", "noir_accent", "quote_card", "minimal", "reaction_inset"},
		},
		{
			name:   "Comedy",
			accent: "#FFD400", fill: "#FFFFFF", outline: "#111111",
			fonts:   []string{"Anton"},
			allowed: append([]string(nil), thumbtmpl.SeedKeys...),
		},
	}
	if len(wants[8].allowed) != 15 {
		t.Fatalf("seed catalog length %d", len(wants[8].allowed))
	}
	seed := map[string]bool{}
	for _, key := range thumbtmpl.SeedKeys {
		seed[key] = true
	}
	for i, theme := range got {
		w := wants[i]
		if theme.Key != thumbtmpl.ThemeKeys[i] || theme.Key != []string{"kino", "redbar", "gomezsphere", "hate_watch", "ohnepixel", "ben_avery", "lemon_party", "quartering", "comedy"}[i] {
			t.Fatalf("key %d: got %s", i, theme.Key)
		}
		if theme.Name != w.name || theme.ShowCreatorID != w.creator || theme.ChannelID != w.channel {
			t.Fatalf("%s identity: name %q creator %q channel %q", theme.Key, theme.Name, theme.ShowCreatorID, theme.ChannelID)
		}
		if theme.Accent != w.accent || theme.Fill != w.fill || theme.Outline != w.outline {
			t.Fatalf("%s colors: %s %s %s", theme.Key, theme.Accent, theme.Fill, theme.Outline)
		}
		if !slices.Equal(theme.Fonts, w.fonts) {
			t.Fatalf("%s fonts %v", theme.Key, theme.Fonts)
		}
		if len(theme.Fonts) == 0 {
			t.Fatalf("%s has no fonts", theme.Key)
		}
		for _, font := range theme.Fonts {
			if err := thumbtmpl.FontAllowed(font, thumbtmpl.BundledFonts); err != nil {
				t.Fatalf("%s: %v", theme.Key, err)
			}
		}
		if !slices.Equal(theme.AllowedTemplates, w.allowed) {
			t.Fatalf("%s templates %v", theme.Key, theme.AllowedTemplates)
		}
		for _, key := range theme.AllowedTemplates {
			if !seed[key] {
				t.Fatalf("%s template %s is not a seed key", theme.Key, key)
			}
		}
		if theme.Key == "comedy" {
			if len(theme.AllowedTemplates) != 15 || theme.ShowCreatorID != "" || theme.ChannelID != "" {
				t.Fatalf("comedy templates %d creator %q channel %q", len(theme.AllowedTemplates), theme.ShowCreatorID, theme.ChannelID)
			}
		} else if len(theme.AllowedTemplates) != 8 {
			t.Fatalf("%s template count %d", theme.Key, len(theme.AllowedTemplates))
		}
		if theme.LogoAsset != "" || theme.StickerPack != "" {
			t.Fatalf("%s unexpected asset", theme.Key)
		}
		if theme.Grade.Kind != "" && theme.Grade.Kind != thumbtmpl.GradeNone {
			t.Fatalf("%s grade %q", theme.Key, theme.Grade.Kind)
		}
		raw, err := json.Marshal(theme)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := thumbtmpl.ParseTheme(raw)
		if err != nil {
			t.Fatalf("%s round trip: %v", theme.Key, err)
		}
		if !reflect.DeepEqual(parsed, theme) {
			t.Fatalf("%s round trip changed the theme", theme.Key)
		}
	}
}
