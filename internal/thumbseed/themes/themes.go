// Package themes holds the nine show palettes for the thumbnail seed library.
package themes

import (
	"encoding/json"
	"fmt"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

// Themes returns the nine show palettes in thumbtmpl.ThemeKeys order.
// Each value is JSON-marshaled and passed through thumbtmpl.ParseTheme.
func Themes() []thumbtmpl.Theme {
	specs := themeSpecs()
	out := make([]thumbtmpl.Theme, 0, len(specs))
	for _, spec := range specs {
		out = append(out, mustParse(spec))
	}
	return out
}

func mustParse(spec thumbtmpl.Theme) thumbtmpl.Theme {
	raw, err := json.Marshal(spec)
	if err != nil {
		panic(fmt.Sprintf("theme %s: %v", spec.Key, err))
	}
	parsed, err := thumbtmpl.ParseTheme(raw)
	if err != nil {
		panic(fmt.Sprintf("theme %s: %v", spec.Key, err))
	}
	return parsed
}

func themeSpecs() []thumbtmpl.Theme {
	none := thumbtmpl.Grade{Kind: thumbtmpl.GradeNone}
	return []thumbtmpl.Theme{
		{
			Key:              "kino",
			Name:             "Kino Casino",
			ShowCreatorID:    "77dd420f-36ba-4a80-84d6-3cda5047ffae",
			ChannelID:        "db5cb04e-da58-4b15-a44d-13759023521d",
			Accent:           "#E8B923",
			Fill:             "#FFFFFF",
			Outline:          "#14110A",
			Fonts:            []string{"Anton", "Bangers"},
			Grade:            none,
			AllowedTemplates: []string{"giant_face", "reaction_inset", "tabloid", "meme_chaos", "callout", "vs_split", "scoreboard", "bobblehead"},
		},
		{
			Key:              "redbar",
			Name:             "Redbar",
			ShowCreatorID:    "6eb090b3-7aa3-4f0b-8726-ce7b1edefd61",
			Accent:           "#E10600",
			Fill:             "#FFFFFF",
			Outline:          "#111111",
			Fonts:            []string{"Anton", "Archivo Black"},
			Grade:            none,
			AllowedTemplates: []string{"tabloid", "news_ticker", "callout", "evidence_board", "noir_accent", "giant_face", "quote_card", "minimal"},
		},
		{
			Key:              "gomezsphere",
			Name:             "Gomezsphere",
			ShowCreatorID:    "397f9c2b-2bca-487f-a1c8-826b32592962",
			Accent:           "#F5C518",
			Fill:             "#FFFFFF",
			Outline:          "#1A1A1A",
			Fonts:            []string{"Bangers", "Luckiest Guy"},
			Grade:            none,
			AllowedTemplates: []string{"quote_card", "giant_face", "reaction_inset", "meme_chaos", "minimal", "bobblehead", "callout", "before_after"},
		},
		{
			Key:              "hate_watch",
			Name:             "Hate Watch",
			ShowCreatorID:    "c03105cd-9dbd-4ab7-bfd1-0613d68b8001",
			ChannelID:        "8619efa5-6a46-48c2-a3dd-d8bf35985cc6",
			Accent:           "#FF3B30",
			Fill:             "#F4F1EA",
			Outline:          "#1C1C1C",
			Fonts:            []string{"Archivo Black", "Anton"},
			Grade:            none,
			AllowedTemplates: []string{"evidence_board", "noir_accent", "tabloid", "callout", "news_ticker", "giant_face", "quote_card", "reaction_inset"},
		},
		{
			Key:              "ohnepixel",
			Name:             "ohnepixel",
			ShowCreatorID:    "876890e2-0d03-44f4-a8c9-720db0dc319c",
			Accent:           "#21C45A",
			Fill:             "#FFFFFF",
			Outline:          "#0E1A12",
			Fonts:            []string{"Oswald", "Anton"},
			Grade:            none,
			AllowedTemplates: []string{"scoreboard", "vs_split", "giant_face", "minimal", "closeup_glow", "news_ticker", "callout", "before_after"},
		},
		{
			Key:              "ben_avery",
			Name:             "Ben Avery",
			ShowCreatorID:    "74a8502f-a33f-4d24-8454-c7e2fa958eae",
			ChannelID:        "17733ca8-1959-40f1-9c37-492499c37643",
			Accent:           "#FF5A1F",
			Fill:             "#FFF8F0",
			Outline:          "#1B120E",
			Fonts:            []string{"Montserrat ExtraBold", "Anton"},
			Grade:            none,
			AllowedTemplates: []string{"reaction_inset", "giant_face", "quote_card", "vs_split", "minimal", "meme_chaos", "callout", "bobblehead"},
		},
		{
			Key:              "lemon_party",
			Name:             "Lemon",
			ShowCreatorID:    "f0c9d193-bc99-4abc-83a8-3e8179d3bf63",
			Accent:           "#C6FF00",
			Fill:             "#FFFFFF",
			Outline:          "#111111",
			Fonts:            []string{"Luckiest Guy", "Bangers"},
			Grade:            none,
			AllowedTemplates: []string{"meme_chaos", "bobblehead", "giant_face", "reaction_inset", "tabloid", "vs_split", "callout", "before_after"},
		},
		{
			Key:              "quartering",
			Name:             "Quartering",
			ShowCreatorID:    "4d86c2ff-a604-411a-a950-8ae3094bd481",
			Accent:           "#3D7EFF",
			Fill:             "#FFFFFF",
			Outline:          "#0D1B2A",
			Fonts:            []string{"Oswald", "Archivo Black"},
			Grade:            none,
			AllowedTemplates: []string{"news_ticker", "callout", "giant_face", "evidence_board", "noir_accent", "quote_card", "minimal", "reaction_inset"},
		},
		{
			Key:              "comedy",
			Name:             "Comedy",
			Accent:           "#FFD400",
			Fill:             "#FFFFFF",
			Outline:          "#111111",
			Fonts:            []string{"Anton"},
			Grade:            none,
			AllowedTemplates: append([]string(nil), thumbtmpl.SeedKeys...),
		},
	}
}
