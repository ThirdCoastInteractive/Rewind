//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCaptionPresetLifecycleAndUse(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	show := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, user, user.String(), user.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,$2)`, show, "caption-preset-show-"+show.String()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		channelID := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,creator_id) VALUES($1,'caption-preset-test',$2,$3)`, channelID, channelID.String(), show); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user)
		_, _ = pool.Exec(context.Background(), `DELETE FROM creators WHERE id=$1`, show)
	})
	ctx = withToken(ctx, &db.APIToken{UserID: user, Scopes: []string{"mcp:read", "mcp:write"}})
	decode := func(res *mcpsdk.CallToolResult, _ any, err error) map[string]any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if res == nil || len(res.Content) == 0 {
			t.Fatalf("empty result: %#v", res)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(res.Content[0].(*mcpsdk.TextContent).Text), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	style := stitch.CaptionStyle{Font: "Anton", FontSize: 100, Color: "#ffffff", OutlineColor: "#000000", OutlineWidth: 12, MaxLines: 1, MaxCharsPerLine: 18, ChunkWords: 2, WordHighlight: true, HighlightMode: "color", HighlightColor: "#FFE600", X: 540, Y: 960, SafeArea: true}
	dry := decode(saveCaptionPreset(dbc)(ctx, nil, &captionPresetArgs{Name: "Kino Shorts", ShowCreatorID: show.String(), Style: style, DryRun: true}))
	if dry["dry_run"] != true {
		t.Fatalf("dryrun=%v", dry)
	}
	invalidShow := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,$2)`, invalidShow, "caption-preset-not-a-show-"+invalidShow.String()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := saveCaptionPreset(dbc)(ctx, nil, &captionPresetArgs{Name: "Not a show", ShowCreatorID: invalidShow.String(), Style: style, DryRun: true}); err == nil {
		t.Fatal("accepted a creator that is not a show candidate")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM creators WHERE id=$1`, invalidShow); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM caption_presets WHERE created_by=$1`, user).Scan(&count); err != nil || count != 0 {
		t.Fatalf("dryrun wrote rows: %d %v", count, err)
	}
	saved := decode(saveCaptionPreset(dbc)(ctx, nil, &captionPresetArgs{Name: "Kino Shorts", ShowCreatorID: show.String(), Style: style}))
	id, ok := saved["id"].(string)
	if !ok || id == "" {
		t.Fatalf("save=%v", saved)
	}
	updatedStyle := style
	updatedStyle.FontSize = 104
	updated := decode(saveCaptionPreset(dbc)(ctx, nil, &captionPresetArgs{ID: id, Name: "kino shorts", ShowCreatorID: show.String(), ExpectedUpdatedAt: saved["updated_at"].(string), Style: updatedStyle}))
	if updated["id"] != id {
		t.Fatalf("case-insensitive upsert created another preset: first=%v updated=%v", id, updated)
	}
	if _, _, err := saveCaptionPreset(dbc)(ctx, nil, &captionPresetArgs{ID: id, Name: "kino shorts", ShowCreatorID: show.String(), ExpectedUpdatedAt: saved["updated_at"].(string), Style: style}); err == nil {
		t.Fatal("stale preset update succeeded")
	}
	listed := decode(listCaptionPresets(dbc)(ctx, nil, &captionPresetListArgs{ShowCreatorID: show.String()}))
	presets := listed["presets"].([]any)
	if len(presets) != 1 {
		t.Fatalf("presets=%v", presets)
	}
	resolved, err := stitch.ResolveCaptionPreset(ctx, dbc, user, "  kino-shorts  ", show.String())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resolved, updatedStyle) {
		t.Fatalf("preset fields did not round-trip: got=%+v want=%+v", resolved, updatedStyle)
	}
	d := stitch.Document{Version: stitch.CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []stitch.Segment{{ID: "title", Type: "title", DurationUS: 3_000_000}}, Captions: []stitch.Caption{{ID: "c", SegmentID: "title", Text: "hello there friend", StartUS: 0, EndUS: 3_000_000, Alignment: "valid", Words: []stitch.Word{{Text: "hello", StartUS: 0, EndUS: 1_000_000}, {Text: "there", StartUS: 1_000_000, EndUS: 2_000_000}, {Text: "friend", StartUS: 2_000_000, EndUS: 3_000_000}}}}}
	formatted, err := stitch.StyleTeaserCaptions(d, stitch.TeaserCaptionOptions{Style: "basic", PresetStyle: &resolved})
	if err != nil {
		t.Fatal(err)
	}
	if len(formatted.Captions) != 2 {
		t.Fatalf("saved chunk_words not applied: got %d captions", len(formatted.Captions))
	}
	if c := formatted.Captions[0]; c.Style.Font != "Anton" || c.Style.FontSize != 104 || c.Style.ChunkWords != 2 || !c.Style.WordHighlight || c.Style.HighlightColor != "#FFE600" {
		t.Fatalf("preset not applied: %+v", c.Style)
	}
	projectID := uuid.New()
	docJSON, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,document,editor_enabled) VALUES($1,$2,'caption preset fixture',$3,true)`, projectID, user, docJSON); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM stitch_projects WHERE id=$1`, projectID) })
	project := pgtype.UUID{Bytes: projectID, Valid: true}
	t.Setenv("SESSION_SECRET", "caption-preview-fixture-secret-at-least-32-bytes")
	var jobsBefore int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobsBefore); err != nil {
		t.Fatal(err)
	}
	var editsBefore int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_edits WHERE project_id=$1`, project).Scan(&editsBefore); err != nil {
		t.Fatal(err)
	}
	frameTime := int64(500_000)
	frameRevision := int64(0)
	previewRes, previewExtra, previewErr := previewCaptionFrameMCP(dbc)(ctx, nil, &captionFramePreviewArgs{ProjectID: projectID.String(), Revision: &frameRevision, TimeUS: &frameTime})
	previewResult := decodeResultForPresetTest(t, previewRes, previewExtra, previewErr)
	assetURL, _ := url.Parse(previewResult["asset_url"].(string))
	if assetURL.Path == "" || !ValidStitchFrameSignature(strings.TrimSuffix(strings.TrimPrefix(assetURL.Path, "/api/stitch/"), "/stream"), assetURL.Query().Get("exp"), assetURL.Query().Get("sig"), time.Now()) {
		t.Fatalf("invalid signed caption preview URL: %v", previewResult["asset_url"])
	}
	var jobsAfter int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobsAfter); err != nil || jobsAfter != jobsBefore {
		t.Fatalf("caption preview created a render job: before=%d after=%d err=%v", jobsBefore, jobsAfter, err)
	}
	var editsAfter int
	var revisionAfter int64
	if err := pool.QueryRow(ctx, `SELECT count(*), (SELECT revision FROM stitch_projects WHERE id=$1) FROM stitch_edits WHERE project_id=$1`, project).Scan(&editsAfter, &revisionAfter); err != nil {
		t.Fatal(err)
	}
	if editsAfter != editsBefore || revisionAfter != 0 {
		t.Fatalf("caption frame preview changed project history: edits=%d (before %d), revision=%d", editsAfter, editsBefore, revisionAfter)
	}
	stylePreview, err := stitch.NewStore(dbc).DryRun(ctx, user, project, 0, []stitch.Operation{{Type: "teaser_caption", TeaserCaption: &stitch.TeaserCaptionOptions{Style: "  preset:Kino-Shorts ", ShowCreatorID: show.String()}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(stylePreview.Document.Captions) != 2 || stylePreview.Document.Captions[0].Style.Font != "Anton" || stylePreview.Document.Captions[0].Style.FontSize != 104 {
		t.Fatalf("stitch_apply preset expansion=%+v", stylePreview.Document.Captions)
	}
	preview := decode(deleteCaptionPreset(dbc)(ctx, nil, &captionPresetArgs{ID: id, ExpectedUpdatedAt: updated["updated_at"].(string), DryRun: true}))
	if preview["deleted"] != false {
		t.Fatalf("delete preview=%v", preview)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM caption_presets WHERE id=$1`, id).Scan(&count); err != nil || count != 1 {
		t.Fatalf("delete dryrun changed rows: %d %v", count, err)
	}
	decode(deleteCaptionPreset(dbc)(ctx, nil, &captionPresetArgs{ID: id, ExpectedUpdatedAt: updated["updated_at"].(string)}))
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM caption_presets WHERE id=$1`, id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("delete count=%d err=%v", count, err)
	}
}

func decodeResultForPresetTest(t *testing.T, res *mcpsdk.CallToolResult, _ any, err error) map[string]any {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("empty tool result: %#v", res)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].(*mcpsdk.TextContent).Text), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
