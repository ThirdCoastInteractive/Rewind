package mcp

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

const teaserCaptionFontFloor = 28.0

type styleTeaserCaptionsArgs struct {
	ProjectID        string                      `json:"project_id"`
	Revision         *int64                      `json:"revision"`
	ExpectedRevision *int64                      `json:"expected_revision,omitempty"`
	OperationKey     string                      `json:"operation_key"`
	SegmentID        string                      `json:"segment_id,omitempty"`
	Language         string                      `json:"language,omitempty"`
	ImportCaptions   bool                        `json:"import_captions,omitempty"`
	CaptionIDs       []string                    `json:"caption_ids,omitempty"`
	Style            string                      `json:"style,omitempty"`
	Font             string                      `json:"font,omitempty"`
	FontSize         *float64                    `json:"font_size,omitempty"`
	Bold             *bool                       `json:"bold,omitempty"`
	OutlineWidth     *float64                    `json:"outline_width,omitempty"`
	OutlineColor     string                      `json:"outline_color,omitempty"`
	MaxCharsPerLine  int                         `json:"max_chars_per_line,omitempty"`
	MaxLines         int                         `json:"max_lines,omitempty"`
	MaxPhraseChars   int                         `json:"max_phrase_chars,omitempty"`
	SafeMargin       float64                     `json:"safe_margin,omitempty"`
	Margins          stitch.TeaserCaptionMargins `json:"margins,omitempty"`
	ChunkWords       int                         `json:"chunk_words,omitempty"`
	Uppercase        *bool                       `json:"uppercase,omitempty"`
	Shadow           *stitch.CaptionShadow       `json:"shadow,omitempty"`
	OutlineLayers    []stitch.CaptionOutline     `json:"outline_layers,omitempty"`
	LetterSpacing    *float64                    `json:"letter_spacing,omitempty"`
	LineHeight       *float64                    `json:"line_height,omitempty"`
	Animation        string                      `json:"animation,omitempty"`
	HighlightMode    string                      `json:"highlight_mode,omitempty"`
	HighlightBG      string                      `json:"highlight_bg,omitempty"`
	ShowCreatorID    string                      `json:"show_creator_id,omitempty"`
}

// stitchCaptionProject is the stitch store surface these tools use.
// Writes go through Commit, which applies upsert_caption.
type stitchCaptionProject interface {
	Get(ctx context.Context, ownerID, projectID pgtype.UUID) (stitch.Snapshot, error)
	Commit(ctx context.Context, ownerID, projectID pgtype.UUID, expectedRevision int64, key string, actor stitch.Actor, summary string, ops []stitch.Operation) (stitch.Result, error)
}

// registerTeaserCaptionTools registers the bounded caption styling workflow.
func registerTeaserCaptionTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	projects := stitch.NewStore(dbc)
	registerCaptionPresetTools(srv, dbc)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_fonts",
		Description: "List installed caption font families and available weights. Unknown families are rejected by caption style mutations.",
	}, listCaptionFonts())
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "style_teaser_captions",
		Description: "Format owned Stitch captions for a 9:16 teaser. Optionally imports archive captions, wraps readable phrases, applies basic/bold/outlined/karaoke styling, preserves source links, and queues alignment for estimated chunks on commit. Bold and karaoke include a heavy black outline. Optional font, font_size, bold, outline_width, and outline_color override the preset; max_lines is enforced even before alignment. A two-pane portrait defaults to the pane seam instead of the lower third. Requires mcp:write.",
	}, styleTeaserCaptionsMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_stitch_captions",
		Description: "Read captions on an owned Stitch project. Each caption includes id, text, start, end, x, y, and style. Does not write. An unknown project is not found.",
	}, getStitchCaptions(projects))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "update_stitch_caption",
		Description: "Edit caption text, start, end, or position on an owned Stitch project. Position presets are seam, top, center, and lower_third. dry_run returns the captions it would write and does not write. An unknown caption is not found. operation_key is optional; the server mints one when it is omitted, and it does not have to be a UUID. Applies upsert_caption. Requires mcp:write.",
	}, updateStitchCaption(projects))
}

type listCaptionFontsArgs struct{}

func listCaptionFonts() func(context.Context, *mcpsdk.CallToolRequest, *listCaptionFontsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(context.Context, *mcpsdk.CallToolRequest, *listCaptionFontsArgs) (*mcpsdk.CallToolResult, any, error) {
		fonts := make([]map[string]any, 0)
		for _, face := range typefaces.Installed() {
			weights := face.Weights
			if len(weights) == 0 {
				if face.Bold != "" && face.Bold != face.Regular {
					weights = []int{400, 700}
				} else {
					weights = []int{400}
				}
			}
			source := face.Source
			if source != "bundled" {
				source = "uploaded"
			}
			fonts = append(fonts, map[string]any{"family": face.Family, "weights": weights, "source": source})
		}
		return jsonResult(map[string]any{"fonts": fonts})
	}
}

func styleTeaserCaptionsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *styleTeaserCaptionsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *styleTeaserCaptionsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("project_id, revision, and operation_key are required")
		}
		revision := a.Revision
		if revision == nil {
			revision = a.ExpectedRevision
		}
		if revision == nil || *revision < 0 {
			return nil, nil, fmt.Errorf("revision is required")
		}
		expectedRevision := *revision
		key := strings.TrimSpace(a.OperationKey)
		if len(key) < 1 || len(key) > 180 {
			return nil, nil, fmt.Errorf("operation_key must be 1-180 characters")
		}
		owner := tokenFrom(ctx)
		if owner == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		project, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id: %w", err)
		}
		margins := a.Margins
		if a.SafeMargin != 0 {
			margins = stitch.TeaserCaptionMargins{Left: a.SafeMargin, Right: a.SafeMargin, Top: a.SafeMargin, Bottom: a.SafeMargin}
		}
		store := stitch.NewStore(dbc)
		actorInfo := ActorFrom(ctx)
		actor := stitch.Actor{Kind: string(actorInfo.Kind), ID: actorInfo.ID, Name: actorInfo.ClientName}
		selected := append([]string(nil), a.CaptionIDs...)
		lang := strings.TrimSpace(a.Language)
		if a.ImportCaptions {
			if strings.TrimSpace(a.SegmentID) == "" {
				return nil, nil, fmt.Errorf("segment_id is required when import_captions is true")
			}
			if lang == "" {
				lang = "en"
			}
		}
		styleName := strings.TrimSpace(a.Style)
		var presetStyle *stitch.CaptionStyle
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(styleName)), "preset:") {
			presetName := strings.TrimSpace(styleName[len("preset:"):])
			if presetName == "" {
				return nil, nil, fmt.Errorf("preset name is required after preset:")
			}
			preset, err := stitch.ResolveCaptionPreset(ctx, dbc, owner.UserID, presetName, a.ShowCreatorID)
			if err != nil {
				return nil, nil, err
			}
			presetStyle = &preset
			styleName = "basic"
		}
		options := stitch.TeaserCaptionOptions{
			CaptionIDs: selected, Style: styleName, ShowCreatorID: a.ShowCreatorID, PresetStyle: presetStyle, Font: a.Font, FontSize: a.FontSize, Bold: a.Bold, OutlineWidth: a.OutlineWidth, OutlineColor: a.OutlineColor, MaxCharsPerLine: a.MaxCharsPerLine,
			MaxLines: a.MaxLines, MaxPhraseChars: a.MaxPhraseChars, Margins: margins, ChunkWords: a.ChunkWords,
			Uppercase: a.Uppercase, Shadow: a.Shadow, OutlineLayers: a.OutlineLayers, LetterSpacing: a.LetterSpacing, LineHeight: a.LineHeight, Animation: a.Animation, HighlightMode: a.HighlightMode, HighlightBG: a.HighlightBG,
		}
		if err := stitch.ValidateTeaserCaptionOptions(options); err != nil {
			return nil, nil, err
		}
		importSegment := ""
		importLanguage := ""
		if a.ImportCaptions {
			importSegment = a.SegmentID
			importLanguage = lang
		}
		operation, err := stitch.NewTeaserCaptionOperation(options, importSegment, importLanguage)
		if err != nil {
			return nil, nil, err
		}
		committed, err := store.Commit(ctx, owner.UserID, project, expectedRevision, key, actor, "Style teaser captions", []stitch.Operation{operation})
		if err != nil {
			return nil, nil, err
		}
		changed := map[string]bool{}
		for _, id := range committed.ChangedIDs {
			changed[id] = true
		}
		reportIDs := []string{}
		wanted := map[string]bool{}
		for _, id := range selected {
			wanted[id] = true
		}
		for _, c := range committed.Document.Captions {
			include := len(selected) == 0 || wanted[c.ID] || changed[c.ID]
			if a.ImportCaptions && len(selected) == 0 {
				include = c.SegmentID == a.SegmentID && c.Language == lang
			}
			if include {
				reportIDs = append(reportIDs, c.ID)
			}
		}
		if ops := teaserCaptionFontFitOps(committed.Document, reportIDs); len(ops) > 0 {
			refit, err := store.Commit(ctx, owner.UserID, project, committed.Revision, captionFontFitKey(key), actor, "Shrink overflowing teaser captions", ops)
			if err != nil {
				return nil, nil, err
			}
			committed = refit
		}
		formatted, err := stitch.TeaserCaptionReport(committed.Document, options, reportIDs)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(teaserCaptionResponse(a.ProjectID, key, committed, formatted, committed.Document))
	}
}

func captionFontFitKey(key string) string {
	return key + ":font-fit"
}

// shrinkTeaserCaptionFont lowers one caption's font until its wrapped lines
// fit the canvas. 28px is the floor. A line that already fits is unchanged,
// including the default 1080-wide 64px wrap.
func shrinkTeaserCaptionFont(width, height int, c stitch.Caption) stitch.Caption {
	if !stitch.CaptionLineOverflows(width, height, c.Style, c.Text) {
		return c
	}
	if !(c.Style.FontSize > teaserCaptionFontFloor) {
		return c
	}
	size := math.Floor(c.Style.FontSize)
	if size >= c.Style.FontSize {
		size = c.Style.FontSize - 1
	}
	for ; size >= teaserCaptionFontFloor; size-- {
		trial := c.Style
		trial.FontSize = size
		if !stitch.CaptionLineOverflows(width, height, trial, c.Text) {
			c.Style.FontSize = size
			return c
		}
	}
	c.Style.FontSize = teaserCaptionFontFloor
	return c
}

func teaserCaptionFontFitOps(d stitch.Document, ids []string) []stitch.Operation {
	selected := map[string]struct{}{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			selected[id] = struct{}{}
		}
	}
	if len(selected) == 0 {
		return nil
	}
	fitted := make([]stitch.Caption, 0)
	for i := range d.Captions {
		if _, ok := selected[d.Captions[i].ID]; !ok {
			continue
		}
		next := shrinkTeaserCaptionFont(d.Width, d.Height, d.Captions[i])
		if next.Style.FontSize == d.Captions[i].Style.FontSize {
			continue
		}
		fitted = append(fitted, next)
	}
	ops := make([]stitch.Operation, len(fitted))
	for i := range fitted {
		ops[i] = stitch.Operation{Type: "upsert_caption", Caption: &fitted[i]}
	}
	return ops
}

func teaserCaptionResponse(projectID, key string, result stitch.Result, formatted stitch.TeaserCaptionResult, d stitch.Document) map[string]any {
	response := map[string]any{
		"project_id":    projectID,
		"revision":      result.Revision,
		"operation_key": key,
		"result":        result,
		"captions":      formatted.Captions,
		"sources":       formatted.Sources,
		"warnings":      formatted.Warnings,
		"alignment":     formatted.Alignment,
		"safe_margins":  formatted.Margins,
		"next_calls":    teaserCaptionNextCalls(projectID, result, formatted, d),
	}
	return response
}

func teaserCaptionNextCalls(projectID string, result stitch.Result, formatted stitch.TeaserCaptionResult, d stitch.Document) []map[string]any {
	next := []map[string]any{}
	var duration int64
	for _, s := range d.Segments {
		if x := s.StartUS + s.DurationUS; x > duration {
			duration = x
		}
	}
	end := duration
	if end > 5_000_000 {
		end = 5_000_000
	}
	if end <= 0 {
		return next
	}
	next = append(next, map[string]any{
		"tool":      "stitch_preview",
		"arguments": map[string]any{"project_id": projectID, "revision": result.Revision, "operation_key": "preview-" + result.EditID.String(), "format": "mp4", "quality": "high", "caption_mode": "burn", "scope": "range", "start_us": int64(0), "end_us": end},
	})
	return next
}

type getStitchCaptionsArgs struct {
	ProjectID string `json:"project_id"`
}

type updateStitchCaptionArgs struct {
	ProjectID        string   `json:"project_id"`
	CaptionID        string   `json:"caption_id,omitempty"`
	CaptionIDs       []string `json:"caption_ids,omitempty"`
	Revision         *int64   `json:"revision,omitempty"`
	ExpectedRevision *int64   `json:"expected_revision,omitempty"`
	OperationKey     string   `json:"operation_key,omitempty" jsonschema:"Optional idempotency key. The server mints one when this is empty. A UUID is not required."`
	Text             *string  `json:"text,omitempty"`
	Start            *int64   `json:"start,omitempty" jsonschema:"Caption start on the project timeline, in microseconds"`
	End              *int64   `json:"end,omitempty" jsonschema:"Caption end on the project timeline, in microseconds"`
	StartUS          *int64   `json:"start_us,omitempty" jsonschema:"Alias of start"`
	EndUS            *int64   `json:"end_us,omitempty" jsonschema:"Alias of end"`
	Position         string   `json:"position,omitempty" jsonschema:"seam, top, center, or lower_third"`
	X                *float64 `json:"x,omitempty"`
	Y                *float64 `json:"y,omitempty"`
	DryRun           bool     `json:"dry_run,omitempty" jsonschema:"Return the captions that would be written and do not write"`
}

type captionUpdate struct {
	CaptionID  string
	CaptionIDs []string
	Text       *string
	Start      *int64
	End        *int64
	Position   string
	X          *float64
	Y          *float64
}

func getStitchCaptions(projects stitchCaptionProject) func(context.Context, *mcpsdk.CallToolRequest, *getStitchCaptionsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *getStitchCaptionsArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil || strings.TrimSpace(a.ProjectID) == "" {
			return nil, nil, fmt.Errorf("project_id is required")
		}
		owner := tokenFrom(ctx)
		if owner == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		project, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id: %w", err)
		}
		snap, err := projects.Get(ctx, owner.UserID, project)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"project_id": a.ProjectID,
			"revision":   snap.Revision,
			"captions":   stitchCaptionViews(snap.Document.Captions),
		})
	}
}

func updateStitchCaption(projects stitchCaptionProject) func(context.Context, *mcpsdk.CallToolRequest, *updateStitchCaptionArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *updateStitchCaptionArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || strings.TrimSpace(a.ProjectID) == "" {
			return nil, nil, fmt.Errorf("project_id is required")
		}
		owner := tokenFrom(ctx)
		if owner == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		project, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id: %w", err)
		}
		key := strings.TrimSpace(a.OperationKey)
		if key != "" && len(key) > 180 {
			return nil, nil, fmt.Errorf("operation_key must be 1-180 characters")
		}
		snap, err := projects.Get(ctx, owner.UserID, project)
		if err != nil {
			return nil, nil, err
		}
		start, end := a.Start, a.End
		if a.StartUS != nil {
			start = a.StartUS
		}
		if a.EndUS != nil {
			end = a.EndUS
		}
		ids, ops, err := planStitchCaptionUpdate(snap.Document, captionUpdate{
			CaptionID: a.CaptionID, CaptionIDs: a.CaptionIDs, Text: a.Text,
			Start: start, End: end, Position: a.Position, X: a.X, Y: a.Y,
		})
		if err != nil {
			return nil, nil, err
		}
		preview, _, err := stitch.Apply(snap.Document, ops)
		if err != nil {
			return nil, nil, err
		}
		views := stitchCaptionViews(captionsByID(preview, ids))
		if a.DryRun {
			body := map[string]any{
				"dry_run":    true,
				"project_id": a.ProjectID,
				"revision":   snap.Revision,
				"captions":   views,
			}
			if key != "" {
				body["operation_key"] = key
			}
			return jsonResult(body)
		}
		if key == "" {
			key = mintCaptionOperationKey()
		}
		rev := snap.Revision
		if a.Revision != nil {
			rev = *a.Revision
		} else if a.ExpectedRevision != nil {
			rev = *a.ExpectedRevision
		}
		if rev < 0 {
			return nil, nil, fmt.Errorf("revision is required")
		}
		actorInfo := ActorFrom(ctx)
		actor := stitch.Actor{Kind: string(actorInfo.Kind), ID: actorInfo.ID, Name: actorInfo.ClientName}
		committed, err := projects.Commit(ctx, owner.UserID, project, rev, key, actor, "Update stitch caption", ops)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"dry_run":       false,
			"project_id":    a.ProjectID,
			"revision":      committed.Revision,
			"operation_key": key,
			"captions":      stitchCaptionViews(captionsByID(committed.Document, ids)),
		})
	}
}

func mintCaptionOperationKey() string {
	return "update-caption-" + uuid.NewString()
}

func planStitchCaptionUpdate(d stitch.Document, in captionUpdate) ([]string, []stitch.Operation, error) {
	ids, err := selectCaptionIDs(d, in)
	if err != nil {
		return nil, nil, err
	}
	if in.Text == nil && in.Start == nil && in.End == nil && strings.TrimSpace(in.Position) == "" && in.X == nil && in.Y == nil {
		return nil, nil, fmt.Errorf("text, start, end, or position is required")
	}
	byID := map[string]stitch.Caption{}
	for _, c := range d.Captions {
		byID[c.ID] = c
	}
	edited := make([]stitch.Caption, len(ids))
	for i, id := range ids {
		c, ok := byID[id]
		if !ok {
			return nil, nil, fmt.Errorf("caption %q not found", id)
		}
		if in.Text != nil {
			c.Text = *in.Text
		}
		if in.Start != nil {
			c.StartUS = *in.Start
		}
		if in.End != nil {
			c.EndUS = *in.End
		}
		if pos := strings.TrimSpace(in.Position); pos != "" {
			x, y, err := stitch.PlaceCaptionAnchor(d.Width, d.Height, pos, c.Style.FontSize)
			if err != nil {
				return nil, nil, err
			}
			c.Style.X, c.Style.Y = x, y
		}
		if in.X != nil {
			if math.IsNaN(*in.X) || math.IsInf(*in.X, 0) {
				return nil, nil, fmt.Errorf("invalid caption position")
			}
			c.Style.X = *in.X
		}
		if in.Y != nil {
			if math.IsNaN(*in.Y) || math.IsInf(*in.Y, 0) {
				return nil, nil, fmt.Errorf("invalid caption position")
			}
			c.Style.Y = *in.Y
		}
		if c.StartUS < 0 || c.EndUS <= c.StartUS {
			return nil, nil, fmt.Errorf("invalid caption range")
		}
		edited[i] = c
	}
	ops := make([]stitch.Operation, len(edited))
	for i := range edited {
		ops[i] = stitch.Operation{Type: "upsert_caption", Caption: &edited[i]}
	}
	return ids, ops, nil
}

func selectCaptionIDs(d stitch.Document, in captionUpdate) ([]string, error) {
	var requested []string
	if id := strings.TrimSpace(in.CaptionID); id != "" {
		requested = append(requested, id)
	}
	for _, id := range in.CaptionIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, fmt.Errorf("caption_ids cannot contain an empty id")
		}
		requested = append(requested, id)
	}
	known := map[string]bool{}
	for _, c := range d.Captions {
		known[c.ID] = true
	}
	if len(requested) == 0 {
		for _, c := range d.Captions {
			requested = append(requested, c.ID)
		}
	}
	if len(requested) == 0 {
		return nil, fmt.Errorf("caption not found")
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(requested))
	for _, id := range requested {
		if seen[id] {
			continue
		}
		seen[id] = true
		if !known[id] {
			return nil, fmt.Errorf("caption %q not found", id)
		}
		out = append(out, id)
	}
	return out, nil
}

func captionsByID(d stitch.Document, ids []string) []stitch.Caption {
	want := map[string]int{}
	for i, id := range ids {
		want[id] = i
	}
	out := make([]stitch.Caption, len(ids))
	found := make([]bool, len(ids))
	for _, c := range d.Captions {
		i, ok := want[c.ID]
		if !ok || found[i] {
			continue
		}
		out[i] = c
		found[i] = true
	}
	return out
}

func stitchCaptionViews(caps []stitch.Caption) []map[string]any {
	out := make([]map[string]any, 0, len(caps))
	for _, c := range caps {
		out = append(out, map[string]any{
			"id":    c.ID,
			"text":  c.Text,
			"start": c.StartUS,
			"end":   c.EndUS,
			"x":     c.Style.X,
			"y":     c.Style.Y,
			"style": c.Style,
		})
	}
	return out
}
