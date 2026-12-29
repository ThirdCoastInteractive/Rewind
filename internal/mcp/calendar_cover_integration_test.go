//go:build integration

package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/calendar"
)

func TestCalendarDefaultChannel(t *testing.T) {
	ctx := t.Context()
	dbc := exportQueueIntegrationDB(t, ctx)
	svc := calendar.New(dbc)
	var id string
	var rules, series, air int
	err := dbc.QueryRow(ctx, `SELECT id::text,
		(SELECT count(*) FROM cadence_rules WHERE channel_id = p.id),
		(SELECT count(*) FROM series), (SELECT count(*) FROM show_air_rules)
		FROM publish_channels p WHERE name = 'My channel'`).Scan(&id, &rules, &series, &air)
	if err != nil || rules != 2 || series != 0 || air != 0 {
		t.Fatalf("unexpected initial calendar: rules=%d series=%d air=%d err=%v", rules, series, air, err)
	}
	for _, q := range []string{
		"UPDATE publish_channels SET name='Studio', tz='Europe/Paris' WHERE id=$1",
		"INSERT INTO series(channel_id, name, status, rrule, format) VALUES ($1, 'Weekly', 'active', 'FREQ=WEEKLY', 'long')",
		"INSERT INTO publish_channels(name, created_at) SELECT 'A second channel', created_at + interval '1 day' FROM publish_channels WHERE id=$1",
	} {
		if _, err := dbc.Exec(ctx, q, id); err != nil {
			t.Fatal(err)
		}
	}
	ch, err := svc.DefaultChannel(ctx)
	if err != nil || ch.ID != id || ch.Name != "Studio" || ch.TZ != "Europe/Paris" {
		t.Fatalf("lost existing channel: %+v, %v", ch, err)
	}
	if err := dbc.QueryRow(ctx, "SELECT count(*) FROM series WHERE channel_id=$1 AND status='active'", ch.ID).Scan(&series); err != nil || series != 1 {
		t.Fatalf("expected one active series, got %d: %v", series, err)
	}
}

func TestCalendarUnscheduledCoverApproval(t *testing.T) {
	ctx := t.Context()
	dbc := exportQueueIntegrationDB(t, ctx)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := dbc.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	owner := uuid.NewString()
	exec("INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,'cover-fixture','cover-fixture@test','fixture',true)", owner)
	ch, err := calendar.New(dbc).DefaultChannel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	channelID := ch.ID
	source := uuid.NewString()
	exec("INSERT INTO videos(id,src,archived_by,title,media,duration_seconds) VALUES($1,$2,$3,'Cover source','file',10)", source, "fixture:"+source, owner)
	legacySegments := fmt.Sprintf(`[{"type":"video","video_id":%q,"duration_us":10000000}]`, source)

	for _, tc := range []struct {
		title, coverStatus      string
		coverRev, readyCoverRev int
		staleCut, scheduled     bool
	}{
		{title: "Ready", coverStatus: "rendered", coverRev: 2, readyCoverRev: 2},
		{title: "Missing cover"},
		{title: "Unapproved render", coverStatus: "rendered", coverRev: 2},
		{title: "Stale cover approval", coverStatus: "rendered", coverRev: 2, readyCoverRev: 1},
		{title: "Draft cover", coverStatus: "draft", coverRev: 1, readyCoverRev: 1},
		{title: "Stale cut approval", coverStatus: "rendered", coverRev: 1, readyCoverRev: 1, staleCut: true},
		{title: "Already scheduled", scheduled: true},
	} {
		project := uuid.NewString()
		exec("INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,$3,$4,'[]')", project, owner, tc.title, legacySegments)
		if tc.coverStatus != "" {
			cover := uuid.NewString()
			exec(`INSERT INTO stitch_thumbnails(id, project_id, size_preset, spec, rev, status, author_kind, author_id, last_editor_kind)
				VALUES($1,$2,'long','{}',$3,$4,'human',$5,'human')`, cover, project, tc.coverRev, tc.coverStatus, owner)
			exec("UPDATE stitch_projects SET thumbnail_id = $2 WHERE id = $1", project, cover)
			if tc.readyCoverRev != 0 {
				exec("UPDATE stitch_projects SET thumbnail_ready_id = $2, thumbnail_ready_rev = $3 WHERE id = $1", project, cover, tc.readyCoverRev)
			}
		}
		exec("UPDATE stitch_projects SET review_status = 'upload', upload_ready_revision = revision - CASE WHEN $2::boolean THEN 1 ELSE 0 END WHERE id = $1", project, tc.staleCut)
		if tc.scheduled {
			exec("INSERT INTO calendar_items(channel_id, project_id, publish_at) VALUES($1,$2,now())", channelID, project)
		}
	}

	call := listUnscheduledApproved(dbc)
	for _, include := range []bool{false, true} {
		res, _, err := call(ctx, nil, &listUnscheduledArgs{ChannelID: channelID, Kind: "long", IncludeAwaitingCover: include})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("tool error: %+v", res.Content)
		}
		var body map[string][]calendar.Unscheduled
		if err := json.Unmarshal([]byte(res.Content[0].(*mcpsdk.TextContent).Text), &body); err != nil {
			t.Fatal(err)
		}
		if ready := body["projects"]; len(ready) != 1 || ready[0].Title != "Ready" || ready[0].DurationS != 10 {
			t.Fatalf("ready projects = %+v", ready)
		}
		waiting, present := body["awaiting_cover"]
		if present != include {
			t.Fatalf("awaiting_cover present = %t, want %t", present, include)
		}
		if include {
			titles := make([]string, 0, len(waiting))
			for _, project := range waiting {
				titles = append(titles, project.Title)
			}
			slices.Sort(titles)
			if want := []string{"Draft cover", "Missing cover", "Stale cover approval", "Unapproved render"}; !slices.Equal(titles, want) {
				t.Fatalf("awaiting cover = %q, want %q", titles, want)
			}
		}
	}
}
