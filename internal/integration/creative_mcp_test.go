//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestCreativeMCPWire(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, base := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	ctx, cancel := context.WithTimeout(base, 45*time.Second)
	defer cancel()
	t.Setenv("EXPORTS_DIR", t.TempDir())
	if _, e := dbc.Exec(ctx, "UPDATE users SET enabled=true WHERE id=$1", owner); e != nil {
		t.Fatal(e)
	}
	bearer := uuid.NewString()
	if _, e := dbc.Queries(ctx).InsertAPIToken(ctx, &db.InsertAPITokenParams{UserID: owner, Name: "Production test", TokenHash: mcp.HashToken(bearer), Scopes: []string{"mcp:read", "mcp:write"}}); e != nil {
		t.Fatal(e)
	}
	handler := mcp.Handler(ctx, dbc, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+bearer)
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	client, e := sdk.NewClient(&sdk.Implementation{Name: "production-test", Version: "1"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: server.URL, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	call := func(name string, args any, out any) *sdk.CallToolResult {
		t.Helper()
		res, e := client.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if e != nil {
			t.Fatal(e)
		}
		text := res.Content[0].(*sdk.TextContent).Text
		if res.IsError {
			t.Fatalf("%s failed: %s", name, text)
		}
		if out != nil {
			if e = json.Unmarshal([]byte(text), out); e != nil {
				t.Fatal(e)
			}
		}
		return res
	}
	type args = map[string]any
	var project creative.Project
	call("creative_apply", args{"change": args{"name": "MCP test", "expected_revision": 0, "operation_key": "first", "put": []args{{"id": "stage", "kind": "writing", "name": "Outline", "data": args{"text": "A studio", "tags": []string{"room"}}}}}}, &project)
	if project.Revision != 1 {
		t.Fatal(project)
	}
	run := func(action string, params args, out any) *sdk.CallToolResult {
		return call("creative_run", args{"project_id": project.ID, "action": action, "params": params}, out)
	}
	run("revise_text", args{"id": "stage", "expected_revision": 1, "operation_key": "second", "start": 2, "end": 8, "original": "studio", "replacement": "stage"}, nil)
	call("creative_inspect", args{"project_id": project.ID}, &project)
	if project.Revision != 2 || project.Items["stage"].Data["text"] != "A stage" {
		t.Fatal(project)
	}
	if _, e = exec.LookPath("ffmpeg"); e != nil {
		t.Skip("ffmpeg unavailable")
	}
	raw, e := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "anoisesrc=duration=2:seed=24", "-f", "wav", "pipe:1").Output()
	if e != nil {
		t.Fatal(e)
	}
	var data args
	run("upload", args{"media": raw, "mime": "audio/wav"}, &data)
	call("creative_apply", args{"project_id": project.ID, "change": args{"expected_revision": 2, "operation_key": "third", "put": []args{{"id": "sound", "kind": "media", "name": "Fixture", "data": data}}}}, nil)
	res := run("preview", args{"source": "sound", "duration_us": 500000}, nil)
	if len(res.Content) != 2 {
		t.Fatal("missing direct audio preview")
	}
	audio, ok := res.Content[1].(*sdk.AudioContent)
	if !ok || len(audio.Data) < 1000 || audio.MIMEType != "audio/mpeg" {
		t.Fatal("invalid audio")
	}
	var preview creative.Item
	run("bumper_extract", args{"name": "Station", "source": "sound", "duration_us": 1000000}, &preview)
	preview.Status = "approved"
	call("creative_apply", args{"project_id": project.ID, "change": args{"expected_revision": 3, "operation_key": "fourth", "put": []creative.Item{preview, {ID: "shot", Name: "Outro", Kind: "shot", Data: args{"duration_us": 1000000}}}}}, nil)
	for range 2 {
		run("brand_attach", args{"shot_id": "shot", "operation_key": "attach", "expected_revision": 4}, &project)
	}
	if project.Revision != 5 || project.Items["shot"].Data["music_id"] != preview.ID {
		t.Fatal(project)
	}
}

func TestCreativeDiscovery(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	creator, channels := creatorFixture(t, dbc, "Cast", 1)
	s := creative.Service{DB: dbc, UserID: owner, TenantID: db.OSSTenant()}
	p, e := s.Apply(ctx, "", creative.Change{Name: "Lore", OperationKey: "create"})
	if e != nil {
		t.Fatal(e)
	}
	for j := 0; j < 2; j++ {
		vid := insertCreatorTestVideo(t, dbc, owner, channels[0], "Cast", 10, 42)
		_, e = dbc.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','steady now','', '[{"start":1,"end":2.2,"text":"Steady now"}]')`, vid)
		if e != nil {
			t.Fatal(e)
		}
	}
	for _, action := range []string{"callbacks", "catchphrases"} {
		r, e := s.Run(ctx, p.ID, action, map[string]any{"creator_id": creator.String(), "q": "steady"}, false)
		if e != nil {
			t.Fatal(e)
		}
		rows := r.Value.(map[string]any)["matches"].([]creative.Item)
		if len(rows) != 2 || rows[0].ID == rows[1].ID || rows[0].Data["start_us"] != int64(1000000) {
			t.Fatal(r.Value)
		}
	}
}
