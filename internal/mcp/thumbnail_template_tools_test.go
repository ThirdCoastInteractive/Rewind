package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbs"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
	"thirdcoast.systems/rewind/internal/thumbvariety"
)

func TestThumbnailTemplateDescribeNilDB(t *testing.T) {
	body := describeThumbnailTemplates(context.Background(), nil)
	if body["enums"] == nil {
		t.Fatal("enums missing")
	}
	if _, ok := body["templates"].([]any); !ok {
		t.Fatalf("templates %#v", body["templates"])
	}
	if _, ok := body["themes"].([]any); !ok {
		t.Fatalf("themes %#v", body["themes"])
	}
	if body["error"] == "" || body["error"] == nil {
		t.Fatalf("error %#v", body["error"])
	}
	text, isErr, err := callThumbnailTool(t, []string{"mcp:read"}, "describe_thumbnail_templates", map[string]any{})
	if err != nil || isErr {
		t.Fatalf("describe tool err=%v isErr=%v text=%s", err, isErr, text)
	}
	if !strings.Contains(text, "emotion_unavailable") && !strings.Contains(text, "aspect") {
		t.Fatalf("describe text %s", text)
	}
	if !strings.Contains(text, "thumbnail templates are unavailable") {
		t.Fatalf("describe text %s", text)
	}
}

func TestThumbnailTemplateEmptyAliasRequiresFrames(t *testing.T) {
	_, isErr, err := callThumbnailTool(t, []string{"mcp:write"}, "make_thumbnail", map[string]any{
		"project_id": "11111111-1111-1111-1111-111111111111",
		"dry_run":    true,
	})
	msg := errText(err, isErr)
	if !strings.Contains(msg, "frames must contain between one and three source frames") {
		t.Fatalf("empty template err=%v isErr=%v", err, isErr)
	}
}

func TestThumbnailTemplateHookRequired(t *testing.T) {
	var project pgtype.UUID
	if err := project.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	_, _, err := makeThumbnailFromTemplate(context.Background(), nil, nil, thumbs.Actor{}, project, &legacyThumbnailAliasArgs{Template: "giant_face"})
	if err == nil || err.Error() != "hook is required" {
		t.Fatalf("hook %v", err)
	}
}

func TestThumbnailTemplateDryRunWritesNothing(t *testing.T) {
	deps := templateDeps{
		getTemplate: func(context.Context, string) (*db.ThumbnailTemplate, error) {
			return templateRecord(subjectTemplate("subject_only"), nil), nil
		},
		loadFrames: func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error) {
			img := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 640, 360)
			return loadedTemplateFrames{Images: []image.Image{img}, Native: []image.Point{img.Bounds().Size()}}, nil
		},
		save: func(context.Context, thumbs.Actor, pgtype.UUID, string, []byte, int, int, string, bool) (thumbs.Thumbnail, error) {
			t.Fatal("dry_run saved a draft")
			return thumbs.Thumbnail{}, nil
		},
		usage: func(context.Context, pgtype.UUID, string, pgtype.UUID, pgtype.UUID, string) error {
			t.Fatal("dry_run wrote usage")
			return nil
		},
	}
	out, err := deps.runTemplateThumbnail(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Template: "subject_only", Hook: "HELLO", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out["dry_run"] != true || out["png_url"] != "" || out["thumbnail_path"] != "" {
		t.Fatalf("dry result %#v", out)
	}
	if _, ok := out["thumbnail_id"]; ok {
		t.Fatalf("dry_run returned thumbnail_id %#v", out["thumbnail_id"])
	}
	if out["template"] != "subject_only" || out["aspect"] != "16:9" || out["width"] == 0 || out["bytes"] == 0 {
		t.Fatalf("report %#v", out)
	}
}

func TestThumbnailTemplateAutoUsesPick(t *testing.T) {
	rows := []*db.ThumbnailTemplate{
		templateRecord(subjectTemplate("vs_split"), []string{"vs"}),
		templateRecord(subjectTemplate("reaction_face"), []string{"reaction"}),
	}
	cands := []thumbvariety.Candidate{{Key: "vs_split", Tags: []string{"vs"}}, {Key: "reaction_face", Tags: []string{"reaction"}}}
	want, err := thumbvariety.Pick(nil, 1, nil, 0, cands)
	if err != nil {
		t.Fatal(err)
	}
	deps := templateDeps{
		listTemplates: func(context.Context) ([]*db.ThumbnailTemplate, error) { return rows, nil },
		loadFrames: func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error) {
			img := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 320, 180)
			return loadedTemplateFrames{Images: []image.Image{img}, Native: []image.Point{img.Bounds().Size()}}, nil
		},
		save: func(context.Context, thumbs.Actor, pgtype.UUID, string, []byte, int, int, string, bool) (thumbs.Thumbnail, error) {
			t.Fatal("auto dry_run saved")
			return thumbs.Thumbnail{}, nil
		},
	}
	out, err := deps.runTemplateThumbnail(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Template: "auto", Hook: "HELLO", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out["template"] != want {
		t.Fatalf("template %v want %s", out["template"], want)
	}
	var channel pgtype.UUID
	if err = channel.Scan("33333333-3333-3333-3333-333333333333"); err != nil {
		t.Fatal(err)
	}
	rotated, err := thumbvariety.Pick(nil, 1, []string{"reaction_face"}, 0, cands)
	if err != nil {
		t.Fatal(err)
	}
	deps.recent = func(context.Context, pgtype.UUID) ([]string, error) {
		return []string{"reaction_face"}, nil
	}
	deps.loadFrames = func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error) {
		img := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 320, 180)
		return loadedTemplateFrames{Images: []image.Image{img}, Native: []image.Point{img.Bounds().Size()}, Channel: channel}, nil
	}
	out, err = deps.runTemplateThumbnail(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Template: "auto", Hook: "HELLO", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out["template"] != rotated || out["template"] == "reaction_face" {
		t.Fatalf("rotated template %v want %s", out["template"], rotated)
	}
}

func TestThumbnailTemplateUnknownFont(t *testing.T) {
	deps := templateDeps{
		locked: func(context.Context, pgtype.UUID) (*bool, error) {
			open := false
			return &open, nil
		},
		getTemplate: func(context.Context, string) (*db.ThumbnailTemplate, error) {
			return templateRecord(missingFontTemplate(), nil), nil
		},
		loadFrames: func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error) {
			img := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 320, 180)
			return loadedTemplateFrames{Images: []image.Image{img}}, nil
		},
		save: func(context.Context, thumbs.Actor, pgtype.UUID, string, []byte, int, int, string, bool) (thumbs.Thumbnail, error) {
			t.Fatal("unknown font saved")
			return thumbs.Thumbnail{}, nil
		},
	}
	_, err := deps.runTemplateThumbnail(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Template: "missing_font", Hook: "HELLO",
	})
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("font err %v", err)
	}
}

func TestThumbnailTemplateProtectedProjectWritesNothing(t *testing.T) {
	deps := templateDeps{
		locked: func(context.Context, pgtype.UUID) (*bool, error) {
			locked := true
			return &locked, nil
		},
		loadFrames: func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error) {
			t.Fatal("locked project loaded frames")
			return loadedTemplateFrames{}, nil
		},
		save: func(context.Context, thumbs.Actor, pgtype.UUID, string, []byte, int, int, string, bool) (thumbs.Thumbnail, error) {
			t.Fatal("locked project saved")
			return thumbs.Thumbnail{}, nil
		},
	}
	_, err := deps.runTemplateThumbnail(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Template: "subject_only", Hook: "HELLO",
	})
	if err == nil || err.Error() != "project thumbnail is locked" {
		t.Fatalf("locked %v", err)
	}
	deps.locked = func(context.Context, pgtype.UUID) (*bool, error) {
		return nil, errors.New("lock query failed")
	}
	_, err = deps.runTemplateThumbnail(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Template: "subject_only", Hook: "HELLO",
	})
	if err == nil || err.Error() != "lock query failed" {
		t.Fatalf("query %v", err)
	}
}

func TestThumbnailTemplateVariants(t *testing.T) {
	rows := []*db.ThumbnailTemplate{
		templateRecord(subjectTemplate("vs_split"), []string{"vs"}),
		templateRecord(subjectTemplate("reaction_face"), []string{"reaction"}),
	}
	cands := []thumbvariety.Candidate{{Key: "vs_split", Tags: []string{"vs"}}, {Key: "reaction_face", Tags: []string{"reaction"}}}
	first, err := thumbvariety.Pick(nil, 1, nil, 0, cands)
	if err != nil {
		t.Fatal(err)
	}
	deps := templateDeps{
		listTemplates: func(context.Context) ([]*db.ThumbnailTemplate, error) { return rows, nil },
		loadFrames: func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error) {
			img := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 320, 180)
			return loadedTemplateFrames{Images: []image.Image{img}, Native: []image.Point{img.Bounds().Size()}}, nil
		},
		save: func(context.Context, thumbs.Actor, pgtype.UUID, string, []byte, int, int, string, bool) (thumbs.Thumbnail, error) {
			t.Fatal("variant dry_run saved")
			return thumbs.Thumbnail{}, nil
		},
	}
	out, err := deps.runThumbnailVariants(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Hook: "HELLO", DryRun: true,
	}, 2)
	if err != nil {
		t.Fatal(err)
	}
	variants, _ := out["variants"].([]map[string]any)
	if len(variants) != 2 || variants[0]["template"] == variants[1]["template"] {
		t.Fatalf("variants %#v", out["variants"])
	}
	if variants[0]["template"] != first || variants[0]["dry_run"] != true || variants[0]["png_url"] != "" {
		t.Fatalf("first variant %#v want %s", variants[0], first)
	}
	one, err := pickTemplateKeys(4, nil, 1, nil, []thumbvariety.Candidate{{Key: "only", Tags: []string{"face"}}})
	if err != nil || len(one) != 1 || one[0] != "only" {
		t.Fatalf("short pool %#v %v", one, err)
	}
	if _, err = pickTemplateKeys(4, nil, 1, nil, nil); err == nil || !strings.Contains(err.Error(), "no template to pick") {
		t.Fatalf("empty pool %v", err)
	}
	if clampVariantCount(0) != 4 || clampVariantCount(9) != 8 || clampVariantCount(3) != 3 {
		t.Fatalf("clamp %d %d %d", clampVariantCount(0), clampVariantCount(9), clampVariantCount(3))
	}
}

func TestTemplatesForPeopleSkipsExtraSubjects(t *testing.T) {
	one := subjectTemplate("one")
	two := subjectTemplate("two")
	variant := two.Variants[thumbtmpl.Aspect16x9]
	layer := variant.Layers[0]
	layer.Slot = thumbtmpl.SlotSubject2
	variant.Layers = append(variant.Layers, layer)
	two.Variants[thumbtmpl.Aspect16x9] = variant
	got := templatesForPeople(
		[]thumbvariety.Candidate{{Key: "one"}, {Key: "two"}},
		map[string]thumbtmpl.Template{"one": one, "two": two},
		thumbtmpl.Aspect16x9,
		1,
	)
	if len(got) != 1 || got[0].Key != "one" {
		t.Fatalf("people=1 %#v", got)
	}
	both := templatesForPeople(
		[]thumbvariety.Candidate{{Key: "one"}, {Key: "two"}},
		map[string]thumbtmpl.Template{"one": one, "two": two},
		thumbtmpl.Aspect16x9,
		2,
	)
	if len(both) != 2 {
		t.Fatalf("people=2 %#v", both)
	}
}

func TestThumbnailTemplateSelectsSavedDraft(t *testing.T) {
	t.Setenv("SESSION_SECRET", "template-render-test-secret")
	var selected bool
	var id pgtype.UUID
	if err := id.Scan("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	deps := templateDeps{
		locked: func(context.Context, pgtype.UUID) (*bool, error) {
			open := false
			return &open, nil
		},
		getTemplate: func(context.Context, string) (*db.ThumbnailTemplate, error) {
			return templateRecord(subjectTemplate("subject_only"), nil), nil
		},
		loadFrames: func(context.Context, pgtype.UUID, []thumbFrame) (loadedTemplateFrames, error) {
			img := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 320, 180)
			return loadedTemplateFrames{Images: []image.Image{img}, Native: []image.Point{img.Bounds().Size()}}, nil
		},
		save: func(_ context.Context, _ thumbs.Actor, _ pgtype.UUID, name string, raw []byte, _, _ int, _ string, selectIt bool) (thumbs.Thumbnail, error) {
			selected = selectIt
			if name != "subject_only" || len(raw) == 0 {
				t.Fatalf("save name=%s bytes=%d", name, len(raw))
			}
			return thumbs.Thumbnail{ID: id, AssetID: id}, nil
		},
	}
	out, err := deps.runTemplateThumbnail(context.Background(), templateRenderIn{
		Project: testTemplateProject(), Template: "subject_only", Hook: "HELLO", Select: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !selected || out["dry_run"] != false || out["thumbnail_id"] == "" || out["png_url"] == "" || out["thumbnail_path"] != out["png_url"] {
		t.Fatalf("saved %#v selected=%v", out, selected)
	}
}

func TestThumbnailTemplatePixelFraction(t *testing.T) {
	spec := poster.Spec{
		Size: []int{1280, 720},
		Layers: []poster.Layer{{
			Type: "bar", Box: []float64{0.5, 0, 10, 10}, Color: "#111111",
		}},
	}
	tmpl, err := templateFromPosterSpec(spec, "from_bar", "From Bar")
	if err != nil {
		t.Fatal(err)
	}
	layer := tmpl.Variants["16:9"].Layers[0]
	if layer.X != 0.5/1280 {
		t.Fatalf("x=%v want %v", layer.X, 0.5/1280)
	}
	if layer.Y != 0 || layer.W != 10.0/1280 || layer.H != 10.0/720 {
		t.Fatalf("box x=%v y=%v w=%v h=%v", layer.X, layer.Y, layer.W, layer.H)
	}
	if layer.Anchor != thumbtmpl.AnchorTopLeft {
		t.Fatalf("anchor %s", layer.Anchor)
	}
}

func TestThumbnailTemplateBuiltinStyle(t *testing.T) {
	for _, key := range []string{"default", "kino", "kino.jer", "lemonparty"} {
		err := deleteThumbStyle(context.Background(), nil, thumbs.Actor{}, key, "")
		if err == nil || err.Error() != "built-in preset" {
			t.Fatalf("%s %v", key, err)
		}
	}
	if err := deleteThumbStyle(context.Background(), nil, thumbs.Actor{}, "  ", ""); err == nil || err.Error() != "style key is required" {
		t.Fatalf("empty %v", err)
	}
}

func TestThumbnailTemplateSuggestDecoration(t *testing.T) {
	empty := decorateSuggestedFrames(map[string]any{"suggestions": []thumbs.Suggestion{}, "partial": true}, nil)
	if _, ok := empty["warnings"]; ok {
		t.Fatalf("empty suggestions gained a warning %#v", empty["warnings"])
	}
	body := decorateSuggestedFrames(map[string]any{
		"suggestions": []thumbs.Suggestion{{VideoID: "v", SourceTime: 1.5, Score: 0.4, Width: 320, Height: 180}},
		"partial":     false,
	}, &subjectRequestArg{Kind: "any"})
	cands, ok := body["candidates"].([]thumbtmpl.FrameCandidate)
	if !ok || len(cands) != 1 || cands[0].Emotion != "" || cands[0].EyesOpen != nil || cands[0].Intensity != 0.4 {
		t.Fatalf("candidates %#v", body["candidates"])
	}
	warns, _ := body["warnings"].([]thumbtmpl.Warning)
	if len(warns) != 1 || warns[0].Code != "emotion_unavailable" {
		t.Fatalf("warnings %#v", body["warnings"])
	}
	picked, ok := body["picked"].([]thumbtmpl.FrameCandidate)
	if !ok || len(picked) != 1 {
		t.Fatalf("picked %#v", body["picked"])
	}
	if _, ok := body["suggestions"].([]thumbs.Suggestion); !ok {
		t.Fatal("suggestions type changed")
	}
}

func templateRecord(tmpl thumbtmpl.Template, tags []string) *db.ThumbnailTemplate {
	raw, err := json.Marshal(tmpl)
	if err != nil {
		panic(err)
	}
	return &db.ThumbnailTemplate{Key: tmpl.Key, Name: tmpl.Name, Description: tmpl.Description, Tags: tags, Spec: raw}
}

func subjectTemplate(key string) thumbtmpl.Template {
	return thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         key,
		Name:        key,
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#111111"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerSubject, Anchor: thumbtmpl.AnchorCenter,
					X: 0.5, Y: 0.5, W: 0.8, H: 0.8, Slot: thumbtmpl.SlotSubject1,
				}},
			},
		},
	}
}

func missingFontTemplate() thumbtmpl.Template {
	return thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "missing_font",
		Name:        "Missing Font",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#111111"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerText, Anchor: thumbtmpl.AnchorCenter,
					X: 0.5, Y: 0.5, W: 0.8, H: 0.3, Slot: thumbtmpl.SlotHook,
					Text: "{hook}", Font: "Definitely Missing", Size: 0.12, Fill: "#FFFFFF",
				}},
			},
		},
	}
}

func testTemplateProject() pgtype.UUID {
	var id pgtype.UUID
	_ = id.Scan("11111111-1111-1111-1111-111111111111")
	return id
}

func callThumbnailTool(t *testing.T, scopes []string, name string, args map[string]any) (string, bool, error) {
	t.Helper()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerThumbnailTools(srv, nil, "")
	var id pgtype.UUID
	if err := id.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	token := &db.APIToken{ID: id, UserID: id, Name: "template test", Scopes: scopes}
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			return next(withToken(ctx, token), method, req)
		}
	})
	ctx := context.Background()
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	text := ""
	if res != nil && len(res.Content) > 0 {
		if content, ok := res.Content[0].(*mcpsdk.TextContent); ok {
			text = content.Text
		}
	}
	if res != nil && res.IsError {
		if text == "" {
			text = "tool error"
		}
		return text, true, errors.New(text)
	}
	return text, false, nil
}

func errText(err error, isErr bool) string {
	if err != nil {
		return err.Error()
	}
	if isErr {
		return "tool error"
	}
	return ""
}
