package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/thumbassets"
	"thirdcoast.systems/rewind/internal/thumbs"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
	"thirdcoast.systems/rewind/internal/thumbvariety"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

var errTemplatesUnavailable = errors.New("thumbnail templates are unavailable")

var templateKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// subjectRequestArg is the optional suggest_thumbnail_frames picker request.
type subjectRequestArg struct {
	Kind     string `json:"kind,omitempty"`
	Speaker  string `json:"speaker,omitempty"`
	PersonID string `json:"person_id,omitempty"`
	Emotion  string `json:"emotion,omitempty"`
}

type templateRenderIn struct {
	Actor    thumbs.Actor
	Project  pgtype.UUID
	Template string
	Hook     string
	Hook2    string
	Aspect   string
	Width    int
	Show     string
	Frames   []thumbFrame
	DryRun   bool
	Select   bool
}

type loadedTemplateFrames struct {
	Images  []image.Image
	Native  []image.Point
	Specs   []thumbFrame
	Channel pgtype.UUID
	Creator pgtype.UUID
}

type templateDeps struct {
	dbc             *db.DatabaseConnection
	service         *thumbs.Service
	locked          func(context.Context, pgtype.UUID) (*bool, error)
	listTemplates   func(context.Context) ([]*db.ThumbnailTemplate, error)
	getTemplate     func(context.Context, string) (*db.ThumbnailTemplate, error)
	themeByKey      func(context.Context, string) (*db.ShowTheme, error)
	themeForChannel func(context.Context, pgtype.UUID) (*db.ShowTheme, error)
	themeForCreator func(context.Context, pgtype.UUID) (*db.ShowTheme, error)
	recent          func(context.Context, pgtype.UUID) ([]string, error)
	loadFrames      func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error)
	save            func(context.Context, thumbs.Actor, pgtype.UUID, string, []byte, int, int, string, bool) (thumbs.Thumbnail, error)
	usage           func(context.Context, pgtype.UUID, string, pgtype.UUID, pgtype.UUID, string) error
}

func registerThumbnailTemplateTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection, service *thumbs.Service) {
	if srv == nil {
		return
	}
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "save_thumbnail_template", Description: "Save a thumbnail template. spec is a thumbtmpl template document."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *saveThumbnailTemplateArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		return toolResult(saveThumbnailTemplate(ctx, dbc, *in))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_thumbnail_template", Description: "Read one thumbnail template by key."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *templateKeyArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		return toolResult(getThumbnailTemplate(ctx, dbc, in.Key))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_thumbnail_templates", Description: "List thumbnail templates."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		return toolResult(listThumbnailTemplates(ctx, dbc))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "update_thumbnail_template", Description: "Update a thumbnail template. A spec replaces the stored document. name, description, and tags change only when sent."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *updateThumbnailTemplateArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		return toolResult(updateThumbnailTemplate(ctx, dbc, *in))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_thumbnail_template", Description: "Delete a thumbnail template by key."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *templateKeyArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		return toolResult(deleteThumbnailTemplate(ctx, dbc, in.Key))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "template_from_thumbnail", Description: "Build a thumbnail template from a poster spec. Pixel boxes are fractions of the authored canvas. dry_run does not insert."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *templateFromThumbnailArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		actor, err := thumbnailActor(ctx)
		if err != nil {
			return nil, nil, err
		}
		return toolResult(templateFromThumbnail(ctx, service, dbc, actor, *in))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "save_show_theme", Description: "Save a show theme. spec is a thumbtmpl theme document."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *saveShowThemeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		return toolResult(saveShowTheme(ctx, dbc, *in))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_show_themes", Description: "List show themes."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		return toolResult(listShowThemes(ctx, dbc))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_show_theme", Description: "Read a show theme. Lookup order is channel_id, show_creator_id, then key."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *getShowThemeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		return toolResult(getShowTheme(ctx, dbc, *in))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_show_theme", Description: "Delete a show theme by key."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *templateKeyArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		return toolResult(deleteShowTheme(ctx, dbc, in.Key))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "describe_thumbnail_templates", Description: "List template enums plus stored templates and show themes."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if err := requireThumbnailRead(ctx); err != nil {
			return nil, nil, err
		}
		return jsonResult(describeThumbnailTemplates(ctx, dbc))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "make_thumbnail_variants", Description: "Render several thumbnail templates for one hook. dry_run writes nothing and does not change the selected thumbnail."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *makeThumbnailVariantsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		actor, err := thumbnailActor(ctx)
		if err != nil {
			return nil, nil, err
		}
		project, err := parseUUID(in.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		out, err := (templateDeps{dbc: dbc, service: service}).runThumbnailVariants(ctx, templateRenderIn{
			Actor: actor, Project: project, Hook: in.Hook, Hook2: in.Hook2, Aspect: in.Aspect, Width: in.Width, Show: in.Show, Frames: in.Frames, DryRun: in.DryRun,
		}, in.N)
		return toolResult(out, err)
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_thumbnail", Description: "Delete a draft or rendered thumbnail on an unlocked project. Approved, scheduled, and published projects cannot be deleted."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *deleteThumbnailArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		actor, err := thumbnailActor(ctx)
		if err != nil {
			return nil, nil, err
		}
		if err = deleteDraftThumbnail(ctx, dbc, service, actor, in.ThumbnailID); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"deleted": true, "thumbnail_id": in.ThumbnailID})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_thumb_style", Description: "Delete a saved thumb style for the actor. Built-in presets cannot be deleted."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *deleteThumbStyleArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, errors.New("arguments are required")
		}
		actor, err := thumbnailActor(ctx)
		if err != nil && !builtinThumbStyle(in.Key) && strings.TrimSpace(in.Key) != "" {
			return nil, nil, err
		}
		if err = deleteThumbStyle(ctx, dbc, actor, in.Key, in.ProjectID); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"deleted": true, "key": strings.TrimSpace(in.Key)})
	})
}

func thumbnailActor(ctx context.Context) (thumbs.Actor, error) {
	token := tokenFrom(ctx)
	if token == nil || !token.UserID.Valid {
		return thumbs.Actor{}, errors.New("authenticated actor required")
	}
	return thumbs.Actor{UserID: token.UserID, ActorID: token.ID, Kind: "bot", Name: token.Name}, nil
}

func toolResult(out any, err error) (*mcpsdk.CallToolResult, any, error) {
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(out)
}

func makeThumbnailFromTemplate(ctx context.Context, dbc *db.DatabaseConnection, service *thumbs.Service, actor thumbs.Actor, project pgtype.UUID, a *legacyThumbnailAliasArgs) (*mcpsdk.CallToolResult, any, error) {
	if a == nil || strings.TrimSpace(a.Hook) == "" {
		return nil, nil, errors.New("hook is required")
	}
	out, err := (templateDeps{dbc: dbc, service: service}).runTemplateThumbnail(ctx, templateRenderIn{
		Actor: actor, Project: project, Template: a.Template, Hook: a.Hook, Hook2: a.Hook2,
		Aspect: a.Aspect, Width: a.Width, Show: a.Show, Frames: a.Frames, DryRun: a.DryRun, Select: true,
	})
	return toolResult(out, err)
}

func (d templateDeps) runTemplateThumbnail(ctx context.Context, in templateRenderIn) (map[string]any, error) {
	if strings.TrimSpace(in.Hook) == "" {
		return nil, errors.New("hook is required")
	}
	if strings.TrimSpace(in.Aspect) == "" {
		in.Aspect = thumbtmpl.Aspect16x9
	}
	if !in.DryRun {
		if err := d.projectLocked(ctx, in.Project); err != nil {
			return nil, err
		}
	}
	loaded, err := d.load(ctx, in)
	if err != nil {
		return nil, err
	}
	theme, err := d.resolveTheme(ctx, in.Show, loaded.Channel, loaded.Creator)
	if err != nil {
		return nil, err
	}
	recent, err := d.recentKeys(ctx, loaded.Channel)
	if err != nil {
		return nil, err
	}
	tmpl, err := d.resolveTemplate(ctx, in.Template, theme, in.Aspect, frameBudget(in.Project, in.Frames, len(loaded.Images)), recent)
	if err != nil {
		return nil, err
	}
	return d.renderOne(ctx, in, tmpl, theme, loaded)
}

func (d templateDeps) runThumbnailVariants(ctx context.Context, in templateRenderIn, n int) (map[string]any, error) {
	if strings.TrimSpace(in.Hook) == "" {
		return nil, errors.New("hook is required")
	}
	if strings.TrimSpace(in.Aspect) == "" {
		in.Aspect = thumbtmpl.Aspect16x9
	}
	if !in.DryRun {
		if err := d.projectLocked(ctx, in.Project); err != nil {
			return nil, err
		}
	}
	loaded, err := d.load(ctx, in)
	if err != nil {
		return nil, err
	}
	theme, err := d.resolveTheme(ctx, in.Show, loaded.Channel, loaded.Creator)
	if err != nil {
		return nil, err
	}
	recent, err := d.recentKeys(ctx, loaded.Channel)
	if err != nil {
		return nil, err
	}
	cands, byKey, err := d.candidatePool(ctx)
	if err != nil {
		return nil, err
	}
	people := frameBudget(in.Project, in.Frames, len(loaded.Images))
	cands = templatesForPeople(cands, byKey, in.Aspect, people)
	keys, err := pickTemplateKeys(n, theme.AllowedTemplates, people, recent, cands)
	if err != nil {
		return nil, err
	}
	variants := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		tmpl, ok := byKey[key]
		if !ok {
			return nil, errors.New("thumbnail template not found")
		}
		one := in
		one.Template = key
		one.Select = false
		report, err := d.renderOne(ctx, one, tmpl, theme, loaded)
		if err != nil {
			return nil, err
		}
		variants = append(variants, report)
	}
	return map[string]any{"variants": variants}, nil
}

func (d templateDeps) renderOne(ctx context.Context, in templateRenderIn, tmpl thumbtmpl.Template, theme thumbtmpl.Theme, loaded loadedTemplateFrames) (map[string]any, error) {
	img, report, err := poster.RenderTemplate(ctx, poster.TemplateInput{
		Template:       tmpl,
		Aspect:         in.Aspect,
		Width:          in.Width,
		Hook:           in.Hook,
		Hook2:          in.Hook2,
		ShowName:       theme.Name,
		Theme:          theme,
		Frames:         loaded.Images,
		Native:         loaded.Native,
		OpenAsset:      thumbassets.Open,
		InstalledFonts: installedFontFamilies(),
	})
	if err != nil {
		return nil, err
	}
	specs := loaded.Specs
	if len(specs) == 0 {
		specs = in.Frames
	}
	report.Frames = stampFrameUses(report.Frames, specs)
	raw, err := encodeTemplateImage(img, in.Aspect)
	if err != nil {
		return nil, err
	}
	if in.DryRun {
		report.DryRun = true
		report.PNGURL = ""
		return templateResult(in.Project, "", report, "", true, len(raw)), nil
	}
	saved, err := d.persist(ctx, in.Actor, in.Project, tmpl.Key, raw, report.Width, report.Height, in.Hook, in.Select)
	if err != nil {
		return nil, err
	}
	var video pgtype.UUID
	if len(specs) > 0 {
		_ = video.Scan(specs[0].VideoID)
	}
	if err = d.recordUsage(ctx, loaded.Channel, tmpl.Key, in.Project, video, in.Aspect); err != nil {
		return nil, err
	}
	url, err := SignThumbnailAssetURL(uuidString(saved.ID), uuidString(saved.AssetID), time.Now())
	if err != nil {
		return nil, err
	}
	return templateResult(in.Project, uuidString(saved.ID), report, url, false, len(raw)), nil
}

func (d templateDeps) projectLocked(ctx context.Context, project pgtype.UUID) error {
	if d.locked != nil {
		locked, err := d.locked(ctx, project)
		return thumbs.ProjectLockError(locked, err)
	}
	if d.dbc == nil || d.dbc.Pool == nil {
		return errTemplatesUnavailable
	}
	locked, err := d.dbc.Queries(ctx).ThumbnailProjectLocked(ctx, project)
	return thumbs.ProjectLockError(locked, err)
}

func (d templateDeps) load(ctx context.Context, in templateRenderIn) (loadedTemplateFrames, error) {
	if d.loadFrames != nil {
		return d.loadFrames(ctx, in.Project, in.Frames)
	}
	specs, err := projectTemplateFrames(ctx, d.dbc, in.Actor, in.Project, in.Frames)
	if err != nil {
		return loadedTemplateFrames{}, err
	}
	return loadTemplateSources(ctx, d.dbc, in.Project, specs)
}

func projectTemplateFrames(ctx context.Context, dbc *db.DatabaseConnection, actor thumbs.Actor, project pgtype.UUID, requested []thumbFrame) ([]thumbFrame, error) {
	if len(requested) > 0 {
		if len(requested) > 8 {
			return nil, errors.New("frames must contain at most eight source frames")
		}
		return requested, nil
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, errTemplatesUnavailable
	}
	snap, err := stitch.NewStore(dbc).ReadSnapshot(ctx, actor.UserID, project)
	if err != nil {
		return nil, err
	}
	frames := make([]thumbFrame, 0, 3)
	for _, seg := range snap.Document.Segments {
		if strings.TrimSpace(seg.VideoID) == "" || seg.Type == "gap" {
			continue
		}
		frames = append(frames, thumbFrame{
			VideoID: seg.VideoID,
			T:       float64(seg.SourceInUS)/1e6 + float64(seg.DurationUS)/2e6,
		})
		if len(frames) == 3 {
			break
		}
	}
	if len(frames) == 0 {
		if sp, ok := scratchProject(project); ok && sp.VideoID != "" {
			return []thumbFrame{{VideoID: sp.VideoID, T: sp.T}}, nil
		}
		return nil, errors.New("project has no accessible source video")
	}
	return frames, nil
}

func loadTemplateSources(ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID, specs []thumbFrame) (loadedTemplateFrames, error) {
	out := loadedTemplateFrames{Specs: specs}
	for i, spec := range specs {
		img, err := thumbs.LoadTemplateFrame(ctx, dbc, spec.VideoID, spec.T)
		if err != nil {
			return loadedTemplateFrames{}, err
		}
		out.Images = append(out.Images, img)
		b := img.Bounds()
		out.Native = append(out.Native, image.Pt(b.Dx(), b.Dy()))
		if i == 0 {
			meta, metaErr := thumbs.TemplateVideoContextFor(ctx, dbc, spec.VideoID)
			if metaErr == nil {
				out.Channel = meta.Channel
				out.Creator = meta.Creator
			}
		}
	}
	if sp, ok := scratchProject(project); ok {
		if !out.Channel.Valid {
			var id pgtype.UUID
			if id.Scan(sp.ChannelID) == nil {
				out.Channel = id
			}
		}
		if !out.Creator.Valid {
			var id pgtype.UUID
			if id.Scan(sp.ShowCreatorID) == nil {
				out.Creator = id
			}
		}
	}
	return out, nil
}

// templatePeople uses the number of requested frames when the caller passed them.
// Otherwise it uses the scratch project's People field. There is no distinct-person
// column on a stitch project, so every other project counts as one person.
func frameBudget(project pgtype.UUID, frames []thumbFrame, loaded int) int {
	if loaded > 0 {
		return loaded
	}
	return templatePeople(project, frames)
}

// templatesForPeople drops compositions that need more subject frames than
// the render has. A one-person cover must not pick a split or an inset.
func templatesForPeople(cands []thumbvariety.Candidate, byKey map[string]thumbtmpl.Template, aspect string, people int) []thumbvariety.Candidate {
	if people < 1 {
		people = 1
	}
	out := make([]thumbvariety.Candidate, 0, len(cands))
	for _, cand := range cands {
		tmpl, ok := byKey[cand.Key]
		if !ok || subjectNeed(tmpl, aspect) > people {
			continue
		}
		out = append(out, cand)
	}
	return out
}

func subjectNeed(tmpl thumbtmpl.Template, aspect string) int {
	variants := make([]thumbtmpl.Variant, 0, 1)
	if variant, ok := tmpl.Variants[aspect]; ok {
		variants = append(variants, variant)
	} else {
		for _, variant := range tmpl.Variants {
			variants = append(variants, variant)
		}
	}
	need := 0
	consider := func(slot string) {
		n := 0
		switch slot {
		case thumbtmpl.SlotSubject1:
			n = 1
		case thumbtmpl.SlotSubject2:
			n = 2
		case thumbtmpl.SlotSubject3:
			n = 3
		}
		if n > need {
			need = n
		}
	}
	for _, variant := range variants {
		consider(variant.Background.FrameSlot)
		for _, layer := range variant.Layers {
			consider(layer.Slot)
		}
	}
	return need
}

func templatePeople(project pgtype.UUID, frames []thumbFrame) int {
	if len(frames) > 0 {
		return len(frames)
	}
	if sp, ok := scratchProject(project); ok && sp.People > 0 {
		return sp.People
	}
	return 1
}

func scratchProject(project pgtype.UUID) (thumbtmpl.ScratchProject, bool) {
	if !project.Valid {
		return thumbtmpl.ScratchProject{}, false
	}
	set, err := thumbtmpl.LoadScratch()
	if err != nil {
		return thumbtmpl.ScratchProject{}, false
	}
	id := uuidString(project)
	for _, item := range set.Projects {
		if strings.EqualFold(item.ID, id) {
			return item, true
		}
	}
	return thumbtmpl.ScratchProject{}, false
}

func (d templateDeps) resolveTheme(ctx context.Context, show string, channel, creator pgtype.UUID) (thumbtmpl.Theme, error) {
	// Theme order: a stored theme key in show, else the frame video's channel,
	// else that video's show creator. If none of those exist, use the comedy
	// fallback: key comedy, name Comedy, accent #FFD400, fill #FFFFFF,
	// outline #111111, fonts Anton. A missing row falls through. Any other
	// query error is returned and is not replaced with the fallback.
	show = strings.TrimSpace(show)
	if show != "" {
		theme, ok, err := d.lookupTheme(ctx, themeByKey, show, pgtype.UUID{})
		if err != nil {
			return thumbtmpl.Theme{}, err
		}
		if ok {
			return theme, nil
		}
	}
	if channel.Valid {
		theme, ok, err := d.lookupTheme(ctx, themeByChannel, "", channel)
		if err != nil {
			return thumbtmpl.Theme{}, err
		}
		if ok {
			return theme, nil
		}
	}
	if creator.Valid {
		theme, ok, err := d.lookupTheme(ctx, themeByCreator, "", creator)
		if err != nil {
			return thumbtmpl.Theme{}, err
		}
		if ok {
			return theme, nil
		}
	}
	return defaultComedyTheme(), nil
}

type themeLookup int

const (
	themeByKey themeLookup = iota
	themeByChannel
	themeByCreator
)

func (d templateDeps) lookupTheme(ctx context.Context, kind themeLookup, key string, id pgtype.UUID) (thumbtmpl.Theme, bool, error) {
	var row *db.ShowTheme
	var err error
	switch kind {
	case themeByChannel:
		if d.themeForChannel != nil {
			row, err = d.themeForChannel(ctx, id)
		} else if d.dbc == nil || d.dbc.Pool == nil {
			err = pgx.ErrNoRows
		} else {
			row, err = d.dbc.Queries(ctx).GetShowThemeForChannel(ctx, id)
		}
	case themeByCreator:
		if d.themeForCreator != nil {
			row, err = d.themeForCreator(ctx, id)
		} else if d.dbc == nil || d.dbc.Pool == nil {
			err = pgx.ErrNoRows
		} else {
			row, err = d.dbc.Queries(ctx).GetShowThemeForCreator(ctx, id)
		}
	default:
		if d.themeByKey != nil {
			row, err = d.themeByKey(ctx, key)
		} else if d.dbc == nil || d.dbc.Pool == nil {
			err = pgx.ErrNoRows
		} else {
			row, err = d.dbc.Queries(ctx).GetShowThemeByKey(ctx, key)
		}
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return thumbtmpl.Theme{}, false, nil
		}
		return thumbtmpl.Theme{}, false, err
	}
	if row == nil {
		return thumbtmpl.Theme{}, false, nil
	}
	theme, err := themeFromRow(row)
	if err != nil {
		return thumbtmpl.Theme{}, false, err
	}
	return theme, true, nil
}

func themeFromRow(row *db.ShowTheme) (thumbtmpl.Theme, error) {
	theme, err := thumbtmpl.ParseTheme(row.Body)
	if err != nil {
		return thumbtmpl.Theme{}, err
	}
	if strings.TrimSpace(theme.Key) == "" {
		theme.Key = row.Key
	}
	if strings.TrimSpace(theme.Name) == "" {
		theme.Name = row.Name
	}
	if err = theme.Validate(); err != nil {
		return thumbtmpl.Theme{}, err
	}
	return theme, nil
}

func defaultComedyTheme() thumbtmpl.Theme {
	return thumbtmpl.Theme{
		Key:     "comedy",
		Name:    "Comedy",
		Accent:  "#FFD400",
		Fill:    "#FFFFFF",
		Outline: "#111111",
		Fonts:   []string{"Anton"},
	}
}

func (d templateDeps) recentKeys(ctx context.Context, channel pgtype.UUID) ([]string, error) {
	if !channel.Valid {
		return nil, nil
	}
	if d.recent != nil {
		return d.recent(ctx, channel)
	}
	if d.dbc == nil || d.dbc.Pool == nil {
		return nil, nil
	}
	rows, err := d.dbc.Queries(ctx).ListRecentThumbnailTemplateKeys(ctx, &db.ListRecentThumbnailTemplateKeysParams{
		ChannelID: channel,
		RowLimit:  int32(thumbtmpl.DefaultRecentWindow),
	})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row != nil && row.TemplateKey != "" {
			out = append(out, row.TemplateKey)
		}
	}
	return out, nil
}

func (d templateDeps) resolveTemplate(ctx context.Context, key string, theme thumbtmpl.Theme, aspect string, people int, recent []string) (thumbtmpl.Template, error) {
	key = strings.TrimSpace(key)
	if strings.EqualFold(key, thumbtmpl.AutoTemplate) {
		cands, byKey, err := d.candidatePool(ctx)
		if err != nil {
			return thumbtmpl.Template{}, err
		}
		cands = templatesForPeople(cands, byKey, aspect, people)
		picked, err := thumbvariety.Pick(theme.AllowedTemplates, people, recent, 0, cands)
		if err != nil {
			return thumbtmpl.Template{}, err
		}
		tmpl, ok := byKey[picked]
		if !ok {
			return thumbtmpl.Template{}, errors.New("thumbnail template not found")
		}
		return tmpl, nil
	}
	return d.oneTemplate(ctx, key)
}

func (d templateDeps) candidatePool(ctx context.Context) ([]thumbvariety.Candidate, map[string]thumbtmpl.Template, error) {
	rows, err := d.templateRows(ctx)
	if err != nil {
		return nil, nil, err
	}
	cands := make([]thumbvariety.Candidate, 0, len(rows))
	byKey := make(map[string]thumbtmpl.Template, len(rows))
	for _, row := range rows {
		if row == nil || strings.TrimSpace(row.Key) == "" || strings.EqualFold(row.Key, thumbtmpl.AutoTemplate) {
			continue
		}
		tmpl, err := thumbtmpl.ParseTemplate(row.Spec)
		if err != nil {
			return nil, nil, err
		}
		cands = append(cands, thumbvariety.Candidate{Key: row.Key, Tags: append([]string(nil), row.Tags...)})
		byKey[row.Key] = tmpl
	}
	return cands, byKey, nil
}

func (d templateDeps) templateRows(ctx context.Context) ([]*db.ThumbnailTemplate, error) {
	if d.listTemplates != nil {
		return d.listTemplates(ctx)
	}
	if d.dbc == nil || d.dbc.Pool == nil {
		return nil, errTemplatesUnavailable
	}
	return d.dbc.Queries(ctx).ListThumbnailTemplates(ctx)
}

func (d templateDeps) oneTemplate(ctx context.Context, key string) (thumbtmpl.Template, error) {
	var row *db.ThumbnailTemplate
	var err error
	if d.getTemplate != nil {
		row, err = d.getTemplate(ctx, key)
	} else if d.dbc == nil || d.dbc.Pool == nil {
		return thumbtmpl.Template{}, errTemplatesUnavailable
	} else {
		row, err = d.dbc.Queries(ctx).GetThumbnailTemplate(ctx, key)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return thumbtmpl.Template{}, errors.New("thumbnail template not found")
		}
		return thumbtmpl.Template{}, err
	}
	if row == nil {
		return thumbtmpl.Template{}, errors.New("thumbnail template not found")
	}
	tmpl, err := thumbtmpl.ParseTemplate(row.Spec)
	if err != nil {
		return thumbtmpl.Template{}, err
	}
	return tmpl, nil
}

func (d templateDeps) persist(ctx context.Context, actor thumbs.Actor, project pgtype.UUID, name string, raw []byte, w, h int, note string, selectIt bool) (thumbs.Thumbnail, error) {
	if d.save != nil {
		return d.save(ctx, actor, project, name, raw, w, h, note, selectIt)
	}
	if d.service == nil {
		return thumbs.Thumbnail{}, errTemplatesUnavailable
	}
	return d.service.SaveTemplateRender(ctx, actor, project, name, raw, w, h, note, selectIt)
}

func (d templateDeps) recordUsage(ctx context.Context, channel pgtype.UUID, key string, project, video pgtype.UUID, aspect string) error {
	if !channel.Valid {
		return nil
	}
	if d.usage != nil {
		return d.usage(ctx, channel, key, project, video, aspect)
	}
	if d.dbc == nil || d.dbc.Pool == nil {
		return nil
	}
	return d.dbc.Queries(ctx).InsertThumbnailTemplateUsage(ctx, &db.InsertThumbnailTemplateUsageParams{
		ChannelID:   channel,
		TemplateKey: key,
		ProjectID:   project,
		VideoID:     video,
		Aspect:      aspect,
	})
}

func encodeTemplateImage(img image.Image, aspect string) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	if buf.Len() <= thumbtmpl.MaxUploadBytes {
		return buf.Bytes(), nil
	}
	return poster.EncodeUpload(img, aspect)
}

func templateResult(project pgtype.UUID, thumbID string, report thumbtmpl.RenderReport, pngURL string, dry bool, n int) map[string]any {
	frames := report.Frames
	if frames == nil {
		frames = []thumbtmpl.FrameUse{}
	}
	warnings := report.Warnings
	if warnings == nil {
		warnings = []thumbtmpl.Warning{}
	}
	out := map[string]any{
		"project_id":     uuidString(project),
		"template":       report.TemplateKey,
		"aspect":         report.Aspect,
		"width":          report.Width,
		"height":         report.Height,
		"frames":         frames,
		"warnings":       warnings,
		"png_url":        pngURL,
		"thumbnail_path": pngURL,
		"dry_run":        dry,
		"bytes":          n,
	}
	if !dry && thumbID != "" {
		out["thumbnail_id"] = thumbID
	}
	return out
}

func stampFrameUses(frames []thumbtmpl.FrameUse, specs []thumbFrame) []thumbtmpl.FrameUse {
	if frames == nil {
		return []thumbtmpl.FrameUse{}
	}
	for i := range frames {
		idx := subjectFrameIndex(frames[i].Slot)
		if idx >= 0 && idx < len(specs) {
			frames[i].VideoID = specs[idx].VideoID
			frames[i].T = specs[idx].T
		}
	}
	return frames
}

func subjectFrameIndex(slot string) int {
	switch slot {
	case thumbtmpl.SlotSubject1:
		return 0
	case thumbtmpl.SlotSubject2:
		return 1
	case thumbtmpl.SlotSubject3:
		return 2
	default:
		return -1
	}
}

func installedFontFamilies() []string {
	faces := typefaces.Installed()
	out := make([]string, 0, len(faces))
	seen := map[string]bool{}
	for _, face := range faces {
		name := strings.TrimSpace(face.Family)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out
}

func clampVariantCount(n int) int {
	if n <= 0 {
		n = 4
	}
	if n > 8 {
		return 8
	}
	return n
}

func pickTemplateKeys(n int, allowed []string, people int, recent []string, cands []thumbvariety.Candidate) ([]string, error) {
	n = clampVariantCount(n)
	cur := append([]string(nil), recent...)
	seen := map[string]bool{}
	keys := make([]string, 0, n)
	for len(keys) < n {
		key, err := thumbvariety.Pick(allowed, people, cur, 0, cands)
		if err != nil {
			if len(keys) == 0 {
				return nil, err
			}
			break
		}
		if seen[key] {
			break
		}
		seen[key] = true
		keys = append(keys, key)
		cur = append([]string{key}, cur...)
	}
	if len(keys) == 0 {
		return nil, errors.New("no template to pick")
	}
	return keys, nil
}

type saveThumbnailTemplateArgs struct {
	Key         string   `json:"key,omitempty"`
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Spec        any      `json:"spec" jsonschema:"Thumbnail template document."`
	PreviewPath string   `json:"preview_path,omitempty"`
}

type updateThumbnailTemplateArgs struct {
	Key         string    `json:"key"`
	Name        *string   `json:"name,omitempty"`
	Description *string   `json:"description,omitempty"`
	Tags        *[]string `json:"tags,omitempty"`
	Spec        any       `json:"spec,omitempty" jsonschema:"Thumbnail template document. Omit it to keep the stored document."`
}

type templateKeyArgs struct {
	Key string `json:"key"`
}

type saveShowThemeArgs struct {
	Key           string `json:"key,omitempty"`
	Name          string `json:"name,omitempty"`
	ShowCreatorID string `json:"show_creator_id,omitempty"`
	ChannelID     string `json:"channel_id,omitempty"`
	Spec          any    `json:"spec" jsonschema:"Show theme document."`
}

type getShowThemeArgs struct {
	Key           string `json:"key,omitempty"`
	ChannelID     string `json:"channel_id,omitempty"`
	ShowCreatorID string `json:"show_creator_id,omitempty"`
}

type templateFromThumbnailArgs struct {
	ThumbnailID string `json:"thumbnail_id"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	DryRun      bool   `json:"dry_run,omitempty"`
}

type makeThumbnailVariantsArgs struct {
	ProjectID string       `json:"project_id"`
	Hook      string       `json:"hook"`
	N         int          `json:"n,omitempty"`
	Aspect    string       `json:"aspect,omitempty"`
	Show      string       `json:"show,omitempty"`
	Hook2     string       `json:"hook2,omitempty"`
	Width     int          `json:"width,omitempty"`
	DryRun    bool         `json:"dry_run,omitempty"`
	Frames    []thumbFrame `json:"frames,omitempty"`
}

type deleteThumbnailArgs struct {
	ThumbnailID string `json:"thumbnail_id"`
}

type deleteThumbStyleArgs struct {
	Key       string `json:"key"`
	ProjectID string `json:"project_id,omitempty"`
}

func saveThumbnailTemplate(ctx context.Context, dbc *db.DatabaseConnection, in saveThumbnailTemplateArgs) (any, error) {
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	rawSpec, err := specBytes(in.Spec)
	if err != nil {
		return nil, err
	}
	tmpl, err := templateFromSpec(rawSpec, in.Key, in.Name, in.Description, in.Tags, in.Tags != nil)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(tmpl)
	if err != nil {
		return nil, err
	}
	row, err := ready.Queries(ctx).UpsertThumbnailTemplate(ctx, &db.UpsertThumbnailTemplateParams{
		Key: tmpl.Key, Name: tmpl.Name, Description: tmpl.Description,
		Tags: tagsOrEmpty(tmpl.Tags), Spec: raw, PreviewPath: strings.TrimSpace(in.PreviewPath),
	})
	if err != nil {
		return nil, err
	}
	return templateRowJSON(row), nil
}

func updateThumbnailTemplate(ctx context.Context, dbc *db.DatabaseConnection, in updateThumbnailTemplateArgs) (any, error) {
	if err := rejectTemplateKey(in.Key); err != nil {
		return nil, err
	}
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(in.Key)
	row, err := ready.Queries(ctx).GetThumbnailTemplate(ctx, key)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("thumbnail template not found")
		}
		return nil, err
	}
	if row == nil {
		return nil, errors.New("thumbnail template not found")
	}
	rawSpec, err := specBytes(in.Spec)
	if err != nil {
		return nil, err
	}
	var tmpl thumbtmpl.Template
	if len(rawSpec) > 0 {
		tmpl, err = decodeTemplate(rawSpec)
		if err != nil {
			return nil, err
		}
	} else {
		tmpl, err = thumbtmpl.ParseTemplate(row.Spec)
		if err != nil {
			return nil, err
		}
	}
	tmpl.Key = key
	if in.Name != nil {
		tmpl.Name = strings.TrimSpace(*in.Name)
	} else if strings.TrimSpace(tmpl.Name) == "" {
		tmpl.Name = row.Name
	}
	if in.Description != nil {
		tmpl.Description = *in.Description
	} else if len(rawSpec) == 0 {
		tmpl.Description = row.Description
	}
	if in.Tags != nil {
		tmpl.Tags = *in.Tags
	} else if len(rawSpec) == 0 && tmpl.Tags == nil {
		tmpl.Tags = row.Tags
	}
	parsed, err := remarshalTemplate(tmpl)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(parsed)
	if err != nil {
		return nil, err
	}
	saved, err := ready.Queries(ctx).UpsertThumbnailTemplate(ctx, &db.UpsertThumbnailTemplateParams{
		Key: parsed.Key, Name: parsed.Name, Description: parsed.Description,
		Tags: tagsOrEmpty(parsed.Tags), Spec: raw,
	})
	if err != nil {
		return nil, err
	}
	return templateRowJSON(saved), nil
}

func getThumbnailTemplate(ctx context.Context, dbc *db.DatabaseConnection, key string) (any, error) {
	if err := rejectTemplateKey(key); err != nil {
		return nil, err
	}
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	row, err := ready.Queries(ctx).GetThumbnailTemplate(ctx, strings.TrimSpace(key))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("thumbnail template not found")
		}
		return nil, err
	}
	if row == nil {
		return nil, errors.New("thumbnail template not found")
	}
	return templateRowJSON(row), nil
}

func listThumbnailTemplates(ctx context.Context, dbc *db.DatabaseConnection) (any, error) {
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	rows, err := ready.Queries(ctx).ListThumbnailTemplates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, map[string]any{
			"key": row.Key, "name": row.Name, "description": row.Description,
			"tags": tagsOrEmpty(row.Tags), "version": row.Version, "preview_path": row.PreviewPath,
		})
	}
	return map[string]any{"templates": out}, nil
}

func deleteThumbnailTemplate(ctx context.Context, dbc *db.DatabaseConnection, key string) (any, error) {
	if err := rejectTemplateKey(key); err != nil {
		return nil, err
	}
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	n, err := ready.Queries(ctx).DeleteThumbnailTemplate(ctx, strings.TrimSpace(key))
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("thumbnail template not found")
	}
	return map[string]any{"deleted": true, "key": strings.TrimSpace(key)}, nil
}

func saveShowTheme(ctx context.Context, dbc *db.DatabaseConnection, in saveShowThemeArgs) (any, error) {
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	rawSpec, err := specBytes(in.Spec)
	if err != nil {
		return nil, err
	}
	theme, err := decodeTheme(rawSpec)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Key) != "" {
		theme.Key = strings.TrimSpace(in.Key)
	}
	if strings.TrimSpace(in.Name) != "" {
		theme.Name = strings.TrimSpace(in.Name)
	}
	if strings.TrimSpace(in.ShowCreatorID) != "" {
		theme.ShowCreatorID = strings.TrimSpace(in.ShowCreatorID)
	}
	if strings.TrimSpace(in.ChannelID) != "" {
		theme.ChannelID = strings.TrimSpace(in.ChannelID)
	}
	if err = theme.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(theme)
	if err != nil {
		return nil, err
	}
	var channel, creator pgtype.UUID
	if theme.ChannelID != "" {
		if err = channel.Scan(theme.ChannelID); err != nil {
			return nil, errors.New("invalid channel_id")
		}
	}
	if theme.ShowCreatorID != "" {
		if err = creator.Scan(theme.ShowCreatorID); err != nil {
			return nil, errors.New("invalid show_creator_id")
		}
	}
	row, err := ready.Queries(ctx).UpsertShowTheme(ctx, &db.UpsertShowThemeParams{
		Key: theme.Key, Name: theme.Name, ShowCreatorID: creator, ChannelID: channel, Body: raw,
	})
	if err != nil {
		return nil, err
	}
	return themeRowJSON(row), nil
}

func listShowThemes(ctx context.Context, dbc *db.DatabaseConnection) (any, error) {
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	rows, err := ready.Queries(ctx).ListShowThemes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, map[string]any{
			"key": row.Key, "name": row.Name,
			"show_creator_id": uuidString(row.ShowCreatorID), "channel_id": uuidString(row.ChannelID),
		})
	}
	return map[string]any{"themes": out}, nil
}

func getShowTheme(ctx context.Context, dbc *db.DatabaseConnection, in getShowThemeArgs) (any, error) {
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	q := ready.Queries(ctx)
	if strings.TrimSpace(in.ChannelID) != "" {
		var id pgtype.UUID
		if err = id.Scan(strings.TrimSpace(in.ChannelID)); err != nil {
			return nil, errors.New("invalid channel_id")
		}
		row, err := q.GetShowThemeForChannel(ctx, id)
		if err == nil && row != nil {
			return themeRowJSON(row), nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	if strings.TrimSpace(in.ShowCreatorID) != "" {
		var id pgtype.UUID
		if err = id.Scan(strings.TrimSpace(in.ShowCreatorID)); err != nil {
			return nil, errors.New("invalid show_creator_id")
		}
		row, err := q.GetShowThemeForCreator(ctx, id)
		if err == nil && row != nil {
			return themeRowJSON(row), nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	if strings.TrimSpace(in.Key) != "" {
		row, err := q.GetShowThemeByKey(ctx, strings.TrimSpace(in.Key))
		if err == nil && row != nil {
			return themeRowJSON(row), nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	return nil, errors.New("show theme not found")
}

func deleteShowTheme(ctx context.Context, dbc *db.DatabaseConnection, key string) (any, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("theme key is required")
	}
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	n, err := ready.Queries(ctx).DeleteShowTheme(ctx, key)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("show theme not found")
	}
	return map[string]any{"deleted": true, "key": key}, nil
}

func describeThumbnailTemplates(ctx context.Context, dbc *db.DatabaseConnection) map[string]any {
	out := map[string]any{
		"enums":     thumbtmpl.Enums(),
		"templates": []any{},
		"themes":    []any{},
	}
	if dbc == nil || dbc.Pool == nil {
		out["error"] = errTemplatesUnavailable.Error()
		return out
	}
	rows, err := dbc.Queries(ctx).ListThumbnailTemplates(ctx)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	themes, err := dbc.Queries(ctx).ListShowThemes(ctx)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	listed := make([]any, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		listed = append(listed, map[string]any{
			"key": row.Key, "name": row.Name, "description": row.Description,
			"tags": tagsOrEmpty(row.Tags), "aspects": templateAspects(row.Spec), "preview_url": row.PreviewPath,
		})
	}
	themeList := make([]any, 0, len(themes))
	for _, row := range themes {
		if row == nil {
			continue
		}
		themeList = append(themeList, map[string]any{"key": row.Key, "name": row.Name})
	}
	out["templates"] = listed
	out["themes"] = themeList
	return out
}

func templateAspects(spec []byte) []string {
	var tmpl thumbtmpl.Template
	if len(spec) == 0 || json.Unmarshal(spec, &tmpl) != nil || len(tmpl.Variants) == 0 {
		return []string{}
	}
	keys := make([]string, 0, len(tmpl.Variants))
	for key := range tmpl.Variants {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func templateFromThumbnail(ctx context.Context, service *thumbs.Service, dbc *db.DatabaseConnection, actor thumbs.Actor, in templateFromThumbnailArgs) (any, error) {
	if err := rejectTemplateKey(in.Key); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, errors.New("template name is required")
	}
	if service == nil {
		return nil, errTemplatesUnavailable
	}
	id, err := parseUUID(in.ThumbnailID)
	if err != nil {
		return nil, fmt.Errorf("invalid thumbnail_id")
	}
	row, err := service.Get(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	spec, err := poster.ParseSpec(row.Spec)
	if err != nil {
		return nil, err
	}
	tmpl, err := templateFromPosterSpec(spec, strings.TrimSpace(in.Key), strings.TrimSpace(in.Name))
	if err != nil {
		return nil, err
	}
	if in.DryRun {
		return map[string]any{"dry_run": true, "template": tmpl}, nil
	}
	ready, err := templateDB(dbc)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(tmpl)
	if err != nil {
		return nil, err
	}
	saved, err := ready.Queries(ctx).UpsertThumbnailTemplate(ctx, &db.UpsertThumbnailTemplateParams{
		Key: tmpl.Key, Name: tmpl.Name, Description: tmpl.Description, Tags: tagsOrEmpty(tmpl.Tags), Spec: raw,
	})
	if err != nil {
		return nil, err
	}
	return templateRowJSON(saved), nil
}

func templateFromPosterSpec(spec poster.Spec, key, name string) (thumbtmpl.Template, error) {
	cw, ch := 1280, 720
	if len(spec.Size) == 2 && spec.Size[0] >= 2 && spec.Size[1] >= 2 {
		cw, ch = spec.Size[0], spec.Size[1]
	}
	aspect := thumbtmpl.Aspect16x9
	if cw == 1080 && ch == 1920 {
		aspect = thumbtmpl.Aspect9x16
	}
	canvas := thumbtmpl.AuthoredCanvas{W: cw, H: ch}
	layers := make([]thumbtmpl.Layer, 0, len(spec.Layers))
	subjectN, textN := 0, 0
	for _, layer := range spec.Layers {
		switch strings.ToLower(layer.Type) {
		case "frame":
			kind := thumbtmpl.LayerFrame
			role := strings.ToLower(strings.TrimSpace(layer.Role))
			if role == "subject" || role == "host" {
				kind = thumbtmpl.LayerSubject
			}
			box, err := fractionLayerBox(layer.Box, canvas)
			if err != nil {
				return thumbtmpl.Template{}, err
			}
			next := thumbtmpl.Layer{Type: kind, Anchor: thumbtmpl.AnchorTopLeft, X: box[0], Y: box[1], W: box[2], H: box[3]}
			if kind == thumbtmpl.LayerSubject {
				next.Slot = subjectSlot(subjectN)
				subjectN++
			}
			layers = append(layers, next)
		case "text":
			x, y := 0.5, 0.5
			if len(layer.XY) == 2 {
				x = layer.XY[0] / float64(cw)
				y = layer.XY[1] / float64(ch)
			}
			size, err := thumbtmpl.LengthFrac(layer.Size, ch)
			if err != nil {
				return thumbtmpl.Template{}, err
			}
			// LengthFrac can exceed the template text cap. Store the cap so the document validates.
			if size > 0.5 {
				size = 0.5
			}
			if size < 0 {
				size = 0
			}
			next := thumbtmpl.Layer{
				Type: thumbtmpl.LayerText, Anchor: thumbtmpl.AnchorTopLeft,
				X: x, Y: y, W: 0.8, H: 0.2,
				Text: posterWordsText(layer.Words), Font: "{font}", Size: size, Fill: "{fill}",
			}
			if textN == 0 {
				next.Slot = thumbtmpl.SlotHook
			} else if textN == 1 {
				next.Slot = thumbtmpl.SlotHook2
			}
			textN++
			layers = append(layers, next)
		case "bar":
			box, err := fractionLayerBox(layer.Box, canvas)
			if err != nil {
				return thumbtmpl.Template{}, err
			}
			color := layer.Color
			if color == "" {
				color = "#111111"
			}
			layers = append(layers, thumbtmpl.Layer{
				Type: thumbtmpl.LayerShape, Shape: thumbtmpl.ShapeBar, Anchor: thumbtmpl.AnchorTopLeft,
				X: box[0], Y: box[1], W: box[2], H: box[3], Color: color,
			})
		}
	}
	if len(layers) == 0 {
		return thumbtmpl.Template{}, errors.New("thumbnail has no convertible layers")
	}
	tmpl := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         key,
		Name:        name,
		Variants: map[string]thumbtmpl.Variant{
			aspect: {Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#111111"}, Layers: layers},
		},
	}
	if err := tmpl.Validate(); err != nil {
		return thumbtmpl.Template{}, err
	}
	return tmpl, nil
}

func fractionLayerBox(box []float64, canvas thumbtmpl.AuthoredCanvas) ([4]float64, error) {
	if len(box) != 4 {
		return [4]float64{}, errors.New("layer box must be [x,y,w,h]")
	}
	x, y, w, h, err := thumbtmpl.FractionBox([4]float64{box[0], box[1], box[2], box[3]}, canvas)
	if err != nil {
		return [4]float64{}, err
	}
	return [4]float64{x, y, w, h}, nil
}

func subjectSlot(n int) string {
	switch n {
	case 0:
		return thumbtmpl.SlotSubject1
	case 1:
		return thumbtmpl.SlotSubject2
	default:
		return thumbtmpl.SlotSubject3
	}
}

func posterWordsText(words []poster.Word) string {
	parts := make([]string, 0, len(words))
	for _, word := range words {
		if word[0] != nil && strings.TrimSpace(*word[0]) != "" {
			parts = append(parts, strings.TrimSpace(*word[0]))
		}
	}
	return strings.Join(parts, " ")
}

func deleteDraftThumbnail(ctx context.Context, dbc *db.DatabaseConnection, service *thumbs.Service, actor thumbs.Actor, id string) error {
	ready, err := templateDB(dbc)
	if err != nil {
		return err
	}
	if service == nil {
		return errTemplatesUnavailable
	}
	thumb, err := parseUUID(id)
	if err != nil {
		return fmt.Errorf("invalid thumbnail_id")
	}
	if _, err = service.Get(ctx, actor, thumb); err != nil {
		return err
	}
	if _, err = ready.Queries(ctx).DeleteDraftThumbnail(ctx, thumb); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errors.New("thumbnail cannot be deleted")
		}
		return err
	}
	return nil
}

func deleteThumbStyle(ctx context.Context, dbc *db.DatabaseConnection, actor thumbs.Actor, key, projectID string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("style key is required")
	}
	if builtinThumbStyle(key) {
		return errors.New("built-in preset")
	}
	ready, err := templateDB(dbc)
	if err != nil {
		return err
	}
	owner := actor.UserID
	if strings.TrimSpace(projectID) != "" {
		project, err := parseUUID(projectID)
		if err != nil {
			return fmt.Errorf("invalid project_id")
		}
		owner, err = stitch.NewStore(ready).ResolveOwner(ctx, actor.UserID, project)
		if err != nil {
			return err
		}
	}
	if !owner.Valid {
		return errors.New("authenticated actor required")
	}
	n, err := ready.Queries(ctx).DeleteThumbStyle(ctx, &db.DeleteThumbStyleParams{OwnerID: owner, Key: key})
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("thumb style not found")
	}
	return nil
}

func builtinThumbStyle(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "default", "kino", "kino.jer", "lemonparty":
		return true
	default:
		return false
	}
}

func decorateSuggestedFrames(body map[string]any, req *subjectRequestArg) map[string]any {
	if body == nil {
		body = map[string]any{}
	}
	rows, _ := body["suggestions"].([]thumbs.Suggestion)
	cands := make([]thumbtmpl.FrameCandidate, 0, len(rows))
	for _, row := range rows {
		cands = append(cands, thumbtmpl.FrameCandidate{
			VideoID: row.VideoID, T: row.SourceTime, SourceW: row.Width, SourceH: row.Height,
			Intensity: row.Score, Score: row.Score,
		})
	}
	if len(rows) > 0 {
		body["candidates"] = cands
		if emotionsEmpty(cands) {
			appendTemplateWarning(body, thumbtmpl.Warning{Code: thumbtmpl.WarnEmotionMissing, Detail: "every candidate emotion is empty"})
		}
	}
	if req != nil {
		picked, warns := thumbs.PickCandidates(cands, thumbtmpl.SubjectRequest{
			Kind: req.Kind, Speaker: req.Speaker, PersonID: req.PersonID, Emotion: req.Emotion,
		}, 0)
		if picked == nil {
			picked = []thumbtmpl.FrameCandidate{}
		}
		body["picked"] = picked
		for _, warning := range warns {
			appendTemplateWarning(body, warning)
		}
	}
	return body
}

func emotionsEmpty(cands []thumbtmpl.FrameCandidate) bool {
	if len(cands) == 0 {
		return false
	}
	for _, cand := range cands {
		if strings.TrimSpace(cand.Emotion) != "" {
			return false
		}
	}
	return true
}

func appendTemplateWarning(body map[string]any, warning thumbtmpl.Warning) {
	existing, _ := body["warnings"].([]thumbtmpl.Warning)
	for _, item := range existing {
		if item.Code == warning.Code {
			return
		}
	}
	body["warnings"] = append(existing, warning)
}

func templateDB(dbc *db.DatabaseConnection) (*db.DatabaseConnection, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errTemplatesUnavailable
	}
	return dbc, nil
}

func rejectTemplateKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("template key is required")
	}
	if strings.EqualFold(key, thumbtmpl.AutoTemplate) {
		return errors.New("template key auto is reserved")
	}
	if !templateKeyPattern.MatchString(key) {
		return fmt.Errorf("template key %q is invalid", key)
	}
	return nil
}

func specBytes(v any) (json.RawMessage, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		return bytes.TrimSpace(t), nil
	case []byte:
		return bytes.TrimSpace(t), nil
	case string:
		return bytes.TrimSpace([]byte(t)), nil
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return nil, err
		}
		return bytes.TrimSpace(raw), nil
	}
}

func templateFromSpec(spec json.RawMessage, key, name, description string, tags []string, tagsSet bool) (thumbtmpl.Template, error) {
	if len(bytes.TrimSpace(spec)) == 0 {
		return thumbtmpl.Template{}, errors.New("spec is required")
	}
	tmpl, err := decodeTemplate(spec)
	if err != nil {
		return thumbtmpl.Template{}, err
	}
	if strings.TrimSpace(key) != "" {
		tmpl.Key = strings.TrimSpace(key)
	}
	if strings.TrimSpace(name) != "" {
		tmpl.Name = strings.TrimSpace(name)
	}
	if strings.TrimSpace(description) != "" {
		tmpl.Description = description
	}
	if tagsSet {
		tmpl.Tags = tags
	}
	if err = rejectTemplateKey(tmpl.Key); err != nil {
		return thumbtmpl.Template{}, err
	}
	return remarshalTemplate(tmpl)
}

func remarshalTemplate(tmpl thumbtmpl.Template) (thumbtmpl.Template, error) {
	raw, err := json.Marshal(tmpl)
	if err != nil {
		return thumbtmpl.Template{}, err
	}
	return thumbtmpl.ParseTemplate(raw)
}

func decodeTemplate(spec json.RawMessage) (thumbtmpl.Template, error) {
	var tmpl thumbtmpl.Template
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tmpl); err != nil {
		return thumbtmpl.Template{}, err
	}
	return tmpl, nil
}

func decodeTheme(spec json.RawMessage) (thumbtmpl.Theme, error) {
	if len(bytes.TrimSpace(spec)) == 0 {
		return thumbtmpl.Theme{}, errors.New("spec is required")
	}
	var theme thumbtmpl.Theme
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&theme); err != nil {
		return thumbtmpl.Theme{}, err
	}
	return theme, nil
}

func templateRowJSON(row *db.ThumbnailTemplate) map[string]any {
	if row == nil {
		return map[string]any{}
	}
	spec := json.RawMessage(nil)
	if len(row.Spec) > 0 {
		spec = append(json.RawMessage(nil), row.Spec...)
	}
	return map[string]any{
		"key": row.Key, "name": row.Name, "description": row.Description,
		"tags": tagsOrEmpty(row.Tags), "version": row.Version, "preview_path": row.PreviewPath, "spec": spec,
	}
}

func themeRowJSON(row *db.ShowTheme) map[string]any {
	if row == nil {
		return map[string]any{}
	}
	return map[string]any{
		"key": row.Key, "name": row.Name,
		"show_creator_id": uuidString(row.ShowCreatorID), "channel_id": uuidString(row.ChannelID),
		"spec": json.RawMessage(append([]byte(nil), row.Body...)),
	}
}

func tagsOrEmpty(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}
