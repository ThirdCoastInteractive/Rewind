package poster

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Style is the shared text look for thumbnails and, later, burnt-in captions.
// Name values "Anton" and "Bebas" are labels. The file is FontFile, or an
// installed face with that name. Empty fields are unset.
type Style struct {
	// New thumbnail preset fields coexist with the legacy caption fields below.
	Inherits            string          `json:"inherits,omitempty"`
	Font                string          `json:"font,omitempty"`
	Size                *float64        `json:"size,omitempty"`
	Fill2               *string         `json:"fill2,omitempty"`
	Gradient            []string        `json:"gradient,omitempty"`
	DisableGradient     bool            `json:"-"`
	DisableShadow       bool            `json:"-"`
	DisableGlow         bool            `json:"-"`
	DisableFill         bool            `json:"-"`
	DisableFill2        bool            `json:"-"`
	DisableOutline      bool            `json:"-"`
	DisableAccent       bool            `json:"-"`
	DisableHighlightBox bool            `json:"-"`
	Accent              *string         `json:"accent,omitempty"`
	OutlineStack        []OutlineStroke `json:"-"`
	HighlightBox        *HighlightBox   `json:"highlight_box,omitempty"`
	Name                string          `json:"name,omitempty"`
	FontFile            string          `json:"font_file,omitempty"`
	FontSize            *float64        `json:"font_size,omitempty"`
	Outline             *Outline        `json:"outline,omitempty"`
	Shadow              *Shadow         `json:"shadow,omitempty"`
	Glow                *Glow           `json:"glow,omitempty"`
	Fill                *Fill           `json:"fill,omitempty"`
	TwoTone             *TwoTone        `json:"two_tone,omitempty"`
	Highlight           *Highlight      `json:"highlight,omitempty"`
	Rotation            *float64        `json:"rotation,omitempty"`
}

// OutlineStroke is one hard-edged layer in a stacked outline.
type OutlineStroke struct {
	Color string
	Width float64
}

// HighlightBox configures the rectangular background behind a word.
type HighlightBox struct {
	Color string    `json:"color,omitempty"`
	Pad   []float64 `json:"pad,omitempty"`
}

// UnmarshalJSON accepts both the legacy style object and the thumbnail preset
// format whose outline is an array of [colour,width] pairs.
func (s *Style) UnmarshalJSON(data []byte) error {
	type plain Style
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, k := range []string{"font", "fill2", "accent"} {
		if v, ok := raw[k]; ok && string(v) != "null" {
			var x string
			if err := json.Unmarshal(v, &x); err != nil {
				return fmt.Errorf("style %s must be a string: %w", k, err)
			}
		}
	}
	for _, k := range []string{"size", "rotate"} {
		if v, ok := raw[k]; ok && string(v) != "null" {
			var x float64
			if err := json.Unmarshal(v, &x); err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
				return fmt.Errorf("style %s must be a finite number", k)
			}
		}
	}
	for _, k := range []string{"gradient"} {
		if v, ok := raw[k]; ok && string(v) != "null" {
			var x []string
			if err := json.Unmarshal(v, &x); err != nil {
				return fmt.Errorf("style %s must be a string array: %w", k, err)
			}
		}
	}
	for _, k := range []string{"shadow", "highlight_box"} {
		if v, ok := raw[k]; ok && string(v) != "null" {
			var x map[string]json.RawMessage
			if err := json.Unmarshal(v, &x); err != nil || x == nil {
				return fmt.Errorf("style %s must be an object", k)
			}
		}
	}
	legacy := make(map[string]json.RawMessage, len(raw))
	for k, v := range raw {
		legacy[k] = v
	}
	for _, k := range []string{"font", "size", "outline", "fill", "fill2", "gradient", "accent", "rotate", "highlight_box", "shadow", "glow"} {
		delete(legacy, k)
	}
	clean, err := json.Marshal(legacy)
	if err != nil {
		return err
	}
	var p plain
	if err = json.Unmarshal(clean, &p); err != nil {
		return err
	}
	*s = Style(p)
	if v := raw["font"]; len(v) > 0 {
		_ = json.Unmarshal(v, &s.Font)
		if s.Name == "" {
			s.Name = s.Font
		}
	}
	if v := raw["size"]; len(v) > 0 {
		var n float64
		if json.Unmarshal(v, &n) == nil {
			s.Size = &n
			if s.FontSize == nil {
				s.FontSize = &n
			}
		}
	}
	if v := raw["outline"]; len(v) > 0 && string(v) != "null" {
		var arr [][]any
		if json.Unmarshal(v, &arr) == nil {
			for _, pair := range arr {
				if len(pair) != 2 {
					return fmt.Errorf("outline entries must be [color,width] pairs")
				}
				col, _ := pair[0].(string)
				width := 0.0
				switch x := pair[1].(type) {
				case float64:
					width = x
				}
				if col != "" && width > 0 {
					s.OutlineStack = append(s.OutlineStack, OutlineStroke{col, width})
				} else {
					return fmt.Errorf("outline entries require a color and positive width")
				}
			}
		} else {
			var o Outline
			if err := json.Unmarshal(v, &o); err != nil {
				return fmt.Errorf("style outline must be a stack or object: %w", err)
			}
			s.Outline = &o
		}
	} else if len(v) > 0 && string(v) == "null" {
		s.DisableOutline = true
	}
	if v := raw["fill"]; len(v) > 0 && string(v) != "null" {
		var str string
		if json.Unmarshal(v, &str) == nil {
			s.Fill = &Fill{Top: &str}
		} else {
			var f Fill
			if err := json.Unmarshal(v, &f); err != nil {
				return fmt.Errorf("style fill must be a color string or gradient object")
			}
			s.Fill = &f
		}
	}
	if v := raw["fill"]; len(v) > 0 && string(v) == "null" {
		s.DisableFill = true
	}
	if v := raw["fill2"]; len(v) > 0 {
		var x string
		if json.Unmarshal(v, &x) == nil && x != "" {
			s.Fill2 = &x
		}
	}
	if v := raw["fill2"]; len(v) > 0 && string(v) == "null" {
		s.DisableFill2 = true
	}
	if v := raw["accent"]; len(v) > 0 {
		var x string
		if json.Unmarshal(v, &x) == nil && x != "" {
			s.Accent = &x
		}
	}
	if v := raw["accent"]; len(v) > 0 && string(v) == "null" {
		s.DisableAccent = true
	}
	if v := raw["gradient"]; len(v) > 0 && string(v) != "null" {
		_ = json.Unmarshal(v, &s.Gradient)
	} else if len(v) > 0 && string(v) == "null" {
		s.DisableGradient = true
	}
	if v := raw["rotate"]; len(v) > 0 {
		var n float64
		if json.Unmarshal(v, &n) == nil {
			s.Rotation = &n
		}
	}
	if v := raw["highlight_box"]; len(v) > 0 && string(v) != "null" {
		_ = json.Unmarshal(v, &s.HighlightBox)
	}
	if v := raw["highlight_box"]; len(v) > 0 && string(v) == "null" {
		s.DisableHighlightBox = true
	}
	if v := raw["shadow"]; len(v) > 0 && string(v) != "null" {
		var sh struct {
			Color   string    `json:"color"`
			Offset  []float64 `json:"offset"`
			Opacity float64   `json:"opacity"`
			Blur    float64   `json:"blur"`
			DX      float64   `json:"dx"`
			DY      float64   `json:"dy"`
		}
		if err := json.Unmarshal(v, &sh); err == nil {
			dx, dy := 8.0, 10.0
			if len(sh.Offset) == 2 {
				dx, dy = sh.Offset[0], sh.Offset[1]
			} else if sh.DX != 0 || sh.DY != 0 {
				dx, dy = sh.DX, sh.DY
			}
			opacity := sh.Opacity
			if opacity == 0 {
				opacity = 255
			}
			s.Shadow = &Shadow{DX: &dx, DY: &dy, Blur: ptrFloat(sh.Blur), Color: &sh.Color, Opacity: &opacity}
		} else {
			return fmt.Errorf("style shadow must be an object: %w", err)
		}
	} else if len(v) > 0 {
		s.DisableShadow = true
	}
	if _, ok := raw["glow"]; ok {
		s.DisableGlow = true
		s.Glow = nil
	}
	return nil
}

// MarshalJSON preserves the approved thumbnail preset schema and explicit null overrides.
func (s Style) MarshalJSON() ([]byte, error) {
	type plain Style
	b, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err = json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	put := func(k string, v any) error {
		x, e := json.Marshal(v)
		if e == nil {
			m[k] = x
		}
		return e
	}
	if s.Font != "" {
		if err = put("font", s.Font); err != nil {
			return nil, err
		}
	}
	if s.Size != nil {
		if err = put("size", *s.Size); err != nil {
			return nil, err
		}
	}
	if s.Fill != nil && s.Fill.Top != nil {
		if s.Fill.Bottom == nil {
			if err = put("fill", *s.Fill.Top); err != nil {
				return nil, err
			}
		} else if err = put("fill", s.Fill); err != nil {
			return nil, err
		}
	}
	if s.DisableFill {
		m["fill"] = json.RawMessage("null")
	}
	if s.Fill2 != nil {
		if err = put("fill2", *s.Fill2); err != nil {
			return nil, err
		}
	}
	if s.DisableFill2 {
		m["fill2"] = json.RawMessage("null")
	}
	if s.Accent != nil {
		if err = put("accent", *s.Accent); err != nil {
			return nil, err
		}
	}
	if s.DisableAccent {
		m["accent"] = json.RawMessage("null")
	}
	if len(s.OutlineStack) > 0 {
		pairs := make([][]any, 0, len(s.OutlineStack))
		for _, o := range s.OutlineStack {
			pairs = append(pairs, []any{o.Color, o.Width})
		}
		if err = put("outline", pairs); err != nil {
			return nil, err
		}
	}
	if s.DisableOutline {
		m["outline"] = json.RawMessage("null")
	}
	if len(s.Gradient) > 0 {
		if err = put("gradient", s.Gradient); err != nil {
			return nil, err
		}
	} else if s.DisableGradient {
		m["gradient"] = json.RawMessage("null")
	}
	if s.Rotation != nil {
		if err = put("rotate", *s.Rotation); err != nil {
			return nil, err
		}
	}
	if s.HighlightBox != nil {
		if err = put("highlight_box", s.HighlightBox); err != nil {
			return nil, err
		}
	}
	if s.DisableHighlightBox {
		m["highlight_box"] = json.RawMessage("null")
	}
	if s.Shadow != nil {
		dx, dy, opacity := 8.0, 10.0, 255.0
		if s.Shadow.DX != nil {
			dx = *s.Shadow.DX
		}
		if s.Shadow.DY != nil {
			dy = *s.Shadow.DY
		}
		if s.Shadow.Opacity != nil {
			opacity = *s.Shadow.Opacity
		}
		c := ""
		if s.Shadow.Color != nil {
			c = *s.Shadow.Color
		}
		if err = put("shadow", map[string]any{"color": c, "offset": []float64{dx, dy}, "opacity": opacity}); err != nil {
			return nil, err
		}
	} else if s.DisableShadow {
		m["shadow"] = json.RawMessage("null")
	}
	if s.DisableGlow {
		m["glow"] = json.RawMessage("null")
	} else if s.Glow != nil {
		m["glow"] = json.RawMessage("null")
	}
	return json.Marshal(m)
}

// ResolveStyleChain applies named presets from default through the requested
// style and then applies overrides in order. Cycles and missing parents fail.
func ResolveStyleChain(presets map[string]Style, key string, overrides ...Style) (Style, error) {
	if key == "" {
		key = "default"
	}
	seen := map[string]bool{}
	chain := []Style{}
	cur := key
	for cur != "" {
		if seen[cur] {
			return Style{}, fmt.Errorf("style inheritance cycle at %q", cur)
		}
		seen[cur] = true
		s, ok := presets[cur]
		if !ok {
			return Style{}, fmt.Errorf("unknown style %q", cur)
		}
		chain = append(chain, s)
		cur = s.Inherits
	}
	var out Style
	for i := len(chain) - 1; i >= 0; i-- {
		out = MergeStyles(out, chain[i])
	}
	for _, over := range overrides {
		out = MergeStyles(out, over)
	}
	return out, nil
}

func ptrFloat(v float64) *float64 { return &v }

// Outline is a thick stroke. Width is pixels.
type Outline struct {
	Width *float64 `json:"width,omitempty"`
	Color *string  `json:"color,omitempty"`
}

// Shadow is a drop shadow. DX and DY are pixels. Blur is a soft radius.
type Shadow struct {
	DX      *float64 `json:"dx,omitempty"`
	DY      *float64 `json:"dy,omitempty"`
	Blur    *float64 `json:"blur,omitempty"`
	Color   *string  `json:"color,omitempty"`
	Opacity *float64 `json:"opacity,omitempty"`
}

// Glow is a soft outer stroke. Width is pixels.
type Glow struct {
	Width *float64 `json:"width,omitempty"`
	Color *string  `json:"color,omitempty"`
}

// Fill is a top-to-bottom gradient. One color and a missing other is solid.
type Fill struct {
	Top    *string `json:"top,omitempty"`
	Bottom *string `json:"bottom,omitempty"`
}

// TwoTone colors words before Split with First and the rest with Rest.
// Split is the index of the first word in the second color.
// An unset Rest uses fill2, then accent. It does not imply white.
type TwoTone struct {
	Split *int    `json:"split,omitempty"`
	First *string `json:"first,omitempty"`
	Rest  *string `json:"rest,omitempty"`
}

// Highlight is a box behind one word. Word is an index into the word list.
type Highlight struct {
	Word  *int      `json:"word,omitempty"`
	Color *string   `json:"color,omitempty"`
	Pad   []float64 `json:"pad,omitempty"`
}

// ParseStyle reads stored JSON. Null and empty input are an empty style.
func ParseStyle(raw []byte) (Style, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return Style{}, nil
	}
	var s Style
	if err := json.Unmarshal(raw, &s); err != nil {
		return Style{}, err
	}
	return s, nil
}

// ResolveStyles merges show, then the subject's person substyle, then the
// project override. A later field replaces that field only. Empty fields do
// not wipe an earlier value. The show style is creators.show_text_style,
// not a person row.
func ResolveStyles(show, person, project Style) Style {
	return MergeStyles(MergeStyles(show, person), project)
}

// MergeStyles applies over on top of base, field by field.
func MergeStyles(base, over Style) Style {
	out := base
	if over.Inherits != "" {
		out.Inherits = over.Inherits
	}
	if over.Font != "" {
		out.Font = over.Font
	}
	if over.Size != nil {
		out.Size = copyF(over.Size)
		if over.FontSize == nil {
			out.FontSize = copyF(over.Size)
		}
	}
	if over.Fill2 != nil {
		out.Fill2 = copyS(over.Fill2)
	}
	if over.DisableFill2 {
		out.Fill2 = nil
		out.DisableFill2 = true
	}
	if len(over.Gradient) > 0 {
		out.Gradient = append([]string(nil), over.Gradient...)
	}
	if over.DisableGradient {
		out.Gradient = nil
		out.DisableGradient = true
	}
	if over.DisableShadow {
		out.Shadow = nil
		out.DisableShadow = true
	}
	if over.DisableGlow {
		out.Glow = nil
		out.DisableGlow = true
	}
	if over.Accent != nil {
		out.Accent = copyS(over.Accent)
	}
	if over.DisableAccent {
		out.Accent = nil
		out.DisableAccent = true
	}
	if len(over.OutlineStack) > 0 {
		out.OutlineStack = append([]OutlineStroke(nil), over.OutlineStack...)
	}
	if over.HighlightBox != nil {
		out.HighlightBox = over.HighlightBox
	}
	if over.DisableHighlightBox {
		out.HighlightBox = nil
		out.DisableHighlightBox = true
	}
	if strings.TrimSpace(over.Name) != "" {
		out.Name = strings.TrimSpace(over.Name)
	}
	if strings.TrimSpace(over.FontFile) != "" {
		out.FontFile = strings.TrimSpace(over.FontFile)
	}
	if over.FontSize != nil {
		out.FontSize = copyF(over.FontSize)
	}
	if over.Rotation != nil {
		out.Rotation = copyF(over.Rotation)
	}
	out.Outline = mergeOutline(base.Outline, over.Outline)
	if over.DisableOutline {
		out.Outline = nil
		out.OutlineStack = nil
		out.DisableOutline = true
	}
	if !over.DisableShadow {
		out.Shadow = mergeShadow(base.Shadow, over.Shadow)
	}
	if !over.DisableGlow {
		out.Glow = mergeGlow(base.Glow, over.Glow)
	}
	out.Fill = mergeFill(base.Fill, over.Fill)
	if over.DisableFill {
		out.Fill = nil
		out.DisableFill = true
	}
	out.TwoTone = mergeTwoTone(base.TwoTone, over.TwoTone)
	out.Highlight = mergeHighlight(base.Highlight, over.Highlight)
	return out
}

func mergeOutline(base, over *Outline) *Outline {
	if base == nil && over == nil {
		return nil
	}
	var out Outline
	if base != nil {
		out.Width = copyF(base.Width)
		out.Color = copyS(base.Color)
	}
	if over != nil {
		if over.Width != nil {
			out.Width = copyF(over.Width)
		}
		if c := copyS(over.Color); c != nil {
			out.Color = c
		}
	}
	if out.Width == nil && out.Color == nil {
		return nil
	}
	return &out
}

func mergeShadow(base, over *Shadow) *Shadow {
	if base == nil && over == nil {
		return nil
	}
	var out Shadow
	if base != nil {
		out.DX = copyF(base.DX)
		out.DY = copyF(base.DY)
		out.Blur = copyF(base.Blur)
		out.Color = copyS(base.Color)
		out.Opacity = copyF(base.Opacity)
	}
	if over != nil {
		if over.DX != nil {
			out.DX = copyF(over.DX)
		}
		if over.DY != nil {
			out.DY = copyF(over.DY)
		}
		if over.Blur != nil {
			out.Blur = copyF(over.Blur)
		}
		if c := copyS(over.Color); c != nil {
			out.Color = c
		}
		if over.Opacity != nil {
			out.Opacity = copyF(over.Opacity)
		}
	}
	if out.DX == nil && out.DY == nil && out.Blur == nil && out.Color == nil && out.Opacity == nil {
		return nil
	}
	return &out
}

func mergeGlow(base, over *Glow) *Glow {
	if base == nil && over == nil {
		return nil
	}
	var out Glow
	if base != nil {
		out.Width = copyF(base.Width)
		out.Color = copyS(base.Color)
	}
	if over != nil {
		if over.Width != nil {
			out.Width = copyF(over.Width)
		}
		if c := copyS(over.Color); c != nil {
			out.Color = c
		}
	}
	if out.Width == nil && out.Color == nil {
		return nil
	}
	return &out
}

func mergeFill(base, over *Fill) *Fill {
	if base == nil && over == nil {
		return nil
	}
	var out Fill
	if base != nil {
		out.Top = copyS(base.Top)
		out.Bottom = copyS(base.Bottom)
	}
	if over != nil {
		if c := copyS(over.Top); c != nil {
			out.Top = c
		}
		if c := copyS(over.Bottom); c != nil {
			out.Bottom = c
		}
	}
	if out.Top == nil && out.Bottom == nil {
		return nil
	}
	return &out
}

func mergeTwoTone(base, over *TwoTone) *TwoTone {
	if base == nil && over == nil {
		return nil
	}
	var out TwoTone
	if base != nil {
		out.Split = copyI(base.Split)
		out.First = copyS(base.First)
		out.Rest = copyS(base.Rest)
	}
	if over != nil {
		if over.Split != nil {
			out.Split = copyI(over.Split)
		}
		if c := copyS(over.First); c != nil {
			out.First = c
		}
		if c := copyS(over.Rest); c != nil {
			out.Rest = c
		}
	}
	if out.Split == nil && out.First == nil && out.Rest == nil {
		return nil
	}
	return &out
}

func mergeHighlight(base, over *Highlight) *Highlight {
	if base == nil && over == nil {
		return nil
	}
	var out Highlight
	if base != nil {
		out.Word = copyI(base.Word)
		out.Color = copyS(base.Color)
		out.Pad = append([]float64(nil), base.Pad...)
	}
	if over != nil {
		if over.Word != nil {
			out.Word = copyI(over.Word)
		}
		if c := copyS(over.Color); c != nil {
			out.Color = c
		}
		if len(over.Pad) > 0 {
			out.Pad = append([]float64(nil), over.Pad...)
		}
	}
	if out.Word == nil && out.Color == nil {
		return nil
	}
	return &out
}

func copyF(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyI(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyS(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}
