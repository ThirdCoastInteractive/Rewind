package thumbtmpl

// SpecVersion is the composition document version stored in template JSON.
const SpecVersion = 1

// Aspects the renderer accepts. 1:1 and 4:5 are valid and unused by the seed library.
const (
	Aspect16x9 = "16:9"
	Aspect9x16 = "9:16"
	Aspect1x1  = "1:1"
	Aspect4x5  = "4:5"
)

// Layer types.
const (
	LayerSubject    = "subject"
	LayerFrame      = "frame"
	LayerText       = "text"
	LayerShape      = "shape"
	LayerSticker    = "sticker"
	LayerBobblehead = "bobblehead"
)

// Shape kinds.
const (
	ShapeBanner = "banner"
	ShapeBar    = "bar"
	ShapeCircle = "circle"
	ShapeArrow  = "arrow"
	ShapeBurst  = "burst"
)

// Anchors name the point (X, Y) refers to. Fill ignores X, Y, W, and H and covers the canvas.
const (
	AnchorCenter      = "center"
	AnchorTopLeft     = "top_left"
	AnchorTop         = "top"
	AnchorTopRight    = "top_right"
	AnchorLeft        = "left"
	AnchorRight       = "right"
	AnchorBottomLeft  = "bottom_left"
	AnchorBottom      = "bottom"
	AnchorBottomRight = "bottom_right"
	AnchorFill        = "fill"
)

// Slots and theme tokens. Tokens appear in color and font strings as {accent}.
const (
	SlotHook     = "hook"
	SlotHook2    = "hook2"
	SlotSubject1 = "subject_1"
	SlotSubject2 = "subject_2"
	SlotSubject3 = "subject_3"
	SlotShowName = "show_name"
	TokenAccent  = "accent"
	TokenFill    = "fill"
	TokenOutline = "outline"
	TokenFont    = "font"
)

// Background kinds.
const (
	BGBlurredFrame = "blurred_frame"
	BGSolid        = "solid"
	BGGradient     = "gradient"
	BGTexture      = "texture"
	BGFrame        = "frame"
)

// Grade kinds. Amount 0 is identity. Amount 1 is the full effect.
const (
	GradeNone       = "none"
	GradeSaturation = "saturation"
	GradeContrast   = "contrast"
	GradeBW         = "bw"
	GradeDuotone    = "duotone"
)

// Masks. Empty is a rectangle. face and subject match the legacy cutout masks.
const (
	MaskCircle  = "circle"
	MaskRounded = "rounded"
	MaskTorn    = "torn"
	MaskFace    = "face"
	MaskSubject = "subject"
)

// Reflow policies used when the requested aspect has no variant.
const (
	ReflowScale  = "scale"
	ReflowStack  = "stack"
	ReflowReject = "reject"
)

// Subject slot requests.
const (
	RequestAny       = "any"
	RequestExtreme   = "extreme_reaction"
	RequestSpeaker   = "speaker"
	RequestPerson    = "person"
	RequestTwoPeople = "two_people"
)

// Border kinds.
const (
	BorderNone     = "none"
	BorderSolid    = "solid"
	BorderFrame    = "frame"
	BorderPolaroid = "polaroid"
)

// Cutout fallbacks.
const (
	CutoutModeBox  = "box"
	CutoutModeHide = "hide"
)

// Pop treatments copied from the legacy frame layer.
const (
	PopSticker = "sticker"
	PopShout   = "shout"
	PopFloat   = "float"
)

// Asset kinds stored in thumbnail_assets. Fonts stay in pkg/typefaces.
const (
	AssetSticker = "sticker"
	AssetArrow   = "arrow"
	AssetBurst   = "burst"
	AssetTexture = "texture"
	AssetLogo    = "logo"
)

// AutoTemplate is the make_thumbnail template value that picks a composition.
const AutoTemplate = "auto"

// Text fit limits. Sizes are fractions of canvas height.
const (
	HookMaxLines        = 2
	HookMinSizeFrac     = 0.045
	HookDefaultSizeFrac = 0.16
	MaxUploadBytes      = 2 << 20
	DefaultRecentWindow = 8
)

// BundledFonts are the families the seed library may name. Render still
// checks the installed file. Impact and Komika are not in this list.
var BundledFonts = []string{
	"Anton",
	"Archivo Black",
	"Bangers",
	"Bebas Neue",
	"Luckiest Guy",
	"Montserrat",
	"Montserrat ExtraBold",
	"Oswald",
}

// SeedKeys are the fifteen compositions the seed library must ship, in catalog order.
var SeedKeys = []string{
	"giant_face",
	"vs_split",
	"reaction_inset",
	"tabloid",
	"noir_accent",
	"callout",
	"minimal",
	"evidence_board",
	"news_ticker",
	"meme_chaos",
	"bobblehead",
	"before_after",
	"closeup_glow",
	"quote_card",
	"scoreboard",
}

// ThemeKeys are the show themes shipped with the seed library.
var ThemeKeys = []string{
	"kino",
	"redbar",
	"gomezsphere",
	"hate_watch",
	"ohnepixel",
	"ben_avery",
	"lemon_party",
	"quartering",
	"comedy",
}

// TagVocabulary is the open tag set describe_thumbnail_templates advertises.
var TagVocabulary = []string{
	"reaction", "vs", "minimal", "tabloid", "quote", "news", "meme", "gag",
	"game", "evidence", "callout", "portrait", "face", "split",
}

// Template is one saved composition. Variants hold the layers for each aspect.
type Template struct {
	SpecVersion int                `json:"spec_version"`
	Key         string             `json:"key"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Tags        []string           `json:"tags,omitempty"`
	Reflow      string             `json:"reflow,omitempty"`
	Variants    map[string]Variant `json:"variants"`
}

// Variant is the composition for one aspect ratio.
type Variant struct {
	Background Background `json:"background"`
	Layers     []Layer    `json:"layers"`
	Global     Global     `json:"global,omitempty"`
}

// Background sits behind every layer.
type Background struct {
	Kind      string  `json:"kind"`
	Color     string  `json:"color,omitempty"`
	Color2    string  `json:"color2,omitempty"`
	Texture   string  `json:"texture,omitempty"`
	FrameSlot string  `json:"frame_slot,omitempty"`
	Blur      float64 `json:"blur,omitempty"`
}

// Global is the treatment applied to the finished composite.
type Global struct {
	Grade    Grade   `json:"grade,omitempty"`
	Vignette float64 `json:"vignette,omitempty"`
	Grain    float64 `json:"grain,omitempty"`
	Border   Border  `json:"border,omitempty"`
}

// Grade is a color treatment. Shadow and Highlight are duotone endpoint colors.
type Grade struct {
	Kind      string  `json:"kind,omitempty"`
	Amount    float64 `json:"amount,omitempty"`
	Shadow    string  `json:"shadow,omitempty"`
	Highlight string  `json:"highlight,omitempty"`
}

// Border frames the canvas. Width and Radius are fractions of canvas height.
type Border struct {
	Kind   string  `json:"kind,omitempty"`
	Color  string  `json:"color,omitempty"`
	Width  float64 `json:"width,omitempty"`
	Radius float64 `json:"radius,omitempty"`
}

// Layer is one composited element. X and Y are the anchor point as fractions
// of the canvas. W is a fraction of width. H is a fraction of height.
// Size, stroke, shadow, glow, and padding are fractions of canvas height.
type Layer struct {
	ID       string   `json:"id,omitempty"`
	Type     string   `json:"type"`
	Z        int      `json:"z,omitempty"`
	Opacity  *float64 `json:"opacity,omitempty"`
	Anchor   string   `json:"anchor,omitempty"`
	X        float64  `json:"x"`
	Y        float64  `json:"y"`
	W        float64  `json:"w,omitempty"`
	H        float64  `json:"h,omitempty"`
	Rotation float64  `json:"rotation,omitempty"`

	Slot    string         `json:"slot,omitempty"`
	Request SubjectRequest `json:"request,omitempty"`

	Text      string     `json:"text,omitempty"`
	MaxLines  int        `json:"max_lines,omitempty"`
	Font      string     `json:"font,omitempty"`
	Size      float64    `json:"size,omitempty"`
	Fill      string     `json:"fill,omitempty"`
	Fill2     string     `json:"fill2,omitempty"`
	Emphasis  *Emphasis  `json:"emphasis,omitempty"`
	Align     string     `json:"align,omitempty"`
	Stroke    Stroke     `json:"stroke,omitempty"`
	Shadow    FX         `json:"shadow,omitempty"`
	Glow      FX         `json:"glow,omitempty"`
	Highlight *Highlight `json:"highlight_box,omitempty"`

	Shape  string `json:"shape,omitempty"`
	Color  string `json:"color,omitempty"`
	Color2 string `json:"color2,omitempty"`

	Asset string `json:"asset,omitempty"`
	Pack  string `json:"pack,omitempty"`

	Fit               string  `json:"fit,omitempty"`
	Mask              string  `json:"mask,omitempty"`
	MaskRadius        float64 `json:"mask_radius,omitempty"`
	Grade             *Grade  `json:"grade,omitempty"`
	Border            *Border `json:"border,omitempty"`
	Pop               string  `json:"pop,omitempty"`
	HeadScale         float64 `json:"head_scale,omitempty"`
	BodyScale         float64 `json:"body_scale,omitempty"`
	MissingCutoutMode string  `json:"cutout_fallback,omitempty"`
}

// Emphasis changes one word. Index is zero-based. Word matches the token text
// when Index is nil. Scale multiplies that word's size. 1 leaves the size alone.
type Emphasis struct {
	Word  string  `json:"word,omitempty"`
	Index *int    `json:"index,omitempty"`
	Color string  `json:"color,omitempty"`
	Scale float64 `json:"scale,omitempty"`
}

// Stroke is a hard outline. Width is a fraction of canvas height.
type Stroke struct {
	Color string  `json:"color,omitempty"`
	Width float64 `json:"width,omitempty"`
}

// FX is a drop shadow or glow. Width, DX, and DY are fractions of canvas height.
type FX struct {
	Color string  `json:"color,omitempty"`
	Width float64 `json:"width,omitempty"`
	DX    float64 `json:"dx,omitempty"`
	DY    float64 `json:"dy,omitempty"`
}

// Highlight is a box behind one word or the whole line. Pad is a fraction of canvas height.
type Highlight struct {
	Color string  `json:"color,omitempty"`
	Pad   float64 `json:"pad,omitempty"`
}

// SubjectRequest tells frame picking what this slot wants.
type SubjectRequest struct {
	Kind     string `json:"kind,omitempty"`
	Speaker  string `json:"speaker,omitempty"`
	PersonID string `json:"person_id,omitempty"`
	Emotion  string `json:"emotion,omitempty"`
}

// Theme is the per-show palette, fonts, and allowed templates.
type Theme struct {
	Key              string   `json:"key"`
	Name             string   `json:"name"`
	ShowCreatorID    string   `json:"show_creator_id,omitempty"`
	ChannelID        string   `json:"channel_id,omitempty"`
	Accent           string   `json:"accent"`
	Fill             string   `json:"fill"`
	Outline          string   `json:"outline"`
	Fonts            []string `json:"fonts,omitempty"`
	LogoAsset        string   `json:"logo_asset,omitempty"`
	StickerPack      string   `json:"sticker_pack,omitempty"`
	Grade            Grade    `json:"grade,omitempty"`
	AllowedTemplates []string `json:"allowed_templates,omitempty"`
}

// FrameCandidate is one suggested source frame. Box is source pixels
// [x,y,w,h]. Emotion is empty when no classifier ran. EyesOpen is nil when
// the face has no landmarks. Intensity is the detector score in that case.
type FrameCandidate struct {
	VideoID    string     `json:"video_id"`
	T          float64    `json:"t"`
	PersonID   string     `json:"person_id,omitempty"`
	PersonName string     `json:"person_name,omitempty"`
	Speaker    string     `json:"speaker,omitempty"`
	Box        [4]float64 `json:"box"`
	SourceW    int        `json:"source_w"`
	SourceH    int        `json:"source_h"`
	Sharpness  float64    `json:"sharpness"`
	EyesOpen   *float64   `json:"eyes_open,omitempty"`
	Emotion    string     `json:"emotion,omitempty"`
	Intensity  float64    `json:"intensity"`
	Score      float64    `json:"score"`
}

// Warning is a render advisory. Font failures are errors, not warnings.
type Warning struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Warning codes.
const (
	WarnLowContrast    = "low_contrast"
	WarnTimestamp      = "timestamp_corner"
	WarnUpscale        = "source_upscaled"
	WarnMissingCutout  = "cutout_fallback"
	WarnEmotionMissing = "emotion_unavailable"
)

// FrameUse records which source filled a slot.
type FrameUse struct {
	Slot              string  `json:"slot"`
	VideoID           string  `json:"video_id,omitempty"`
	T                 float64 `json:"t,omitempty"`
	PersonID          string  `json:"person_id,omitempty"`
	Cutout            bool    `json:"cutout"`
	MissingCutoutMode string  `json:"fallback,omitempty"`
}

// RenderReport is the make_thumbnail result body.
type RenderReport struct {
	TemplateKey string     `json:"template"`
	Aspect      string     `json:"aspect"`
	Width       int        `json:"width"`
	Height      int        `json:"height"`
	Frames      []FrameUse `json:"frames"`
	Warnings    []Warning  `json:"warnings"`
	PNGURL      string     `json:"png_url,omitempty"`
	UploadURL   string     `json:"upload_url,omitempty"`
	DryRun      bool       `json:"dry_run,omitempty"`
}

// Alpha returns the layer opacity. A nil Opacity is fully opaque.
func (l Layer) Alpha() float64 {
	if l.Opacity == nil {
		return 1
	}
	return *l.Opacity
}

// Enums returns the closed string sets describe_thumbnail_templates publishes.
func Enums() map[string][]string {
	return map[string][]string{
		"aspect":     {Aspect16x9, Aspect9x16, Aspect1x1, Aspect4x5},
		"layer":      {LayerSubject, LayerFrame, LayerText, LayerShape, LayerSticker, LayerBobblehead},
		"shape":      {ShapeBanner, ShapeBar, ShapeCircle, ShapeArrow, ShapeBurst},
		"anchor":     {AnchorCenter, AnchorTopLeft, AnchorTop, AnchorTopRight, AnchorLeft, AnchorRight, AnchorBottomLeft, AnchorBottom, AnchorBottomRight, AnchorFill},
		"background": {BGBlurredFrame, BGSolid, BGGradient, BGTexture, BGFrame},
		"grade":      {GradeNone, GradeSaturation, GradeContrast, GradeBW, GradeDuotone},
		"mask":       {MaskCircle, MaskRounded, MaskTorn, MaskFace, MaskSubject},
		"reflow":     {ReflowScale, ReflowStack, ReflowReject},
		"request":    {RequestAny, RequestExtreme, RequestSpeaker, RequestPerson, RequestTwoPeople},
		"border":     {BorderNone, BorderSolid, BorderFrame, BorderPolaroid},
		"asset":      {AssetSticker, AssetArrow, AssetBurst, AssetTexture, AssetLogo},
		"font":       append([]string(nil), BundledFonts...),
		"tag":        append([]string(nil), TagVocabulary...),
		"template":   append([]string(nil), SeedKeys...),
		"theme":      append([]string(nil), ThemeKeys...),
	}
}
