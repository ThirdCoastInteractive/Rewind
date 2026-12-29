//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"net/http/httptest"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
	"time"
)

func TestCreativeStitchEditorStartupStages(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, ctx := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	video := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 1000, 1)
	e := echo.New()
	c := e.NewContext(httptest.NewRequest("GET", "/stitch/fixture", nil).WithContext(ctx), httptest.NewRecorder())
	for _, count := range []int{3, 100} {
		d := stitch.Document{Version: 1, Title: "Startup diagnostic", FPS: 30, Width: 1920, Height: 1080, Settings: stitch.Settings{Format: "mp4", Quality: "high"}}
		for i := 0; i < count; i++ {
			d.Segments = append(d.Segments, stitch.Segment{ID: fmt.Sprintf("s%d", i), Type: "video", VideoID: video.String(), StartUS: int64(i) * 1000000, DurationUS: 1000000})
		}
		raw, _ := json.Marshal(d)
		project, err := dbc.Queries(ctx).CreateStitchProject(ctx, &db.CreateStitchProjectParams{CreatedBy: owner, Title: d.Title, Document: raw})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = dbc.Exec(ctx, "UPDATE stitch_projects SET editor_enabled=true WHERE id=$1", project); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if _, err = stitch_api.ReadProject(c, dbc, owner, project); err != nil {
			t.Fatal(err)
		}
		read := time.Since(start)
		start = time.Now()
		if _, err = stitch.NewStore(dbc).Enable(ctx, owner, project); err != nil {
			t.Fatal(err)
		}
		enable := time.Since(start)
		start = time.Now()
		if _, err = stitch_api.ReadProject(c, dbc, owner, project); err != nil {
			t.Fatal(err)
		}
		api := time.Since(start)
		t.Logf("%d repeated-source segments: initial ReadProject=%s; already-enabled Enable=%s; document API ReadProject=%s; total=%s", count, read, enable, api, read+enable+api)
	}
}

type editorCountingGuard struct {
	calls  map[string]int
	denied string
}

func (g *editorCountingGuard) Allow(_ context.Context, _ *plugin.Actor, _, id string) bool {
	g.calls[id]++
	return id != g.denied
}
func TestCreativeStitchRepeatedSourcesAuthorizationIsRequestLocal(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, ctx := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	video := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 10, 1)
	clip, err := dbc.Queries(ctx).CreateClip(ctx, &db.CreateClipParams{VideoID: video, StartTs: 0, EndTs: 2, Duration: 2, Title: "Repeated source", CreatedBy: owner, Tags: []byte("[]")})
	if err != nil {
		t.Fatal(err)
	}
	doc := stitch.Document{Version: 1, Title: "Request local sources", FPS: 30, Width: 1920, Height: 1080, Settings: stitch.Settings{Format: "mp4", Quality: "high"}}
	for i := 0; i < 100; i++ {
		doc.Segments = append(doc.Segments, stitch.Segment{ID: fmt.Sprintf("s%d", i), Type: "video", ClipID: clip.ID.String(), VideoID: video.String(), StartUS: int64(i) * 1000000, DurationUS: 1000000})
	}
	raw, _ := json.Marshal(doc)
	project, err := dbc.Queries(ctx).CreateStitchProject(ctx, &db.CreateStitchProjectParams{CreatedBy: owner, Title: doc.Title, Document: raw})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, "UPDATE stitch_projects SET editor_enabled=true WHERE id=$1", project); err != nil {
		t.Fatal(err)
	}
	guard := &editorCountingGuard{calls: map[string]int{}}
	plugin.Use(plugin.Set{Authz: guard})
	e := echo.New()
	c := e.NewContext(httptest.NewRequest("GET", "/stitch/fixture", nil).WithContext(ctx), httptest.NewRecorder())
	if _, err = stitch_api.ReadProject(c, dbc, owner, project); err != nil {
		t.Fatal(err)
	}
	if guard.calls[video.String()] != 1 {
		t.Fatalf("repeated video and clip sources authorized %d times", guard.calls[video.String()])
	}
	guard.denied = video.String()
	if _, err = stitch_api.ReadProject(c, dbc, owner, project); err == nil {
		t.Fatal("previous request authorization reused after policy changed")
	}
	if guard.calls[video.String()] != 2 {
		t.Fatal("new request did not recheck source authorization")
	}
	guard.denied = ""
	doc.Segments[99].DurationUS = 3000000
	raw, _ = json.Marshal(doc)
	if _, err = dbc.Exec(ctx, "UPDATE stitch_projects SET document=$2 WHERE id=$1", project, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = stitch_api.ReadProject(c, dbc, owner, project); err == nil {
		t.Fatal("late repeated clip bypassed per-segment source bounds")
	}
}
