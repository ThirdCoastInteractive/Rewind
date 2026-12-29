// Package templates holds the fifteen thumbnail seed compositions.
package templates

import (
	"encoding/json"
	"fmt"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

const (
	accent = "{accent}"
	fill   = "{fill}"
	ink    = "{outline}"
	face   = "{font}"

	// field is the solid dark ground. Background colors cannot carry theme tokens.
	field = "#111111"
	// tabloidRed is the masthead. It is the one color that is the layout.
	tabloidRed = "#C8102E"
)

// Templates returns the fifteen seed compositions in thumbtmpl.SeedKeys order.
// Each value is JSON-marshaled and passed through thumbtmpl.ParseTemplate.
func Templates() []thumbtmpl.Template {
	specs := []thumbtmpl.Template{
		giantFace(),
		vsSplit(),
		reactionInset(),
		tabloid(),
		noirAccent(),
		callout(),
		minimal(),
		evidenceBoard(),
		newsTicker(),
		memeChaos(),
		bobblehead(),
		beforeAfter(),
		closeupGlow(),
		quoteCard(),
		scoreboard(),
	}
	out := make([]thumbtmpl.Template, 0, len(specs))
	for _, spec := range specs {
		out = append(out, mustParse(spec))
	}
	return out
}

func mustParse(spec thumbtmpl.Template) thumbtmpl.Template {
	raw, err := json.Marshal(spec)
	if err != nil {
		panic(fmt.Sprintf("template %s: %v", spec.Key, err))
	}
	parsed, err := thumbtmpl.ParseTemplate(raw)
	if err != nil {
		panic(fmt.Sprintf("template %s: %v", spec.Key, err))
	}
	return parsed
}

func spec(key, name, desc, reflow string, tags []string, wide, tall thumbtmpl.Variant) thumbtmpl.Template {
	return thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         key,
		Name:        name,
		Description: desc,
		Tags:        tags,
		Reflow:      reflow,
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: wide,
			thumbtmpl.Aspect9x16: tall,
		},
	}
}

func giantFace() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgBlur(),
		Layers: []thumbtmpl.Layer{
			subj("face", thumbtmpl.SlotSubject1, 0.70, 0.50, 0.60, 1, thumbtmpl.MaskSubject),
			hook("hook", "{hook}", 0.20, 0.50, 0.34, 0.62, 0.22, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("face", thumbtmpl.SlotSubject1, 0.50, 0.31, 1, 0.62, thumbtmpl.MaskSubject),
			hook("hook", "{hook}", 0.40, 0.80, 0.72, 0.24, 0.15, fill),
		},
	}
	return spec("giant_face", "Giant Face", "A face fills most of the frame with the hook on the open side.", thumbtmpl.ReflowScale, []string{"face", "reaction"}, wide, tall)
}

func vsSplit() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("left", thumbtmpl.SlotSubject1, 0.25, 0.50, 0.50, 1, ""),
			subj("right", thumbtmpl.SlotSubject2, 0.75, 0.50, 0.50, 1, ""),
			rotated(shape("seam", thumbtmpl.ShapeBar, ink, 0.50, 0.50, 0.03, 1.4), -28),
			circle("burst", thumbtmpl.ShapeBurst, accent, thumbtmpl.Aspect16x9, 0.50, 0.50, 0.46),
			line("vs", "VS", "", 0.50, 0.50, 0.22, 0.22, 0.11, ink),
			hook("hook", "{hook}", 0.50, 0.12, 0.72, 0.16, 0.11, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("top", thumbtmpl.SlotSubject1, 0.50, 0.28, 1, 0.56, ""),
			subj("bottom", thumbtmpl.SlotSubject2, 0.50, 0.72, 1, 0.56, ""),
			rotated(shape("seam", thumbtmpl.ShapeBar, ink, 0.50, 0.50, 1.35, 0.02), -18),
			circle("burst", thumbtmpl.ShapeBurst, accent, thumbtmpl.Aspect9x16, 0.50, 0.50, 0.16),
			line("vs", "VS", "", 0.50, 0.50, 0.36, 0.10, 0.08, ink),
			hook("hook", "{hook}", 0.50, 0.08, 0.80, 0.10, 0.08, fill),
		},
	}
	return spec("vs_split", "Versus Split", "Two subjects on a diagonal split around a VS burst.", thumbtmpl.ReflowStack, []string{"vs", "split"}, wide, tall)
}

func reactionInset() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgBlur(),
		Layers: []thumbtmpl.Layer{
			subj("reaction", thumbtmpl.SlotSubject1, 0.36, 0.54, 0.62, 0.88, thumbtmpl.MaskSubject),
			shape("inset_mat", thumbtmpl.ShapeBar, fill, 0.80, 0.70, 0.32, 0.42),
			frame("inset", thumbtmpl.SlotSubject2, 0.80, 0.70, 0.28, 0.36),
			hook("hook", "{hook}", 0.22, 0.16, 0.36, 0.22, 0.12, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgBlur(),
		Layers: []thumbtmpl.Layer{
			subj("reaction", thumbtmpl.SlotSubject1, 0.50, 0.32, 1, 0.76, thumbtmpl.MaskSubject),
			shape("inset_mat", thumbtmpl.ShapeBar, fill, 0.68, 0.82, 0.48, 0.26),
			frame("inset", thumbtmpl.SlotSubject2, 0.68, 0.82, 0.42, 0.20),
			hook("hook", "{hook}", 0.36, 0.07, 0.60, 0.10, 0.08, fill),
		},
	}
	return spec("reaction_inset", "Reaction Inset", "A cutout reaction with a second frame inset.", thumbtmpl.ReflowScale, []string{"reaction"}, wide, tall)
}

func tabloid() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgTex("red_tabloid"),
		Layers: []thumbtmpl.Layer{
			subj("story", thumbtmpl.SlotSubject1, 0.68, 0.68, 0.56, 0.60, thumbtmpl.MaskSubject),
			shape("rule", thumbtmpl.ShapeBar, ink, 0.50, 0.20, 1, 0.24),
			shape("mast", thumbtmpl.ShapeBanner, tabloidRed, 0.50, 0.20, 0.94, 0.30),
			hook("hook", "{hook}", 0.50, 0.20, 0.72, 0.18, 0.16, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgTex("red_tabloid"),
		Layers: []thumbtmpl.Layer{
			subj("story", thumbtmpl.SlotSubject1, 0.50, 0.64, 0.92, 0.64, thumbtmpl.MaskSubject),
			shape("rule", thumbtmpl.ShapeBar, ink, 0.50, 0.13, 1, 0.16),
			shape("mast", thumbtmpl.ShapeBanner, tabloidRed, 0.50, 0.13, 0.96, 0.18),
			hook("hook", "{hook}", 0.50, 0.13, 0.80, 0.12, 0.10, fill),
		},
	}
	return spec("tabloid", "Tabloid", "A red masthead and a bold hook over the story.", thumbtmpl.ReflowScale, []string{"tabloid"}, wide, tall)
}

func noirAccent() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			circle("chip", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect16x9, 0.80, 0.30, 0.28),
			withGradeBW(subj("portrait", thumbtmpl.SlotSubject1, 0.34, 0.50, 0.46, 0.94, thumbtmpl.MaskSubject)),
			hook("hook", "{hook}", 0.78, 0.68, 0.34, 0.26, 0.13, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			circle("chip", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect9x16, 0.86, 0.20, 0.12),
			withGradeBW(subj("portrait", thumbtmpl.SlotSubject1, 0.42, 0.42, 0.62, 0.50, thumbtmpl.MaskSubject)),
			hook("hook", "{hook}", 0.40, 0.80, 0.68, 0.16, 0.10, fill),
		},
	}
	return spec("noir_accent", "Noir Accent", "A black and white portrait with one accent circle.", thumbtmpl.ReflowScale, []string{"portrait"}, wide, tall)
}

func callout() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgBlur(),
		Layers: []thumbtmpl.Layer{
			subj("subject", thumbtmpl.SlotSubject1, 0.32, 0.56, 0.52, 0.82, thumbtmpl.MaskSubject),
			circle("bubble", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect16x9, 0.78, 0.34, 0.30),
			rotated(shape("arrow", thumbtmpl.ShapeArrow, fill, 0.58, 0.46, 0.14, 0.10), 180),
			hook("hook", "{hook}", 0.78, 0.34, 0.16, 0.16, 0.08, ink),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("subject", thumbtmpl.SlotSubject1, 0.50, 0.28, 0.86, 0.40, thumbtmpl.MaskSubject),
			circle("bubble", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect9x16, 0.50, 0.76, 0.24),
			rotated(shape("arrow", thumbtmpl.ShapeArrow, fill, 0.50, 0.54, 0.20, 0.05), 90),
			hook("hook", "{hook}", 0.50, 0.76, 0.30, 0.12, 0.08, ink),
		},
	}
	return spec("callout", "Callout", "A circle and arrow call out a short hook.", thumbtmpl.ReflowScale, []string{"callout"}, wide, tall)
}

func minimal() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("face", thumbtmpl.SlotSubject1, 0.50, 0.34, 0.52*9/16, 0.52, thumbtmpl.MaskFace),
			hook("hook", "{hook}", 0.40, 0.82, 0.70, 0.30, 0.24, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("face", thumbtmpl.SlotSubject1, 0.50, 0.28, 0.42*16/9, 0.42, thumbtmpl.MaskFace),
			hook("hook", "{hook}", 0.46, 0.70, 0.84, 0.32, 0.18, fill),
		},
	}
	return spec("minimal", "Minimal", "A tight face crop and one huge hook.", thumbtmpl.ReflowScale, []string{"minimal", "face"}, wide, tall)
}

func evidenceBoard() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgTex("paper"),
		Layers: []thumbtmpl.Layer{
			rotated(shape("mat_a", thumbtmpl.ShapeBar, fill, 0.30, 0.56, 0.36, 0.58), -8),
			rotated(withPolaroid(frame("shot_a", thumbtmpl.SlotSubject1, 0.30, 0.50, 0.30, 0.42)), -8),
			rotated(shape("mat_b", thumbtmpl.ShapeBar, fill, 0.72, 0.54, 0.34, 0.56), 7),
			rotated(withPolaroid(frame("shot_b", thumbtmpl.SlotSubject2, 0.72, 0.48, 0.28, 0.40)), 7),
			shape("string", thumbtmpl.ShapeBar, ink, 0.51, 0.48, 0.14, 0.012),
			circle("pin_a", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect16x9, 0.30, 0.26, 0.07),
			circle("pin_b", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect16x9, 0.72, 0.24, 0.07),
			hook("hook", "{hook}", 0.50, 0.08, 0.70, 0.12, 0.09, ink),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgTex("paper"),
		Layers: []thumbtmpl.Layer{
			rotated(shape("mat_a", thumbtmpl.ShapeBar, fill, 0.50, 0.30, 0.78, 0.32), -7),
			rotated(withPolaroid(frame("shot_a", thumbtmpl.SlotSubject1, 0.50, 0.27, 0.70, 0.24)), -7),
			rotated(shape("mat_b", thumbtmpl.ShapeBar, fill, 0.50, 0.70, 0.78, 0.30), 6),
			rotated(withPolaroid(frame("shot_b", thumbtmpl.SlotSubject2, 0.50, 0.67, 0.70, 0.22)), 6),
			shape("string", thumbtmpl.ShapeBar, ink, 0.50, 0.48, 0.012, 0.16),
			circle("pin_a", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect9x16, 0.50, 0.14, 0.045),
			circle("pin_b", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect9x16, 0.50, 0.54, 0.045),
			hook("hook", "{hook}", 0.50, 0.05, 0.80, 0.07, 0.08, ink),
		},
	}
	return spec("evidence_board", "Evidence Board", "Two pinned polaroids joined by string.", thumbtmpl.ReflowScale, []string{"evidence"}, wide, tall)
}

func newsTicker() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgTex("newsroom"),
		Layers: []thumbtmpl.Layer{
			subj("story", thumbtmpl.SlotSubject1, 0.50, 0.44, 1, 0.64, ""),
			shape("chyron", thumbtmpl.ShapeBar, ink, 0.50, 0.10, 1, 0.16),
			hook("hook", "{hook}", 0.36, 0.10, 0.62, 0.12, 0.10, fill),
			shape("ticker", thumbtmpl.ShapeBar, accent, 0.50, 0.92, 1, 0.16),
			line("live", "LIVE", "", 0.10, 0.92, 0.14, 0.10, 0.08, ink),
			line("show", "{show_name}", thumbtmpl.SlotShowName, 0.30, 0.92, 0.24, 0.10, 0.08, ink),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgTex("newsroom"),
		Layers: []thumbtmpl.Layer{
			subj("story", thumbtmpl.SlotSubject1, 0.50, 0.46, 1, 0.76, ""),
			shape("chyron", thumbtmpl.ShapeBar, ink, 0.50, 0.07, 1, 0.12),
			hook("hook", "{hook}", 0.38, 0.07, 0.66, 0.09, 0.08, fill),
			shape("ticker", thumbtmpl.ShapeBar, accent, 0.50, 0.94, 1, 0.12),
			line("live", "LIVE", "", 0.16, 0.94, 0.20, 0.08, 0.08, ink),
			line("show", "{show_name}", thumbtmpl.SlotShowName, 0.40, 0.94, 0.28, 0.08, 0.08, ink),
		},
	}
	return spec("news_ticker", "News Ticker", "A story frame with a LIVE ticker and the show name.", thumbtmpl.ReflowScale, []string{"news"}, wide, tall)
}

func memeChaos() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgTex("casino"),
		Layers: []thumbtmpl.Layer{
			rotated(circle("burst", thumbtmpl.ShapeBurst, accent, thumbtmpl.Aspect16x9, 0.76, 0.38, 0.50), 12),
			rotated(subj("face", thumbtmpl.SlotSubject1, 0.34, 0.54, 0.46, 0.78, thumbtmpl.MaskSubject), -8),
			sticker("bolt", "bolt", thumbtmpl.Aspect16x9, 0.12, 0.16, 0.22),
			rotated(hook("hook", "{hook}", 0.76, 0.36, 0.36, 0.28, 0.15, fill), -14),
			rotated(line("aside", "{hook2}", thumbtmpl.SlotHook2, 0.78, 0.70, 0.30, 0.16, 0.10, fill), 9),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgTex("casino"),
		Layers: []thumbtmpl.Layer{
			rotated(subj("face", thumbtmpl.SlotSubject1, 0.50, 0.36, 0.78, 0.40, thumbtmpl.MaskSubject), -6),
			rotated(circle("burst", thumbtmpl.ShapeBurst, accent, thumbtmpl.Aspect9x16, 0.50, 0.72, 0.22), -10),
			sticker("bolt", "bolt", thumbtmpl.Aspect9x16, 0.18, 0.10, 0.10),
			rotated(hook("hook", "{hook}", 0.50, 0.70, 0.78, 0.14, 0.11, fill), -8),
			rotated(line("aside", "{hook2}", thumbtmpl.SlotHook2, 0.62, 0.84, 0.40, 0.08, 0.08, fill), 7),
		},
	}
	return spec("meme_chaos", "Meme Chaos", "A tilted hook, a burst, and a sticker.", thumbtmpl.ReflowScale, []string{"meme", "gag"}, wide, tall)
}

func bobblehead() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			circle("halo", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect16x9, 0.30, 0.46, 0.90),
			bobble("head", 0.30, 0.56, 0.34, 0.70, 1.85),
			hook("hook", "{hook}", 0.78, 0.50, 0.32, 0.42, 0.16, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			circle("halo", thumbtmpl.ShapeCircle, accent, thumbtmpl.Aspect9x16, 0.50, 0.32, 0.46),
			bobble("head", 0.50, 0.38, 0.56, 0.40, 1.9),
			hook("hook", "{hook}", 0.46, 0.78, 0.78, 0.18, 0.12, fill),
		},
	}
	return spec("bobblehead", "Bobblehead", "An oversized head with the hook beside it.", thumbtmpl.ReflowScale, []string{"gag"}, wide, tall)
}

func beforeAfter() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			frame("before", thumbtmpl.SlotSubject1, 0.24, 0.56, 0.38, 0.62),
			frame("after", thumbtmpl.SlotSubject2, 0.76, 0.56, 0.38, 0.62),
			shape("arrow", thumbtmpl.ShapeArrow, accent, 0.50, 0.56, 0.12, 0.12),
			hook("hook", "{hook}", 0.24, 0.14, 0.36, 0.16, 0.10, fill),
			line("after_label", "{hook2}", thumbtmpl.SlotHook2, 0.76, 0.14, 0.36, 0.16, 0.10, fill),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			frame("before", thumbtmpl.SlotSubject1, 0.50, 0.26, 0.82, 0.30),
			frame("after", thumbtmpl.SlotSubject2, 0.50, 0.76, 0.82, 0.30),
			rotated(shape("arrow", thumbtmpl.ShapeArrow, accent, 0.50, 0.51, 0.24, 0.06), 90),
			hook("hook", "{hook}", 0.50, 0.06, 0.70, 0.08, 0.08, fill),
			line("after_label", "{hook2}", thumbtmpl.SlotHook2, 0.50, 0.56, 0.50, 0.07, 0.08, fill),
		},
	}
	return spec("before_after", "Before After", "Two frames with an arrow between them.", thumbtmpl.ReflowScale, []string{"split"}, wide, tall)
}

func closeupGlow() thumbtmpl.Template {
	wideFace := subj("face", thumbtmpl.SlotSubject1, 0.50, 0.37, 0.86, 0.70, thumbtmpl.MaskCircle)
	wideFace.Glow = thumbtmpl.FX{Color: accent, Width: 0.045}
	tallFace := subj("face", thumbtmpl.SlotSubject1, 0.50, 0.36, 0.78, 0.42, thumbtmpl.MaskCircle)
	tallFace.Glow = thumbtmpl.FX{Color: accent, Width: 0.04}
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Global:     thumbtmpl.Global{Vignette: 0.85},
		Layers: []thumbtmpl.Layer{
			wideFace,
			withGlow(hook("hook", "{hook}", 0.34, 0.90, 0.56, 0.14, 0.12, fill)),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Global:     thumbtmpl.Global{Vignette: 0.85},
		Layers: []thumbtmpl.Layer{
			tallFace,
			withGlow(hook("hook", "{hook}", 0.36, 0.86, 0.60, 0.12, 0.09, fill)),
		},
	}
	return spec("closeup_glow", "Closeup Glow", "An extreme face with an outline glow and a dark vignette.", thumbtmpl.ReflowScale, []string{"face", "portrait"}, wide, tall)
}

func quoteCard() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			line("mark", "\"", "", 0.16, 0.46, 0.20, 0.42, 0.28, accent),
			withHighlight(hook("hook", "{hook}", 0.42, 0.50, 0.40, 0.36, 0.13, ink)),
			subj("face", thumbtmpl.SlotSubject1, 0.82, 0.50, 0.52*9/16, 0.52, thumbtmpl.MaskCircle),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			line("mark", "\"", "", 0.18, 0.46, 0.22, 0.16, 0.14, accent),
			subj("face", thumbtmpl.SlotSubject1, 0.72, 0.22, 0.28*16/9, 0.28, thumbtmpl.MaskCircle),
			withHighlight(hook("hook", "{hook}", 0.50, 0.64, 0.86, 0.16, 0.08, ink)),
		},
	}
	return spec("quote_card", "Quote Card", "A large quotation mark, the hook, and a face.", thumbtmpl.ReflowScale, []string{"quote"}, wide, tall)
}

func scoreboard() thumbtmpl.Template {
	wide := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("player", thumbtmpl.SlotSubject1, 0.22, 0.50, 0.40, 0.92, thumbtmpl.MaskSubject),
			shape("show_bar", thumbtmpl.ShapeBar, accent, 0.70, 0.28, 0.50, 0.16),
			line("show", "{show_name}", thumbtmpl.SlotShowName, 0.70, 0.28, 0.44, 0.12, 0.09, ink),
			shape("score_bar", thumbtmpl.ShapeBar, fill, 0.70, 0.50, 0.50, 0.22),
			hook("hook", "{hook}", 0.70, 0.50, 0.46, 0.18, 0.14, ink),
			shape("sub_bar", thumbtmpl.ShapeBar, accent, 0.70, 0.72, 0.50, 0.14),
			line("sub", "{hook2}", thumbtmpl.SlotHook2, 0.70, 0.72, 0.44, 0.10, 0.09, ink),
		},
	}
	tall := thumbtmpl.Variant{
		Background: bgSolid(field),
		Layers: []thumbtmpl.Layer{
			subj("player", thumbtmpl.SlotSubject1, 0.50, 0.28, 0.86, 0.42, thumbtmpl.MaskSubject),
			shape("show_bar", thumbtmpl.ShapeBar, accent, 0.50, 0.58, 0.90, 0.10),
			line("show", "{show_name}", thumbtmpl.SlotShowName, 0.50, 0.58, 0.80, 0.08, 0.08, ink),
			shape("score_bar", thumbtmpl.ShapeBar, fill, 0.50, 0.72, 0.90, 0.14),
			hook("hook", "{hook}", 0.50, 0.72, 0.82, 0.12, 0.10, ink),
			shape("sub_bar", thumbtmpl.ShapeBar, accent, 0.50, 0.84, 0.90, 0.08),
			line("sub", "{hook2}", thumbtmpl.SlotHook2, 0.50, 0.84, 0.70, 0.06, 0.08, ink),
		},
	}
	return spec("scoreboard", "Scoreboard", "Score bars with the show name and a subject.", thumbtmpl.ReflowScale, []string{"game"}, wide, tall)
}

func subj(id, slot string, x, y, w, h float64, mask string) thumbtmpl.Layer {
	return thumbtmpl.Layer{
		ID:                id,
		Type:              thumbtmpl.LayerSubject,
		Anchor:            thumbtmpl.AnchorCenter,
		X:                 x,
		Y:                 y,
		W:                 w,
		H:                 h,
		Slot:              slot,
		Mask:              mask,
		MissingCutoutMode: thumbtmpl.CutoutModeBox,
	}
}

func frame(id, slot string, x, y, w, h float64) thumbtmpl.Layer {
	return thumbtmpl.Layer{
		ID:     id,
		Type:   thumbtmpl.LayerFrame,
		Anchor: thumbtmpl.AnchorCenter,
		X:      x,
		Y:      y,
		W:      w,
		H:      h,
		Slot:   slot,
	}
}

func bobble(id string, x, y, w, h, head float64) thumbtmpl.Layer {
	return thumbtmpl.Layer{
		ID:                id,
		Type:              thumbtmpl.LayerBobblehead,
		Anchor:            thumbtmpl.AnchorCenter,
		X:                 x,
		Y:                 y,
		W:                 w,
		H:                 h,
		Slot:              thumbtmpl.SlotSubject1,
		Mask:              thumbtmpl.MaskSubject,
		HeadScale:         head,
		MissingCutoutMode: thumbtmpl.CutoutModeBox,
	}
}

func hook(id, body string, x, y, w, h, size float64, color string) thumbtmpl.Layer {
	return line(id, body, thumbtmpl.SlotHook, x, y, w, h, size, color)
}

func line(id, body, slot string, x, y, w, h, size float64, color string) thumbtmpl.Layer {
	stroke := ink
	if color == ink {
		stroke = fill
	}
	return thumbtmpl.Layer{
		ID:       id,
		Type:     thumbtmpl.LayerText,
		Anchor:   thumbtmpl.AnchorCenter,
		X:        x,
		Y:        y,
		W:        w,
		H:        h,
		Slot:     slot,
		Text:     body,
		MaxLines: 2,
		Font:     face,
		Size:     size,
		Fill:     color,
		Align:    "center",
		Stroke:   thumbtmpl.Stroke{Color: stroke, Width: 0.008},
		Shadow:   thumbtmpl.FX{Color: ink, Width: 0, DX: 0.004, DY: 0.004},
	}
}

func shape(id, kind, color string, x, y, w, h float64) thumbtmpl.Layer {
	return thumbtmpl.Layer{
		ID:     id,
		Type:   thumbtmpl.LayerShape,
		Anchor: thumbtmpl.AnchorCenter,
		X:      x,
		Y:      y,
		W:      w,
		H:      h,
		Shape:  kind,
		Color:  color,
	}
}

func circle(id, kind, color, aspect string, x, y, diameterH float64) thumbtmpl.Layer {
	w, h := roundSize(aspect, diameterH)
	return shape(id, kind, color, x, y, w, h)
}

func sticker(id, asset, aspect string, x, y, diameterH float64) thumbtmpl.Layer {
	w, h := roundSize(aspect, diameterH)
	return thumbtmpl.Layer{
		ID:     id,
		Type:   thumbtmpl.LayerSticker,
		Anchor: thumbtmpl.AnchorCenter,
		X:      x,
		Y:      y,
		W:      w,
		H:      h,
		Asset:  asset,
	}
}

func roundSize(aspect string, diameterH float64) (w, h float64) {
	if aspect == thumbtmpl.Aspect16x9 {
		return diameterH * 9 / 16, diameterH
	}
	return diameterH * 16 / 9, diameterH
}

func rotated(l thumbtmpl.Layer, deg float64) thumbtmpl.Layer {
	l.Rotation = deg
	return l
}

func withGradeBW(l thumbtmpl.Layer) thumbtmpl.Layer {
	l.Grade = &thumbtmpl.Grade{Kind: thumbtmpl.GradeBW, Amount: 1}
	return l
}

func withPolaroid(l thumbtmpl.Layer) thumbtmpl.Layer {
	l.Border = &thumbtmpl.Border{Kind: thumbtmpl.BorderPolaroid, Color: fill, Width: 0.04}
	return l
}

func withGlow(l thumbtmpl.Layer) thumbtmpl.Layer {
	l.Glow = thumbtmpl.FX{Color: accent, Width: 0.025}
	return l
}

func withHighlight(l thumbtmpl.Layer) thumbtmpl.Layer {
	l.Highlight = &thumbtmpl.Highlight{Color: accent, Pad: 0.012}
	return l
}

func bgBlur() thumbtmpl.Background {
	return thumbtmpl.Background{Kind: thumbtmpl.BGBlurredFrame, FrameSlot: thumbtmpl.SlotSubject1, Blur: 0.06}
}

func bgSolid(color string) thumbtmpl.Background {
	return thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: color}
}

func bgTex(key string) thumbtmpl.Background {
	return thumbtmpl.Background{Kind: thumbtmpl.BGTexture, Texture: key}
}
