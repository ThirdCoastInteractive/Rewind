package thumbtmpl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var (
	keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	tagPattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	hexColor   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// ParseTemplate decodes a composition and rejects unknown fields.
func ParseTemplate(raw []byte) (Template, error) {
	var t Template
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return Template{}, err
	}
	if err := t.Validate(); err != nil {
		return Template{}, err
	}
	return t, nil
}

// ParseTheme decodes a show theme and rejects unknown fields.
func ParseTheme(raw []byte) (Theme, error) {
	var t Theme
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return Theme{}, err
	}
	if err := t.Validate(); err != nil {
		return Theme{}, err
	}
	return t, nil
}

// Validate checks the composition. It does not check that a font file exists.
func (t Template) Validate() error {
	if t.SpecVersion != SpecVersion {
		return fmt.Errorf("spec_version %d is not supported", t.SpecVersion)
	}
	if !keyPattern.MatchString(t.Key) {
		return fmt.Errorf("template key %q is invalid", t.Key)
	}
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("template name is empty")
	}
	for _, tag := range t.Tags {
		if !tagPattern.MatchString(tag) {
			return fmt.Errorf("tag %q is invalid", tag)
		}
	}
	if t.Reflow != "" && t.Reflow != ReflowScale && t.Reflow != ReflowStack && t.Reflow != ReflowReject {
		return fmt.Errorf("reflow %q is unknown", t.Reflow)
	}
	if len(t.Variants) == 0 {
		return fmt.Errorf("template %s has no variants", t.Key)
	}
	for aspect, v := range t.Variants {
		if !knownAspect(aspect) {
			return fmt.Errorf("variant aspect %q is unknown", aspect)
		}
		if err := v.validate(); err != nil {
			return fmt.Errorf("%s: %w", aspect, err)
		}
	}
	return nil
}

// Validate checks a show theme.
func (t Theme) Validate() error {
	if !keyPattern.MatchString(t.Key) && !regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`).MatchString(t.Key) {
		return fmt.Errorf("theme key %q is invalid", t.Key)
	}
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("theme name is empty")
	}
	if err := requireColor("accent", t.Accent); err != nil {
		return err
	}
	if err := requireColor("fill", t.Fill); err != nil {
		return err
	}
	if err := requireColor("outline", t.Outline); err != nil {
		return err
	}
	for _, f := range t.Fonts {
		if strings.TrimSpace(f) == "" {
			return fmt.Errorf("theme font is empty")
		}
	}
	for _, key := range t.AllowedTemplates {
		if !keyPattern.MatchString(key) {
			return fmt.Errorf("allowed template %q is invalid", key)
		}
	}
	return t.Grade.validate()
}

func (v Variant) validate() error {
	if err := v.Background.validate(); err != nil {
		return err
	}
	if err := v.Global.validate(); err != nil {
		return err
	}
	if len(v.Layers) == 0 {
		return fmt.Errorf("variant has no layers")
	}
	seen := map[string]bool{}
	for i, l := range v.Layers {
		if err := l.validate(); err != nil {
			return fmt.Errorf("layer %d: %w", i, err)
		}
		id := l.ID
		if id == "" {
			id = fmt.Sprintf("l%d", i)
		}
		if seen[id] {
			return fmt.Errorf("duplicate layer id %s", id)
		}
		seen[id] = true
	}
	return nil
}

func (b Background) validate() error {
	switch b.Kind {
	case BGSolid:
		return requireColor("background", b.Color)
	case BGGradient:
		if err := requireColor("background", b.Color); err != nil {
			return err
		}
		return requireColor("background color2", b.Color2)
	case BGTexture:
		if strings.TrimSpace(b.Texture) == "" {
			return fmt.Errorf("texture background needs a texture key")
		}
	case BGBlurredFrame, BGFrame:
		if b.Blur < 0 || b.Blur > 0.2 {
			return fmt.Errorf("background blur %v is out of range", b.Blur)
		}
	default:
		return fmt.Errorf("background %q is unknown", b.Kind)
	}
	return nil
}

func (g Global) validate() error {
	if err := g.Grade.validate(); err != nil {
		return err
	}
	if g.Vignette < 0 || g.Vignette > 1 || g.Grain < 0 || g.Grain > 1 {
		return fmt.Errorf("vignette and grain must be from 0 to 1")
	}
	return g.Border.validate()
}

func (g Grade) validate() error {
	if g.Kind == "" || g.Kind == GradeNone {
		return nil
	}
	switch g.Kind {
	case GradeSaturation, GradeContrast, GradeBW, GradeDuotone:
	default:
		return fmt.Errorf("grade %q is unknown", g.Kind)
	}
	if g.Amount < 0 || g.Amount > 1 {
		return fmt.Errorf("grade amount %v is out of range", g.Amount)
	}
	if g.Kind == GradeDuotone {
		if err := flexibleColor("duotone shadow", g.Shadow); err != nil {
			return err
		}
		if err := flexibleColor("duotone highlight", g.Highlight); err != nil {
			return err
		}
	}
	return nil
}

func (b Border) validate() error {
	if b.Kind == "" || b.Kind == BorderNone {
		return nil
	}
	switch b.Kind {
	case BorderSolid, BorderFrame, BorderPolaroid:
	default:
		return fmt.Errorf("border %q is unknown", b.Kind)
	}
	if b.Width < 0 || b.Width > 0.2 {
		return fmt.Errorf("border width %v is out of range", b.Width)
	}
	if b.Color != "" {
		return flexibleColor("border", b.Color)
	}
	return nil
}

func (l Layer) validate() error {
	switch l.Type {
	case LayerSubject, LayerFrame, LayerText, LayerShape, LayerSticker, LayerBobblehead:
	default:
		return fmt.Errorf("type %q is unknown", l.Type)
	}
	if l.Opacity != nil && (*l.Opacity < 0 || *l.Opacity > 1) {
		return fmt.Errorf("opacity %v is out of range", *l.Opacity)
	}
	if l.Anchor != "" && !knownAnchor(l.Anchor) {
		return fmt.Errorf("anchor %q is unknown", l.Anchor)
	}
	if l.Anchor != AnchorFill {
		if l.X < -0.5 || l.X > 1.5 || l.Y < -0.5 || l.Y > 1.5 {
			return fmt.Errorf("position %v,%v is out of range", l.X, l.Y)
		}
		if l.W < 0 || l.W > 1.5 || l.H < 0 || l.H > 1.5 {
			return fmt.Errorf("size %v,%v is out of range", l.W, l.H)
		}
	}
	if l.Rotation < -360 || l.Rotation > 360 {
		return fmt.Errorf("rotation %v is out of range", l.Rotation)
	}
	if l.Slot != "" && !knownSlot(l.Slot) {
		return fmt.Errorf("slot %q is unknown", l.Slot)
	}
	switch l.Type {
	case LayerText:
		if l.Size < 0 || l.Size > 0.5 {
			return fmt.Errorf("text size %v is out of range", l.Size)
		}
		if l.MaxLines < 0 || l.MaxLines > 4 {
			return fmt.Errorf("max_lines %d is out of range", l.MaxLines)
		}
		if l.Font != "" && l.Font != "{"+TokenFont+"}" && strings.TrimSpace(l.Font) == "" {
			return fmt.Errorf("font is blank")
		}
	case LayerShape:
		switch l.Shape {
		case ShapeBanner, ShapeBar, ShapeCircle, ShapeArrow, ShapeBurst:
		default:
			return fmt.Errorf("shape %q is unknown", l.Shape)
		}
		if l.Anchor != AnchorFill && (l.W <= 0 || l.H <= 0) {
			return fmt.Errorf("shape needs a size")
		}
	case LayerSticker:
		if strings.TrimSpace(l.Asset) == "" {
			return fmt.Errorf("sticker needs an asset")
		}
	case LayerSubject, LayerBobblehead:
		if l.MissingCutoutMode != "" && l.MissingCutoutMode != CutoutModeBox && l.MissingCutoutMode != CutoutModeHide {
			return fmt.Errorf("cutout_fallback %q is unknown", l.MissingCutoutMode)
		}
		if l.HeadScale != 0 && (l.HeadScale < 1.15 || l.HeadScale > 2.4) {
			return fmt.Errorf("head_scale %v is out of range", l.HeadScale)
		}
	}
	if l.Fill != "" {
		if err := flexibleColor("fill", l.Fill); err != nil {
			return err
		}
	}
	if l.Color != "" {
		if err := flexibleColor("color", l.Color); err != nil {
			return err
		}
	}
	if err := l.Request.validate(); err != nil {
		return err
	}
	return nil
}

func (r SubjectRequest) validate() error {
	if r.Kind == "" || r.Kind == RequestAny {
		return nil
	}
	switch r.Kind {
	case RequestExtreme, RequestSpeaker, RequestPerson, RequestTwoPeople:
	default:
		return fmt.Errorf("request %q is unknown", r.Kind)
	}
	if r.Kind == RequestSpeaker && strings.TrimSpace(r.Speaker) == "" {
		return fmt.Errorf("speaker request needs a speaker")
	}
	if r.Kind == RequestPerson && strings.TrimSpace(r.PersonID) == "" {
		return fmt.Errorf("person request needs a person_id")
	}
	return nil
}

func knownAnchor(a string) bool {
	switch a {
	case AnchorCenter, AnchorTopLeft, AnchorTop, AnchorTopRight, AnchorLeft, AnchorRight, AnchorBottomLeft, AnchorBottom, AnchorBottomRight, AnchorFill:
		return true
	default:
		return false
	}
}

func knownSlot(s string) bool {
	switch s {
	case SlotHook, SlotHook2, SlotSubject1, SlotSubject2, SlotSubject3, SlotShowName:
		return true
	default:
		return false
	}
}

func requireColor(name, v string) error {
	if !hexColor.MatchString(v) {
		return fmt.Errorf("%s color %q must be #rrggbb", name, v)
	}
	return nil
}

func flexibleColor(name, v string) error {
	if v == "{"+TokenAccent+"}" || v == "{"+TokenFill+"}" || v == "{"+TokenOutline+"}" {
		return nil
	}
	return requireColor(name, v)
}

// ResolveColor replaces a theme token. A hex color passes through.
func ResolveColor(v string, theme Theme) (string, error) {
	switch v {
	case "", "{" + TokenAccent + "}":
		if v == "" {
			return "", nil
		}
		return theme.Accent, requireColor("accent", theme.Accent)
	case "{" + TokenFill + "}":
		return theme.Fill, requireColor("fill", theme.Fill)
	case "{" + TokenOutline + "}":
		return theme.Outline, requireColor("outline", theme.Outline)
	default:
		if err := requireColor("color", v); err != nil {
			return "", err
		}
		return v, nil
	}
}

// ResolveFont replaces {font} with the theme's first allowed family.
// An empty layer font also uses that family. The caller still checks the file.
func ResolveFont(v string, theme Theme) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "{"+TokenFont+"}" {
		if len(theme.Fonts) == 0 || strings.TrimSpace(theme.Fonts[0]) == "" {
			return "", fmt.Errorf("font is required")
		}
		return theme.Fonts[0], nil
	}
	return v, nil
}

// FontAllowed reports whether name is one of the installed families.
// Matching is case-insensitive. An empty name is an error.
func FontAllowed(name string, installed []string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("font is required")
	}
	for _, have := range installed {
		if strings.EqualFold(strings.TrimSpace(have), name) {
			return nil
		}
	}
	return fmt.Errorf("font %q is unavailable", name)
}
