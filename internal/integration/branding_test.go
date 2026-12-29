//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestBrandingPlacement(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, ctx := creatorTestDB(t)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dir := t.TempDir()
	t.Setenv("DOWNLOADS_DIR", dir)
	t.Setenv("EXPORTS_DIR", dir)
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	owner := insertCreatorTestUser(t, dbc)
	_, e := dbc.Exec(ctx, "UPDATE users SET enabled=true WHERE id=$1", owner)
	check(e)
	_, channels := creatorFixture(t, dbc, "branding", 1)
	video := func(duration int64) pgtype.UUID {
		return insertCreatorTestVideo(t, dbc, owner, channels[0], "Fixture", duration, 1000)
	}
	source, old, render := video(1100), video(21), video(20)
	movie := filepath.Join(dir, "card.mp4")
	art := []string{"-f", "lavfi", "-i", "color=c=0x151533:s=640x360:r=30"}
	browser := os.Getenv("REWIND_BRANDING_BROWSER") == "1"
	if browser {
		if os.Getenv("BRANDING_SCREENSHOTS") == "" {
			t.Setenv("BRANDING_SCREENSHOTS", dir)
		}
		png := filepath.Join(dir, "art.png")
		if out, e := exec.Command("node", "../../tests/e2e/branding.mjs", "art", png).CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
		art = []string{"-loop", "1", "-framerate", "30", "-i", png}
	}
	// A test tone makes a second copy detectable without using any production media.
	args := append([]string{"-v", "error"}, art...)
	args = append(args, "-f", "lavfi", "-i", "sine=frequency=420:duration=20", "-t", "20", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-c:a", "aac", movie)
	if out, e := exec.Command("ffmpeg", args...).CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	_, e = dbc.Exec(ctx, "UPDATE videos SET video_path=$1 WHERE id=$2", movie, render)
	check(e)
	actor := stitch.Actor{Kind: "user", ID: owner.String()}
	s := creative.Service{DB: dbc, UserID: owner, TenantID: db.OSSTenant(), Actor: actor}
	type data = map[string]any
	items := []creative.Item{
		{ID: "render", Kind: "media", Status: "approved", Name: "Sign-off master", Data: data{"video_id": render.String(), "mime": "video/mp4", "audio_included": true}},
		{ID: "card", Kind: "end_card", Status: "approved", Name: "UTL-02 · If you can hear this / Sign-off", Refs: []string{"render", "id-02"}, Data: data{
			"title": "Up Too Late", "render_id": "render", "music_id": "id-02", "brand": "Up Too Late", "source_show": "Hate Watch", "duration_us": 20e6, "cue_code": "UTL-02", "motion": "glitch", "heading": []float64{.05, .02, .9, .22}, "video": []float64{.055, .36, .51, .51}, "subscribe": []float64{.68, .42, .20, .355}}},
	}
	for _, c := range []struct {
		id, code, role, title string
		seconds               int
	}{
		{"id-01", "01", "Intro", "If you can hear this / Cold open", 5}, {"id-02", "02", "End card", "If you can hear this / Sign-off", 20}, {"id-04", "04", "End card", "Up Too Late / Hook first", 20}, {"id-03", "03", "Station ID", "If you can hear this / First hook", 7}, {"id-05", "05", "Bumper", "You’re up too late", 3}, {"id-14", "14", "Bed", "After hours / Instrumental", 8},
	} {
		raw, e := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=420:duration=%d", c.seconds), "-af", "tremolo=f=1.2:d=0.96", "-f", "wav", "pipe:1").Output()
		check(e)
		key, e := s.SaveBlob(ctx, raw, "audio/wav")
		check(e)
		items = append(items, creative.Item{ID: c.id, Name: "UTL-" + c.code + " · " + c.title, Kind: "bumper", Status: "draft", Data: data{"role": c.role, "family": "Up Too Late", "show": "Up Too Late", "favorite": c.id == "id-02", "vocals": "Yes", "duration_us": int64(c.seconds) * 1e6, "mime": "audio/wav", "blob": key}})
	}
	p, e := s.Apply(ctx, "", creative.Change{Name: "Up Too Late · Station IDs and bumpers", OperationKey: "fixture", Put: items})
	check(e)
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	const boundary int64 = 28510 * 1000000 / 30
	doc := stitch.Document{Version: 1, Title: "Hate Watch", FPS: 30, Width: 1920, Height: 1080,
		Segments: []stitch.Segment{{ID: "content", Type: "video", VideoID: source.String(), DurationUS: boundary, Text: "Hate Watch"}, {ID: "previous", Type: "video", VideoID: old.String(), StartUS: boundary, DurationUS: 21e6, Text: "End card", Branding: &stitch.BrandingRef{Role: "end_card"}}},
		Captions: []stitch.Caption{{ID: "subtitle", SegmentID: "content", Text: "Opening", StartUS: 2e6, EndUS: 3e6}},
		Settings: stitch.Settings{Quality: "high", Format: "mp4"},
	}
	store := stitch.NewStore(dbc)
	before, e := store.CreateProduction(ctx, owner, project, actor, doc, nil, dir)
	check(e)
	sm := auth.NewSessionManager("branding-fixture")
	login := httptest.NewRecorder()
	check(sm.SaveSession(login, httptest.NewRequest("GET", "/", nil), owner.String(), "editor", auth.AccessUser))
	web := echo.New()
	content.RegisterCreative(web.Group(""), web.Group("/api"), sm, dbc)
	web.Static("/static", "../../static")
	web.GET("/stitch/:id", func(c echo.Context) error {
		timeline, e := stitch.ProjectTimeline(before.Document, nil)
		if e != nil {
			return e
		}
		return templates.StitchWorkspacePage(project.String(), "editor", false, before.Revision, 1920, 1080, stitch.CaptionStyle{}, "", nil, nil, timeline, "", "", before, nil, "", "", "", nil, "operation").Render(ctx, c.Response())
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, cookie := range login.Result().Cookies() {
			r.AddCookie(cookie)
		}
		web.ServeHTTP(w, r)
	})
	if browser {
		// Seekable media covering every timeline frame for Stitch playback
		// and the real canonical transition proxy. Keep all files in t.TempDir.
		for vid, seconds := range map[pgtype.UUID]int{source: 951, old: 21} {
			folder := filepath.Join(dir, vid.String())
			check(os.MkdirAll(folder, 0700))
			file := filepath.Join(folder, vid.String()+".video.mp4")
			if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=0x233849:s=160x90:r=30", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono", "-t", fmt.Sprint(seconds), "-c:v", "libx264", "-preset", "ultrafast", "-g", "60", "-c:a", "aac", "-movflags", "+faststart", file).CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			_, err := dbc.Exec(ctx, "UPDATE videos SET video_path=$1 WHERE id=$2", file, vid)
			check(err)
			web.GET("/api/videos/"+vid.String()+"/stream", func(c echo.Context) error { return c.File(file) })
		}
		stitch_api.RegisterEditor(web.Group("/api"), sm, dbc)
		server := httptest.NewServer(handler)
		defer server.Close()
		if out, e := exec.Command("node", "../../tests/e2e/branding.mjs", server.URL, project.String()).CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
		undo, err := store.Undo(ctx, owner, project, before.Revision+1, "browser-undo", actor, "Undo browser placement")
		check(err)
		if !reflect.DeepEqual(undo.Document, before.Document) {
			t.Fatal("browser undo did not restore the cut")
		}
		before = undo.Snapshot
	}
	bearer := uuid.NewString()
	_, e = dbc.Queries(ctx).InsertAPIToken(ctx, &db.InsertAPITokenParams{UserID: owner, Name: "Branding fixture", TokenHash: mcp.HashToken(bearer), Scopes: []string{"mcp:read", "mcp:write"}})
	check(e)
	api := mcp.Handler(ctx, dbc, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+bearer)
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	client, e := sdk.NewClient(&sdk.Implementation{Name: "branding-fixture", Version: "1"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: server.URL, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	check(e)
	defer client.Close()
	call := func(name string, in, out any) {
		t.Helper()
		r, e := client.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: in})
		check(e)
		body := r.Content[0].(*sdk.TextContent).Text
		if r.IsError {
			t.Fatal(name, body)
		}
		check(json.Unmarshal([]byte(body), out))
	}
	var matches []creative.BrandingAsset
	call("branding_search", data{"query": "UTL-02", "brand": "Up Too Late", "show": "Hate Watch"}, &matches)
	if len(matches) != 1 || matches[0].DurationUS != 20e6 || !matches[0].AudioIncluded || matches[0].Aspect != "16:9" {
		t.Fatal(matches)
	}
	sel := creative.BrandingSelection{AssetID: p.ID + "/card", Version: p.Revision}
	var inspected creative.BrandingAsset
	call("branding_inspect", sel, &inspected)
	preview, e := client.CallTool(ctx, &sdk.CallToolParams{Name: "branding_preview", Arguments: sel})
	check(e)
	if preview.IsError || len(preview.Content) != 2 {
		t.Fatal("missing MCP video preview", preview.Content[0])
	}
	if r, ok := preview.Content[1].(*sdk.EmbeddedResource); !ok || r.Resource.MIMEType != "video/mp4" || len(r.Resource.Blob) < 500 {
		t.Fatal("missing video")
	} else {
		decode := exec.Command("ffmpeg", "-v", "error", "-i", "pipe:0", "-map", "0:a:0", "-t", "1", "-f", "s16le", "pipe:1")
		decode.Stdin = bytes.NewReader(r.Resource.Blob)
		pcm, err := decode.Output()
		check(err)
		if len(bytes.Trim(pcm, "\x00")) < 8000 {
			t.Fatal("silent preview")
		}
	}
	foreign := s
	foreign.UserID = insertCreatorTestUser(t, dbc)
	if rows, e := foreign.SearchBranding(ctx, creative.BrandingQuery{}); e != nil || len(rows) > 0 {
		t.Fatal("cross-account result", rows, e)
	}
	if _, e = foreign.InspectBranding(ctx, sel); !errors.Is(e, creative.ErrMissing) {
		t.Fatal("cross-account inspection", e)
	}
	if !reflect.DeepEqual(inspected, matches[0]) {
		t.Fatal(inspected)
	}
	in := creative.BrandingApply{ProjectID: project.String(), ExpectedRevision: &before.Revision, AssetID: sel.AssetID, Version: sel.Version, Mode: "replace", DryRun: true, OperationKey: "change"}
	var webDiff, agentDiff stitch.EndCardDiff
	body, _ := json.Marshal(in)
	req := httptest.NewRequest("POST", "/api/branding/apply", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	check(json.Unmarshal(rec.Body.Bytes(), &webDiff))
	call("branding_apply", in, &agentDiff)
	if !reflect.DeepEqual(webDiff, agentDiff) || webDiff.Added.StartUS != boundary || webDiff.NewEndUS != boundary+20e6 || webDiff.OldEndUS-webDiff.NewEndUS != 1e6 || webDiff.Saved {
		t.Fatal(webDiff, agentDiff)
	}
	in.DryRun = false
	denied := s
	denied.AllowVideo = func(string) bool { return false }
	if rows, e := denied.SearchBranding(ctx, creative.BrandingQuery{Show: "Hate Watch"}); e != nil || len(rows) > 0 {
		t.Fatal(rows, e)
	}
	if _, e = denied.PreviewBranding(ctx, sel, ""); e == nil {
		t.Fatal("preview after revocation")
	}
	if _, e = denied.ApplyBranding(ctx, in); e == nil {
		t.Fatal("apply after revocation")
	}
	draft := in
	draft.AssetID = p.ID + "/id-02"
	if _, e = s.ApplyBranding(ctx, draft); e == nil {
		t.Fatal("draft applied")
	}
	variant := p.Items["card"]
	variant.ID, variant.Name, variant.Status = "alternate", "New alternate", "draft"
	next, e := s.Apply(ctx, p.ID, creative.Change{ExpectedRevision: p.Revision, OperationKey: "variant", Put: []creative.Item{variant}})
	check(e)
	if _, e = s.ApplyBranding(ctx, in); !errors.Is(e, creative.ErrConflict) {
		t.Fatal("stale media version", e)
	}
	p = next
	in.Version = p.Revision
	draft.Version = p.Revision
	draft.AssetID = p.ID + "/alternate"
	if _, e = s.ApplyBranding(ctx, draft); e == nil {
		t.Fatal("draft with approved video applied")
	}
	_, e = dbc.Exec(ctx, "UPDATE stitch_projects SET review_status='review' WHERE id=$1", project)
	check(e)
	if _, e = s.ApplyBranding(ctx, in); e == nil {
		t.Fatal("locked project modified")
	}
	_, e = dbc.Exec(ctx, "UPDATE stitch_projects SET review_status='' WHERE id=$1", project)
	check(e)
	call("branding_apply", in, &agentDiff)
	if !agentDiff.Saved || agentDiff.Revision != before.Revision+1 {
		t.Fatal(agentDiff)
	}
	retry, e := s.ApplyBranding(ctx, in)
	check(e)
	if !retry.Replayed || retry.Revision != agentDiff.Revision {
		t.Fatal(retry)
	}
	in.OperationKey = "stale"
	if _, e = s.ApplyBranding(ctx, in); !errors.Is(e, stitch.ErrConflict) {
		t.Fatal(e)
	}
	saved, e := store.ReadSnapshot(ctx, owner, project)
	check(e)
	if len(saved.Document.Segments) != 2 || saved.Document.Segments[1].VideoID != render.String() || len(saved.Document.Tracks) != 0 || !reflect.DeepEqual(before.Document.Segments[0], saved.Document.Segments[0]) {
		t.Fatal(saved)
	}
	restored, e := store.Undo(ctx, owner, project, saved.Revision, "restore", actor, "Undo end card")
	check(e)
	if !reflect.DeepEqual(restored.Document, before.Document) {
		t.Fatal(restored.Document, before.Document)
	}
	in.ExpectedRevision = &restored.Revision
	in.Mode = "append"
	in.OperationKey = "append"
	appended, e := s.ApplyBranding(ctx, in)
	check(e)
	if appended.Added.StartUS != boundary+21e6 || appended.NewEndUS != boundary+41e6 {
		t.Fatal(appended)
	}
	check(os.Remove(movie))
	in.ExpectedRevision = &appended.Revision
	in.OperationKey = "unavailable"
	if _, e = s.ApplyBranding(ctx, in); e == nil {
		t.Fatal("missing file applied")
	}
	rev, e := store.ProjectRevision(ctx, owner, project)
	check(e)
	if rev != appended.Revision {
		t.Fatal("missing file changed timeline")
	}

	// The same download and ingest records survive an interrupted import.
	job, e := dbc.Queries(ctx).EnqueueUploadIngestJob(ctx, &db.EnqueueUploadIngestJobParams{URL: "upload://creative/" + uuid.NewString(), ArchivedBy: owner})
	check(e)
	_, e = dbc.Exec(ctx, "UPDATE ingest_jobs SET status='failed' WHERE id=$1", job.IngestJobID)
	check(e)
	cue := p.Items["id-02"]
	cue.Data["archive_job"] = job.DownloadJobID.String()
	p, e = s.Apply(ctx, p.ID, creative.Change{ExpectedRevision: p.Revision, OperationKey: "pending", Put: []creative.Item{cue}})
	check(e)
	for range 2 {
		_, e = s.Run(ctx, p.ID, "archive_media", data{"expected_revision": p.Revision, "id": cue.ID, "retry": true}, true)
		check(e)
	}
	jobs, e := dbc.Queries(ctx).ListIngestJobsByDownloadJobIDs(ctx, []pgtype.UUID{job.DownloadJobID})
	check(e)
	if len(jobs) != 1 || jobs[0].ID != job.IngestJobID || jobs[0].Status != "queued" {
		t.Fatal(jobs)
	}
}
