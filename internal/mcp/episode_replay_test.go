package mcp

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/stitch"
)

type replayProject struct {
	Thumbnail string `json:"thumbnail_id"`
	ID        string
	Note      string `json:"review_note"`
	Title     string
	Revision  int64
	Review    string `json:"review_status"`
	Parent    string `json:"parent_project_id"`
	Document  stitch.Document
}
type replayEpisode struct {
	Repair struct {
		Project, Segment string
		Before           int         `json:"before_revision"`
		Cover            string      `json:"initial_thumbnail"`
		Title            string      `json:"initial_title"`
		Box              editorial.M `json:"subject_box"`
	}
	Source string
	Videos []struct {
		ID, Title, Uploader string
		Probe               json.RawMessage `json:"probe_data"`
		Duration            int             `json:"duration_seconds"`
	}
	Projects []replayProject
	Covers   []struct {
		Project        string `json:"project_id"`
		ID, Path, Hash string
		Spec           json.RawMessage
	}
	Edits []struct {
		Project  string `json:"project_id"`
		Revision int
		Before   []stitch.Segment `json:"before_segments"`
	}
}
type replayMap = map[string]any
type replayClient struct {
	*testing.T
	d                              *db.DatabaseConnection
	ctx                            context.Context
	u                              pgtype.UUID
	agent                          *mcpsdk.ClientSession
	media, artifacts, temp, report string
	data                           []byte
	episode                        replayEpisode
}

func replayUUID(s string) pgtype.UUID { var id pgtype.UUID; _ = id.Scan(s); return id }
func (r *replayClient) exec(q string, a ...any) {
	r.Helper()
	_, e := r.d.Exec(r.ctx, q, a...)
	require.NoError(r.T, e)
}
func (r *replayClient) call(name string, m replayMap) replayMap {
	r.Helper()
	res, e := r.agent.CallTool(r.ctx, &mcpsdk.CallToolParams{Name: name, Arguments: m})
	require.NoError(r.T, e, name)
	require.NotEmpty(r.T, res.Content, name)
	txt := res.Content[0].(*mcpsdk.TextContent).Text
	if res.IsError {
		r.Fatalf("%s: %.450s", name, txt)
	}
	var result replayMap
	require.NoError(r.T, json.Unmarshal([]byte(txt), &result), name)
	return result
}
func (r *replayClient) human(name string, in editorial.Input) editorial.M {
	r.Helper()
	res, e := RunEditorial(r.ctx, r.d, &db.APIToken{UserID: r.u, Scopes: []string{"mcp:read", "mcp:write"}}, true, name, in)
	require.NoError(r.T, e, name)
	return res
}
func (r *replayClient) snapshot(p string) stitch.Snapshot {
	r.Helper()
	s, e := stitch.NewStore(r.d).ReadSnapshot(r.ctx, r.u, replayUUID(p))
	require.NoError(r.T, e)
	return s
}
func (r *replayClient) loadSources() {
	r.Helper()
	ep := r.episode
	r.exec("insert into users(id,user_name,password,email,enabled,role) values($1,'editorial-replay','fixture','replay@example.test',true,'admin')", r.u)
	for _, v := range ep.Videos {
		require.True(r.T, replayUUID(v.ID).Valid)
		file := filepath.Join(r.media, v.ID, v.ID+".video.mp4")
		require.FileExists(r.T, file)
		r.exec("insert into videos(id,src,title,uploader,archived_by,duration_seconds,video_path,media,probe_data) values($1,$2,$3,$4,$5,$6,$7,'video',$8)", v.ID, "fixture:"+v.ID, v.Title, v.Uploader, r.u, v.Duration, file, v.Probe)
		r.Logf("source %s by %s, %d s", v.Title, v.Uploader, v.Duration)
	}
	r.exec(`insert into video_transcripts(video_id,lang,format,raw,text,cues,search) select $1,x->>'lang',x->>'format','',x->>'text',x->'cues',to_tsvector('simple',x->>'text') from (select $2::jsonb->'transcript' x) a`, ep.Source, r.data)
	r.exec(`insert into context_windows(id,video_id,created_by,title,summary,start_ts,end_ts) select id,$1,$3,title,summary,start_ts,end_ts from jsonb_to_recordset($2::jsonb->'windows') as x(id uuid,title text,summary text,start_ts float8,end_ts float8)`, ep.Source, r.data, r.u)
	r.exec(`insert into video_processing_deadzones(video_id,start_seconds,end_seconds) select $1,start_seconds,end_seconds from jsonb_to_recordset($2::jsonb->'breaks') as x(start_seconds float8,end_seconds float8)`, ep.Source, r.data)
	// Replay only observed rectangles. No source biometric vectors or identities are imported.
	r.exec(`insert into embedding_models select * from jsonb_populate_record(null::embedding_models,$1::jsonb->'model') where $1::jsonb->>'model' is not null on conflict do nothing`, r.data)
	r.exec(`with fs as (insert into face_index_sets(video_id,model_id,asset_fingerprint,end_ts,active) select id,$2::jsonb->'model'->>'id','fixture',duration_seconds,true from videos where id=$1 and $2::jsonb->>'model' is not null returning id)
 insert into face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding)
 select fs.id,sample_index,face_index,sample_ts,'fixture',width,height,box,score,eligible,array_fill(0::real,ARRAY[512])::vector
 from fs cross join jsonb_to_recordset($2::jsonb->'faces') x(sample_index int,face_index int,sample_ts float8,width int,height int,box jsonb,score float8,eligible boolean)`, ep.Source, r.data)
}
func (r *replayClient) cover(source, p string) string {
	r.Helper()
	for _, c := range r.episode.Covers {
		selected := false
		for _, project := range r.episode.Projects {
			if project.ID == source && project.Thumbnail == c.ID {
				selected = true
			}
		}
		if !selected && c.ID != source {
			continue
		}
		suffix := strings.TrimPrefix(c.Path, "/exports/")
		require.True(r.T, filepath.IsLocal(suffix) && strings.HasPrefix(suffix, "stitch-assets/"))
		file, e := os.Open(filepath.Join(r.artifacts, suffix))
		require.NoError(r.T, e)
		defer file.Close()
		asset, e := stitch.NewStore(r.d).AddAsset(r.ctx, r.u, replayUUID(p), file, filepath.Base(suffix), r.temp)
		require.NoError(r.T, e)
		require.Equal(r.T, c.Hash, asset.Hash)
		tid := uuid.NewString()
		r.exec("INSERT INTO stitch_thumbnails(id,project_id,size_preset,spec,status,asset_id,author_kind,author_id,last_editor_kind) VALUES($1,$2,'yt',$3,'rendered',$4,'human',$5,'human')", tid, p, c.Spec, asset.ID, r.u)
		return tid
	}
	r.Fatal("rendered artwork not found")
	return ""
}
func (r *replayClient) reconcile() replayMap {
	ep := r.episode
	r.exec(`INSERT INTO clips(id,video_id,title,start_ts,end_ts,duration,created_by) select id,video_id,title,start_ts,end_ts,duration,$1 from jsonb_populate_recordset(null::clips,$2::jsonb->'clips')`, r.u, r.data)
	r.exec(`INSERT INTO stitch_projects(id,created_by,title,document,format,quality,editor_enabled,revision,review_status,review_note,review_note_version,review_response,review_response_revision,review_marks,archived_at,parent_project_id,upload_ready_revision,variants,youtube_chapters)
 SELECT id,$1,title,document,format,quality,true,revision,review_status,review_note,review_note_version,review_response,review_response_revision,review_marks,archived_at,parent_project_id,upload_ready_revision,variants,youtube_chapters from jsonb_populate_recordset(null::stitch_projects,$2::jsonb->'projects')`, r.u, r.data)
	ids := []string{}
	for _, p := range ep.Projects {
		r.exec("UPDATE stitch_projects SET thumbnail_id=$2 WHERE id=$1", p.ID, r.cover(p.ID, p.ID))
		ids = append(ids, p.ID)
	}
	// Selecting a new asset resets approval. Hydrate the archived decisions only
	// after the referenced files have been copied into this disposable database.
	r.exec(`UPDATE stitch_projects p SET review_status=x.review_status,upload_ready_revision=x.upload_ready_revision FROM jsonb_populate_recordset(null::stitch_projects,$1::jsonb->'projects') x WHERE p.id=x.id`, r.data)
	fingerprint := func() string {
		var x string
		require.NoError(r.T, r.d.QueryRow(r.ctx, `select md5(string_agg(to_jsonb(p)::text,',' order by id)) from stitch_projects p`).Scan(&x))
		return x
	}
	before := fingerprint()
	j := r.call("create_clipping_job", replayMap{"operation_key": "reconcile", "video_id": ep.Source, "project_ids": ids})
	require.Len(r.T, j["projects"], len(ids))
	cv := r.call("get_episode_coverage", replayMap{"video_id": ep.Source, "job_id": j["id"]})
	r.Logf("coverage unique %.2fs of eligible %.2fs, repeated %.2fs, uncovered %.2fs, long %.2fs, short %.2fs, unresolved %v", cv["unique_us"].(float64)/1e6, cv["eligible_us"].(float64)/1e6, cv["repeated_us"].(float64)/1e6, cv["uncovered_us"].(float64)/1e6, cv["longform_us"].(float64)/1e6, cv["shortform_us"].(float64)/1e6, cv["unresolved"])
	r.save("coverage.json", cv)
	report := r.call("get_review_batch", replayMap{"job_id": j["id"]})
	r.save("historical-validation.json", report)
	require.Empty(r.T, report["eligible"])
	done := r.call("complete_clipping_job", replayMap{"operation_key": "done", "job_id": j["id"], "expected_revision": j["revision"]})
	require.Equal(r.T, "complete", done["status"])
	require.Equal(r.T, before, fingerprint())
	return cv
}
func (r *replayClient) save(name string, v any) {
	if r.report == "" {
		return
	}
	b, e := json.MarshalIndent(v, "", "  ")
	require.NoError(r.T, e)
	require.NoError(r.T, os.WriteFile(filepath.Join(r.report, name), b, 0600))
}

// Exercise the explicit trusted profile scope in a separate session and then
// simulate a disconnected editor. Only the isolated test clock is advanced.
func (r *replayClient) handoff(job string) {
	task := r.call("get_clipping_job_tasks", replayMap{"job_id": job})["items"].([]any)[0].(replayMap)
	input := replayMap{"job_id": job, "task_id": task["id"], "operation_key": "claim", "expected_revision": task["revision"]}
	claimed := r.call("claim_clipping_task", input)
	input["operation_key"] = "checkpoint"
	input["expected_revision"] = claimed["revision"]
	input["checkpoint"] = replayMap{"source": r.episode.Source}
	progress := r.call("checkpoint_clipping_task", input)
	r.exec("UPDATE editorial_tasks SET lease_until=now()-interval '1 minute' WHERE id=$1", task["id"])
	next := *r
	client, err := scopedSession(r.ctx, r.d, r.u, &db.APIToken{ID: replayUUID(uuid.NewString()), UserID: r.u, Scopes: []string{"mcp:read", "mcp:write", "clipping:profiles:write"}})
	require.NoError(r.T, err)
	defer client.Close()
	next.agent = client
	delete(input, "checkpoint")
	input["expected_revision"] = progress["revision"]
	input["operation_key"] = "resume"
	resumed := next.call("claim_clipping_task", input)
	require.Equal(r.T, r.episode.Source, resumed["checkpoint"].(replayMap)["source"])
	input["expected_revision"] = resumed["revision"]
	input["operation_key"] = "finish-task"
	next.call("complete_clipping_task", input)
	profile := replayMap{"scope": "preset", "target": "Replay", "values": replayMap{"seconds_min": 75}, "operation_key": "preset"}
	next.call("update_clipping_profile", profile)
	profile["operation_key"] = "adjust"
	profile["expected_revision"] = 1
	profile["values"] = replayMap{"seconds_min": 80}
	next.call("update_clipping_profile", profile)
	delete(profile, "values")
	profile["operation_key"] = "restore"
	profile["expected_revision"] = 2
	profile["restore_revision"] = 1
	next.call("restore_profile_revision", profile)
	got := next.call("get_clipping_profile", replayMap{"preset": "Replay", "video_id": r.episode.Source})
	require.Equal(r.T, 75.0, got["values"].(replayMap)["seconds_min"])
}
func (r *replayClient) samples(job, id string, at int64) {
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() { defer close(done); RunEditorialPreviews(ctx, r.d) }()
	for _, op := range []string{"get_review_audio_batch", "preview_project_contact_sheet"} {
		result := r.call(op, replayMap{"project_id": id, "job_id": job, "operation_key": op, "expected_revision": r.snapshot(id).Revision, "ranges": []replayMap{{"video_id": r.episode.Source, "start_us": at - 1500000, "end_us": at + 1500000}}})
		deadline := time.Now().Add(150 * time.Second)
		for result["status"] == "queued" || result["status"] == "running" {
			require.True(r.T, time.Now().Before(deadline), "sample timed out")
			time.Sleep(500 * time.Millisecond)
			result = r.call("get_project_preview", replayMap{"project_id": id, "job_id": job, "task_id": result["task_id"]})
		}
		require.Equal(r.T, "complete", result["status"], "%s %v", op, result)
		item := result["items"].([]any)[0].(replayMap)
		link, e := url.Parse(item["asset_url"].(string))
		require.NoError(r.T, e)
		key := strings.Split(link.Path, "/")[3]
		require.True(r.T, ValidStitchFrameSignature(key, link.Query().Get("exp"), link.Query().Get("sig"), time.Now()))
		data, mime, ok := stitch.ReadPreviewFile(key)
		require.True(r.T, ok)
		require.Greater(r.T, len(data), 1000)
		require.Equal(r.T, item["mime"], mime)
		name := "sample.png"
		if strings.HasPrefix(mime, "audio/") {
			name = "join.wav"
		}
		if r.report != "" {
			require.NoError(r.T, os.WriteFile(filepath.Join(r.report, name), data, 0600))
		}
	}
}
func (r *replayClient) assemble(historical replayMap) {
	ep := r.episode
	videos := []string{ep.Source}
	for _, v := range ep.Videos {
		if v.ID != ep.Source {
			videos = append(videos, v.ID)
		}
	}
	job := r.call("create_clipping_job", replayMap{"operation_key": "start", "video_ids": videos, "formats": []string{"longform", "shortform"}, "instructions": "Keep complete commentary and callbacks. Preserve each critical reaction and the excerpt it discusses."})["id"].(string)
	r.handoff(job)
	rebuilt := map[string]string{}
	repaired := false
	var pending []string
	for _, p := range ep.Projects {
		format := "longform"
		ev := replayMap{"premise": p.Title, "reason": "Replaying the saved editorial decision"}
		if p.Parent != "" {
			format = "shortform"
			require.NotEmpty(r.T, rebuilt[p.Parent])
			ev["parent_project_id"] = rebuilt[p.Parent]
		}
		ordered := stitch.OrderedSegments(p.Document)
		ranges := []editorial.Range{}
		shot := -1
		for i, s := range ordered {
			ranges = append(ranges, editorial.Range{Video: s.VideoID, Start: s.SourceInUS, End: s.SourceInUS + s.DurationUS})
			if p.ID == ep.Repair.Project && s.ID == ep.Repair.Segment {
				shot = i
			}
		}
		if shot >= 0 {
			ctx := r.call("get_coverage_gap_context", replayMap{"video_id": ep.Source, "job_id": job, "ranges": []editorial.Range{ranges[shot]}})
			require.NotEmpty(r.T, ctx["topics"])
			require.NotEmpty(r.T, ctx["transcript"])
			ev["context_windows"] = ctx["topics"]
			r.save("discovery.json", ctx)
		}
		state := "selected"
		if p.Review == "dropped" {
			state = "rejected"
			ev["reason"] = p.Note
		}
		candidate := replayMap{"title": p.Title, "state": state, "format": format, "ranges": ranges, "evidence": ev}
		item := r.call("save_clip_candidates", replayMap{"operation_key": "candidate-" + p.ID, "job_id": job, "candidates": []replayMap{candidate}})["items"].([]any)[0].(replayMap)
		if state == "rejected" {
			continue
		}
		args := replayMap{"operation_key": "build-" + p.ID, "job_id": job, "candidate_id": item["id"], "expected_revision": item["revision"]}
		if format == "shortform" && ordered[0].Layout != nil {
			args["options"] = replayMap{"layout": ordered[0].Layout}
		}
		id := r.call("create_project_from_candidate", args)["project_id"].(string)
		require.Equal(r.T, id, r.call("create_project_from_candidate", args)["project_id"])
		rebuilt[p.ID] = id
		snap := r.snapshot(id)
		dest := stitch.OrderedSegments(snap.Document)
		require.Len(r.T, dest, len(ordered))
		remap := map[string]string{}
		ops := []replayMap{{"type": "set_settings", "settings": p.Document.Settings}}
		for i, s := range ordered {
			target := dest[i].ID
			require.Equal(r.T, s.SourceInUS, dest[i].SourceInUS)
			remap[s.ID] = target
			// Preserve explicit gaps in the saved portrait timeline, including
			// sub-frame gaps introduced by older imports. Don't quantize the source.
			if format == "shortform" && dest[i].StartUS != s.StartUS {
				ops = append(ops, replayMap{"type": "update_segment", "target_id": target, "segment_start_us": s.StartUS})
			}
			if s.Look != nil {
				ops = append(ops, replayMap{"type": "update_segment", "target_id": target, "look": s.Look})
			}
			if s.Transition != nil {
				ops = append(ops, replayMap{"type": "set_cut_transition", "target_id": target, "transition": s.Transition})
			}
			if s.Layout != nil {
				layout := s.Layout
				if i == shot {
					for _, e := range ep.Edits {
						if e.Project == p.ID && e.Revision == ep.Repair.Before {
							for _, old := range e.Before {
								if old.ID == s.ID {
									layout = old.Layout
								}
							}
						}
					}
					require.NotEqual(r.T, s.Layout, layout)
				}
				ops = append(ops, replayMap{"type": "set_segment_layout", "target_id": target, "layout": layout})
			}
		}
		for _, c := range p.Document.Captions {
			c.SegmentID = remap[c.SegmentID]
			ops = append(ops, replayMap{"type": "upsert_caption", "caption": c})
		}
		for _, o := range p.Document.Overlays {
			ops = append(ops, replayMap{"type": "upsert_overlay", "overlay": o})
		}
		for _, m := range p.Document.CensorMarks {
			ops = append(ops, replayMap{"type": "upsert_censor_mark", "target_id": m.ID, "start_us": m.StartUS, "end_us": m.EndUS, "label": m.Label})
		}
		r.call("stitch_apply", replayMap{"project_id": id, "expected_revision": snap.Revision, "operation_key": "edit-" + id, "operations": ops, "summary": "Apply saved shot choices, transitions, overlays and timing"})
		snap = r.snapshot(id)
		require.Len(r.T, snap.Document.Captions, len(p.Document.Captions))
		for i, s := range stitch.OrderedSegments(snap.Document) {
			require.Equal(r.T, ordered[i].StartUS, s.StartUS)
			require.Equal(r.T, ordered[i].DurationUS, s.DurationUS)
		}
		if shot >= 0 {
			r.repair(job, id, p, ordered[shot], dest[shot].ID)
			repaired = true
		} else {
			r.packageReplay(job, id, p.Title, p.ID)
			pending = append(pending, id)
		}
		last := ordered[len(ordered)-1]
		r.Logf("assembled %s %0.2fs %d captions %d shots %s", format, float64(last.StartUS+last.DurationUS)/1e6, len(p.Document.Captions), len(ordered), p.Title)
	}
	if ep.Repair.Segment != "" {
		require.True(r.T, repaired)
	}
	r.submitReplay(job, pending, "batch")
	for _, p := range rebuilt {
		_, err := stitch.ApplyReview(r.ctx, r.d.Queries(r.ctx), replayUUID(p), r.u, stitch.ActionMarkUpload)
		require.NoError(r.T, err)
	}
	report := r.call("get_episode_coverage", replayMap{"video_id": ep.Source, "job_id": job})
	r.save("rebuilt-coverage.json", report)
	if historical != nil {
		for _, k := range []string{"unique_us", "longform_us", "shortform_us", "repeated_us", "combined", "uncovered", "break_collisions", "teaser_reuse"} {
			require.Equal(r.T, historical[k], report[k], k)
		}
	}
	require.Empty(r.T, report["unresolved"])
	j := r.call("get_clipping_job", replayMap{"job_id": job})
	done := r.call("complete_clipping_job", replayMap{"job_id": job, "operation_key": "finish", "expected_revision": j["revision"]})
	require.Equal(r.T, "complete", done["status"])
	var count int
	require.NoError(r.T, r.d.QueryRow(r.ctx, "select count(*) from youtube_uploads").Scan(&count))
	require.Zero(r.T, count)
	r.save("complete.json", done)
}
func (r *replayClient) packageReplay(job, id, title, source string) {
	tid := r.cover(source, id)
	r.call("select_project_packaging", replayMap{"job_id": job, "project_id": id, "expected_revision": r.snapshot(id).Revision, "operation_key": "art-" + tid, "title": title, "options": replayMap{"variant": "A", "rev": 1, "thumbnail_id": tid}})
}
func (r *replayClient) submitReplay(job string, projects []string, key string) {
	args := replayMap{"job_id": job, "project_ids": projects}
	out := r.call("prepare_review_batch", args)
	r.save(key+".json", out)
	require.Len(r.T, out["eligible"], len(projects))
	args["revisions"] = out["revisions"]
	args["operation_key"] = key
	result := r.call("submit_review_batch", args)
	require.Len(r.T, result["submitted"], len(projects))
}
func (r *replayClient) frame(id, name string, at int64) {
	out := r.call("preview_caption_frame", replayMap{"project_id": id, "revision": r.snapshot(id).Revision, "time_us": at})
	link, err := url.Parse(out["asset_url"].(string))
	require.NoError(r.T, err)
	content, ok := stitch.GetCaptionFramePreview(strings.Split(link.Path, "/")[3])
	require.True(r.T, ok)
	require.Equal(r.T, "image/png", out["mime"])
	if r.report != "" {
		require.NoError(r.T, os.WriteFile(filepath.Join(r.report, name+".png"), content, 0600))
	}
}
func (r *replayClient) repair(job, id string, p replayProject, s stitch.Segment, target string) {
	r.packageReplay(job, id, r.episode.Repair.Title, r.episode.Repair.Cover)
	r.submitReplay(job, []string{id}, "first")
	snap := r.snapshot(id)
	note := r.human("return_for_revision", editorial.Input{Project: id, Job: job, Key: "return", Revision: snap.Revision, Categories: []string{"framing", "weak_title", "bad_thumbnail"}, Reason: p.Note + " Keep the moving speaker visible."})
	timeValue, ok := r.episode.Repair.Box["time_us"].(float64)
	require.True(r.T, ok)
	at := int64(timeValue)
	assess := func(name, status string) {
		r.frame(id, name, at)
		m := r.human("record_validation_evidence", editorial.Input{Project: id, Job: job, Key: name, Revision: r.snapshot(id).Revision, Reason: "Check moving speaker against the source frame", Options: editorial.M{"category": "framing", "status": status, "start_us": s.StartUS, "end_us": s.StartUS + s.DurationUS, "subject_box": r.episode.Repair.Box}})
		r.save(name+".json", m)
		want := "inside"
		if status == "confirmed" {
			want = "clipped"
		}
		require.Equal(r.T, want, m["measurement"].(editorial.M)["classification"])
	}
	assess("before", "confirmed")
	blocked := r.call("validate_stitch_project", replayMap{"project_id": id, "job_id": job})
	r.save("blocked.json", blocked)
	require.Equal(r.T, false, blocked["ready"])
	_, err := RunEditorial(r.ctx, r.d, &db.APIToken{UserID: r.u, Scopes: []string{"mcp:read", "mcp:write"}}, false, "respond_to_revision", editorial.Input{Project: id, Job: job, Key: "premature", Revision: snap.Revision, Note: int64(note["note_version"].(float64)), Reason: "Attempt to resubmit the unchanged crop"})
	require.ErrorContains(r.T, err, "framing")
	r.call("stitch_apply", replayMap{"project_id": id, "expected_revision": snap.Revision, "operation_key": "reframe", "summary": "Keep speaker visible through the lean", "operations": []replayMap{{"type": "set_segment_layout", "target_id": target, "layout": s.Layout}}})
	require.Equal(r.T, snap.Document.Captions, r.snapshot(id).Document.Captions)
	r.packageReplay(job, id, p.Title, p.ID)
	assess("after", "reviewed")
	r.samples(job, id, s.StartUS)
	r.call("respond_to_revision", replayMap{"project_id": id, "job_id": job, "expected_revision": r.snapshot(id).Revision, "operation_key": "respond", "expected_note_version": note["note_version"], "reason": "Restored the full movement, retained every caption and replaced the title and artwork."})
}

// TestEpisodeReplay reads only opt-in local fixtures. Each scenario has a
// separate new database. Never use the application's own DSN for replay.
func TestEpisodeReplay(t *testing.T) {
	path := os.Getenv("REWIND_REPLAY_SNAPSHOT")
	if path == "" {
		t.Skip("set REWIND_REPLAY_SNAPSHOT to a private read-only episode snapshot")
	}
	data, e := os.ReadFile(path)
	require.NoError(t, e)
	var ep replayEpisode
	require.NoError(t, json.Unmarshal(data, &ep))
	require.True(t, replayUUID(ep.Source).Valid)
	require.NotEmpty(t, ep.Projects)
	sort.SliceStable(ep.Projects, func(i, j int) bool { return ep.Projects[i].Parent == "" && ep.Projects[j].Parent != "" })
	var historical replayMap
	for _, mode := range []string{"Reconcile", "Assemble"} {
		t.Run(mode, func(t *testing.T) {
			cfg, e := pgxpool.ParseConfig(os.Getenv("REWIND_EDITORIAL_TEST_URL"))
			require.NoError(t, e)
			require.Equal(t, "rewind_test", cfg.ConnConfig.Database)
			require.Equal(t, "127.0.0.1", cfg.ConnConfig.Host)
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
			defer cancel()
			control, e := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
			require.NoError(t, e)
			defer control.Close(context.Background())
			cfg.ConnConfig.Database = "episode_replay_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			database := pgx.Identifier{cfg.ConnConfig.Database}.Sanitize()
			_, e = control.Exec(ctx, "CREATE DATABASE "+database)
			require.NoError(t, e)
			defer func() {
				_, err := control.Exec(context.Background(), "DROP DATABASE "+database)
				require.NoError(t, err)
			}()
			cfg.AfterConnect = func(_ context.Context, c *pgx.Conn) error {
				c.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
				return nil
			}
			pool, e := pgxpool.NewWithConfig(ctx, cfg)
			require.NoError(t, e)
			defer pool.Close()
			dbc := &db.DatabaseConnection{Pool: pool}
			require.NoError(t, dbc.Migrate(ctx))
			r := replayClient{T: t, d: dbc, ctx: ctx, episode: ep, u: replayUUID(uuid.NewString()), data: data, media: os.Getenv("REWIND_REPLAY_MEDIA"), artifacts: os.Getenv("REWIND_REPLAY_ART"), report: os.Getenv("REWIND_REPLAY_REPORT"), temp: t.TempDir()}
			t.Setenv("DOWNLOADS_DIR", r.media)
			t.Setenv("EXPORTS_DIR", r.temp)
			t.Setenv("SESSION_SECRET", uuid.NewString())
			r.loadSources()
			r.agent, e = LocalSession(ctx, dbc, r.u)
			require.NoError(t, e)
			defer r.agent.Close()
			if mode == "Reconcile" {
				historical = r.reconcile()
			} else {
				r.assemble(historical)
			}
		})
	}
}
