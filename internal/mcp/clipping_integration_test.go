//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestAgentClippingWorkflow(t *testing.T) {
	// Fixed disposable service only; never use the archive's DATABASE_DSN.
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err = dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	user, creator, channel, video, other, translated := id(), id(), id(), id(), id(), id()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO creators(id,name) VALUES($1,'Jeremy fixture')", creator)
	exec("INSERT INTO channels(id,platform,identity_key,uploader,creator_id) VALUES($1,'youtube',$2,'Jeremy fixture',$3)", channel, channel.String(), creator)
	for _, v := range []pgtype.UUID{video, other, translated} {
		exec("INSERT INTO videos(id,src,archived_by,title,uploader,media,video_path,duration_seconds) VALUES($1,$2,$3,'fixture','Jeremy fixture','video','/fixture.mp4',180)", v, v.String(), user)
	}
	exec("UPDATE videos SET channel_row_id=$1 WHERE id=ANY($2::uuid[])", channel, []pgtype.UUID{video, translated})
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','Adam Sellers then Adam again','','[{"start":10,"end":12,"text":"Adam Sellers"},{"start":90,"end":92,"text":"Adam again"}]')`, video)
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','Adam outside requested creator','','[{"start":10,"end":12,"text":"Adam outside requested creator"}]')`, other)
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','unrelated English','','[{"start":10,"end":12,"text":"unrelated English"}]'),($1,'fr','vtt','hot tubs','','[{"start":30,"end":32,"text":"hot tubs"}]')`, translated)
	exec("UPDATE video_transcripts SET search=to_tsvector('simple',text) WHERE video_id=ANY($1::uuid[])", []pgtype.UUID{video, other, translated})
	ctx = withToken(ctx, &db.APIToken{ID: id(), Name: "kino-clipper", UserID: user, Scopes: []string{"mcp:read", "mcp:write"}})
	decode := func(result *mcpsdk.CallToolResult, err error, out any) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), out); err != nil {
			t.Fatal(err)
		}
	}
	windowResult, _, err := createContextWindowMCP(dbc)(ctx, nil, &createContextArgs{VideoID: video.String(), Start: 5, End: 20, Title: "Adam discussion"})
	var window struct{ ID pgtype.UUID }
	decode(windowResult, err, &window)
	args := &transcriptSearchV2Args{Queries: []string{"Adam", `"Adam Sellers"`, "hot tub"}, CreatorID: creator.String(), Limit: 1}
	selected := []planSegmentInput{}
	seenFrench := false
	for page := 0; page < 10; page++ {
		result, _, err := searchTranscriptPage(dbc, true)(ctx, nil, args)
		var response struct {
			Passages []struct {
				Segment  planSegmentInput `json:"segment"`
				Language string           `json:"language"`
			}
			NextOffset  int32 `json:"next_offset"`
			NextPassage int   `json:"next_passage_offset"`
			More        bool  `json:"has_more_candidates"`
		}
		decode(result, err, &response)
		for _, p := range response.Passages {
			if p.Segment.VideoID == other.String() {
				t.Fatal("creator scope leaked")
			}
			selected = append(selected, p.Segment)
			seenFrench = seenFrench || p.Language == "fr"
		}
		if !response.More {
			break
		}
		args.Offset, args.PassageOffset = response.NextOffset, response.NextPassage
		if page == 9 {
			t.Fatal("continuation never exhausted")
		}
	}
	if len(selected) != 3 || !seenFrench {
		t.Fatalf("missing, duplicated, or wrong-language matches: %+v", selected)
	}
	foundWindow := false
	for _, s := range selected {
		if s.ContextWindowID == window.ID.String() {
			foundWindow = true
			if s.Start == 5 && s.End == 20 {
				t.Fatal("copied context window bounds", s)
			}
			if s.Start < 9.5 || s.End > 13 || s.End-s.Start > 5 {
				t.Fatal("expected spoken beat around 10-12, got", s)
			}
		}
	}
	if !foundWindow {
		t.Fatal("context window not used for clip candidate")
	}
	// The overlapping Adam aliases must yield one candidate per spoken passage.
	clipIDs := make([]string, 0, len(selected))
	for _, s := range selected {
		result, _, err := createClipMCP(dbc)(ctx, nil, &createClipArgs{VideoID: s.VideoID, Start: jsnum.F(s.Start), End: jsnum.F(s.End), Title: "beat"})
		var created struct {
			ID string `json:"id"`
		}
		decode(result, err, &created)
		clipIDs = append(clipIDs, created.ID)
	}
	projectArgs := &stitchProjectArgs{Title: "Agent fixture", ClipIDs: clipIDs, IncludeTitleCard: true}
	result, _, err := createStitchProjectMCP(dbc)(ctx, nil, projectArgs)
	var response struct {
		ProjectID    string `json:"project_id"`
		WebPath      string `json:"web_path"`
		RenderQueued bool   `json:"render_queued"`
	}
	decode(result, err, &response)
	if response.WebPath != "/stitch/"+response.ProjectID || response.RenderQueued {
		t.Fatal("not an editable project", response)
	}
	projectID, err := parseUUID(response.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := stitch.NewStore(dbc).Get(ctx, user, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Enabled || snap.Document.Version == 0 {
		t.Fatal("expected editor-enabled stitch document as live model")
	}
	legacyRaw, _, err := stitch.ToLegacy(snap.Document)
	if err != nil {
		t.Fatal(err)
	}
	var segments []struct {
		Type    string  `json:"type"`
		Text    string  `json:"text"`
		Font    string  `json:"font"`
		VideoID string  `json:"video_id"`
		Start   float64 `json:"start_ts"`
		End     float64 `json:"end_ts"`
	}
	if err = json.Unmarshal(legacyRaw, &segments); err != nil {
		t.Fatal(err)
	}
	if len(segments) == 0 || segments[0].Type != "title" || segments[0].Text != snap.Document.Title || segments[0].Font != "UnifrakturCook" {
		t.Fatal("missing gothic chapter title card", segments)
	}
	media := segments[1:]
	if len(media) != len(selected) {
		t.Fatal("segments lost")
	}
	for i, s := range media {
		if s.VideoID != selected[i].VideoID || math.Abs(s.Start-selected[i].Start) > 1e-6 || math.Abs(s.End-selected[i].End) > 1e-6 {
			t.Fatalf("editorial bounds/order changed: media=%+v selected=%+v", media, selected)
		}
	}
	exec("UPDATE stitch_projects SET title='human edit' WHERE id=$1", projectID)
	result, _, err = createStitchProjectMCP(dbc)(ctx, nil, projectArgs)
	var retried struct {
		ProjectID string `json:"project_id"`
	}
	decode(result, err, &retried)
	if retried.ProjectID != response.ProjectID {
		t.Fatal("retry duplicated project")
	}
	project, err := dbc.Queries(ctx).GetStitchProject(ctx, projectID)
	if err != nil || project.Title != "human edit" {
		t.Fatal("retry overwrote human edit", err)
	}
	snap, err = stitch.NewStore(dbc).Get(ctx, user, projectID)
	if err != nil || !snap.Enabled || snap.Document.Version == 0 {
		t.Fatal("retry cleared editor document", err)
	}
	jobs, err := dbc.Queries(ctx).ListStitchJobsByProject(ctx, projectID)
	if err != nil || len(jobs) != 0 {
		t.Fatal("project unexpectedly queued rendering", err)
	}
	foreignUser := id()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", foreignUser, foreignUser.String())
	foreignClip, err := dbc.Queries(ctx).CreateClip(ctx, &db.CreateClipParams{VideoID: video, StartTs: 1, EndTs: 2, Duration: 1, Title: "foreign", Description: "", Color: "#6ea8fe", Tags: []byte("[]"), CreatedBy: foreignUser})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = createStitchProjectMCP(dbc)(ctx, nil, &stitchProjectArgs{Title: "foreign clips", ClipIDs: []string{uuidString(foreignClip.ID)}}); err == nil {
		t.Fatal("foreign clip accepted")
	}
	foreign := withToken(context.Background(), &db.APIToken{UserID: foreignUser, Scopes: []string{"mcp:write"}})
	if _, _, err = createStitchProjectMCP(dbc)(foreign, nil, projectArgs); err == nil {
		t.Fatal("foreign caller accepted owned clips")
	}
	if _, _, err = createStitchProjectMCP(dbc)(withToken(context.Background(), &db.APIToken{UserID: user, Scopes: []string{"mcp:read"}}), nil, projectArgs); err == nil {
		t.Fatal("read token created project")
	}
	result, _, err = createStitchProjectMCP(dbc)(ctx, nil, &stitchProjectArgs{Title: "Agent fixture", ClipIDs: clipIDs[:len(clipIDs)-1], IncludeTitleCard: true})
	var refusal struct {
		ProjectID     string `json:"project_id"`
		State         string `json:"state"`
		AllowedAction string `json:"allowed_action"`
		OverlapUS     int64  `json:"overlap_us"`
		Retryable     *bool  `json:"retryable"`
	}
	decode(result, err, &refusal)
	if refusal.ProjectID != response.ProjectID || refusal.State != "existing_work" || refusal.AllowedAction != "open_project" ||
		refusal.OverlapUS <= 0 || refusal.Retryable == nil || *refusal.Retryable {
		t.Fatalf("shorter cut should point to existing work: %+v", refusal)
	}
	var projectCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM stitch_projects WHERE created_by=$1", user).Scan(&projectCount); err != nil || projectCount != 1 {
		t.Fatalf("overlapping clip list created a project: count=%d err=%v", projectCount, err)
	}
	result, _, err = createClipMCP(dbc)(ctx, nil, &createClipArgs{VideoID: video.String(), Start: jsnum.F(140), End: jsnum.F(145), Title: "distinct beat"})
	var distinct struct {
		ID string `json:"id"`
	}
	decode(result, err, &distinct)
	result, _, err = createStitchProjectMCP(dbc)(ctx, nil, &stitchProjectArgs{Title: "Agent fixture", ClipIDs: []string{distinct.ID}, IncludeTitleCard: true})
	var created struct {
		ProjectID string `json:"project_id"`
		Status    string `json:"status"`
	}
	decode(result, err, &created)
	if created.ProjectID == "" || created.ProjectID == response.ProjectID || created.Status != "editable" {
		t.Fatalf("non-overlapping clip did not create a distinct editable project: %+v", created)
	}
	if project.CreatedByAgent != "kino-clipper" || foreignClip.CreatedByAgent != "manual" {
		t.Fatal("incorrect editorial attribution", project.CreatedByAgent, foreignClip.CreatedByAgent)
	}
	var label string
	err = pool.QueryRow(ctx, `INSERT INTO stitch_jobs(created_by,title,format,quality,segments,global_filters,project_id)
		VALUES($1,'test','mp4','high','[]','[]',$2) RETURNING created_by_agent`, user, projectID).Scan(&label)
	if err != nil || label != "kino-clipper" {
		t.Fatal("job did not retain attribution", label, err)
	}

	t.Run("concurrent leases on shared credentials", func(t *testing.T) {
		type call struct {
			result *mcpsdk.CallToolResult
			err    error
		}
		calls := make(chan call, 2)
		for _, owner := range []string{"codex", "kino-clipper"} {
			go func() {
				r, _, e := claimRange(dbc)(ctx, nil, &claimRangeArgs{VideoID: video.String(), Start: 150, End: 160, Owner: owner, TTL: 60})
				calls <- call{r, e}
			}()
		}
		var winner string
		for range 2 {
			c := <-calls
			var res struct {
				Claimed bool
				ClaimID string `json:"claim_id"`
			}
			decode(c.result, c.err, &res)
			if res.Claimed {
				if winner != "" {
					t.Fatal("both workers acquired lease")
				}
				winner = res.ClaimID
			} else if res.ClaimID != "" {
				t.Fatal("claim ID leaked")
			}
		}
		if winner == "" {
			t.Fatal("neither worker acquired lease")
		}
		a := &createClipArgs{VideoID: video.String(), Start: 151, End: 155, Title: "claimed beat"}
		if _, _, e := createClipMCP(dbc)(ctx, nil, a); e == nil {
			t.Fatal("claimed range accepted without ID")
		}
		a.ClaimID = winner
		if _, _, e := createClipMCP(dbc)(ctx, nil, a); e != nil {
			t.Fatal(e)
		}
		var adjacent struct{ Claimed bool }
		r, _, e := claimRange(dbc)(ctx, nil, &claimRangeArgs{VideoID: video.String(), Start: 160, End: 164, Owner: "neighbor", TTL: 60})
		decode(r, e, &adjacent)
		if !adjacent.Claimed {
			t.Fatal("adjacent lease refused")
		}
		exec("UPDATE clip_range_claims SET created_at=now()-interval '2 minutes',expires_at=now()-interval '1 minute' WHERE id=$1", winner)
		if _, _, e = createClipMCP(dbc)(ctx, nil, a); e == nil {
			t.Fatal("expired lease accepted")
		}
		r, _, e = claimRange(dbc)(ctx, nil, &claimRangeArgs{VideoID: video.String(), Start: 150, End: 160, Owner: "replacement", TTL: 60})
		decode(r, e, &adjacent)
		if !adjacent.Claimed {
			t.Fatal("expired lease was not reclaimed")
		}
	})

	t.Run("strict readiness", func(t *testing.T) {
		exec("UPDATE creators SET analyses='{transcribe}' WHERE id=$1", creator)
		exec("UPDATE videos SET duration_seconds=10 WHERE id=$1", video)
		exec(`UPDATE video_transcripts SET text='hello',coverage='[[0,10]]',cues='[{"start":0,"end":10,"text":"hello","words":[{"w":"hello","start":1,"end":2}]}]' WHERE video_id=$1`, video)
		exec("UPDATE context_windows SET start_ts=0,end_ts=10,stale=false WHERE video_id=$1", video)
		exec("INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES($1,'fixture','1','1',512,'fixture')", video.String())
		exec(`WITH s AS (INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active)
			VALUES($1,$2,'fixture',1,0,10,'succeeded',true) RETURNING id)
			INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding)
			SELECT id,0,0,1,'fixture',100,100,'{}',0.9,true,array_fill(1::real,ARRAY[512])::vector FROM s`, video, video.String())
		params := db.ListChannelVideosParams{ChannelRowID: channel, PageLimit: 1}
		ready := true
		rows, reports, e := channelVideosByReadiness(ctx, dbc.Queries(ctx), params, &ready)
		if e != nil || len(rows) != 1 || rows[0].ID != video || !reports[video].WordTimingsComplete || !reports[video].ContextWindowsReady || !reports[video].FaceDataAvailable {
			t.Fatalf("ready rows %+v reports %+v err %v", rows, reports, e)
		}
		ready = false
		rows, reports, e = channelVideosByReadiness(ctx, dbc.Queries(ctx), params, &ready)
		if e != nil || len(rows) != 1 || rows[0].ID != translated || reports[translated].WordTimingsComplete || reports[translated].FaceDataAvailable {
			t.Fatalf("unready rows %+v reports %+v err %v", rows, reports, e)
		}
		exec("UPDATE videos SET channel_row_id=$1 WHERE id=$2", channel, other)
		a := &listNewVideosArgs{Since: "2000-01-01T00:00:00Z", CreatorID: creator.String(), ReadyToClip: &ready, Limit: 1}
		seen := map[string]bool{}
		for i := 0; i < 2; i++ {
			r, _, err := listNewVideos(dbc)(ctx, nil, a)
			var page struct {
				Videos []struct {
					ID    string `json:"video_id"`
					Ready *bool  `json:"ready_to_clip"`
					Words *bool  `json:"word_timings_complete"`
				} `json:"videos"`
				Next string `json:"next_cursor"`
			}
			decode(r, err, &page)
			if len(page.Videos) != 1 || (page.Next != "") != (i == 0) {
				t.Fatalf("unexpected page %d: %+v", i, page)
			}
			v := page.Videos[0]
			if seen[v.ID] || v.ID == video.String() || v.Ready == nil || *v.Ready || v.Words == nil || *v.Words {
				t.Fatalf("unexpected new video %+v", v)
			}
			seen[v.ID] = true
			a.Cursor = page.Next
		}
	})
}

func TestMetadataOmissionsIntegration(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err = dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	user, video := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := pool.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'fixture','video','/fixture.mp4',30)", video, video.String(), user)
	clip, err := dbc.Queries(ctx).CreateClip(ctx, &db.CreateClipParams{VideoID: video, StartTs: 0, EndTs: 20, Duration: 20, Title: "fixture", Description: "", Color: "#6ea8fe", Tags: []byte("[]"), CreatedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	ctx = withToken(ctx, &db.APIToken{UserID: user, Scopes: []string{"mcp:read", "mcp:write"}})
	result, _, err := createStitchProjectMCP(dbc)(ctx, nil, &stitchProjectArgs{Title: "metadata fixture", ClipIDs: []string{clip.ID.String()}})
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		ProjectID string `json:"project_id"`
	}
	if err = json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), &response); err != nil {
		t.Fatal(err)
	}
	projectID, err := parseUUID(response.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	packaged, err := stitch.NewStore(dbc).SetYouTubePackaging(ctx, user, projectID, "keep description", []string{"keep tag"}, []stitch.YouTubeChapter{{Title: "Opening", StartSeconds: 0}}, "keep playlist")
	if err != nil {
		t.Fatal(err)
	}
	changedTitle := "metadata preservation fixture"
	if _, _, err = updateStitchProjectMCP(dbc)(ctx, nil, &updateStitchProjectArgs{ProjectID: projectID.String(), Title: &changedTitle, ExpectedRevision: &packaged.Revision, OperationKey: "metadata-preservation-" + projectID.String()}); err != nil {
		t.Fatal(err)
	}
	preserved, err := stitch.NewStore(dbc).Get(ctx, user, projectID)
	if err != nil || preserved.Description != "keep description" || preserved.Playlist != "keep playlist" || len(preserved.Tags) != 1 || len(preserved.Chapters) != 1 {
		t.Fatalf("title-only edit lost metadata: %+v %v", preserved, err)
	}
	changedDescription := "new description"
	if _, _, err = updateStitchProjectMCP(dbc)(ctx, nil, &updateStitchProjectArgs{ProjectID: projectID.String(), Description: &changedDescription}); err != nil {
		t.Fatal(err)
	}
	afterMetadata, err := stitch.NewStore(dbc).Get(ctx, user, projectID)
	if err != nil || afterMetadata.Revision != preserved.Revision || afterMetadata.Playlist != preserved.Playlist || len(afterMetadata.Chapters) != 1 || len(afterMetadata.Tags) != 1 {
		t.Fatalf("metadata-only edit lost omitted fields: %+v %v", afterMetadata, err)
	}
}
