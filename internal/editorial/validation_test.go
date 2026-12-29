package editorial

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestReviewReadinessWarnings(t *testing.T) {
	v := stitch.ReviewReport{Title: "Review", Portrait: true, Duration: 35e6, Ready: true}
	v.Add("captions", "warning", "warning", "project", nil, "")
	applyPreferences(&v, M{"captions": false})
	if !v.Ready || len(v.Checks) != 2 || v.Checks[0].Code != "preferred_duration" {
		t.Fatalf("%+v", v)
	}
	v.Add("framing", "unchecked", "info", "project", nil, "")
	if !v.Ready {
		t.Fatal("a missing observation incorrectly blocked review")
	}
	v.Add("caption_timing", "failed", "error", "caption", nil, "")
	if v.Ready {
		t.Fatal("invalid timing didn't block review")
	}
}

func TestRevisionedEditAndReview(t *testing.T) {
	svc, a, video := editorialFixture(t)
	ctx := t.Context()
	fail := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "source.mp4")
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("ffmpeg required for media integration")
	}
	log, e := exec.CommandContext(ctx, ff, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=5:d=40", "-c:v", "mpeg4", file).CombinedOutput()
	if e != nil {
		t.Fatalf("ffmpeg: %v %s", e, log)
	}
	_, e = svc.DB.Exec(ctx, "UPDATE videos SET video_path=$2,duration_seconds=40 WHERE id=$1", id(video), file)
	fail(e)
	d := stitch.Document{Version: 1, Width: 1920, Height: 1080, FPS: 30, Title: "Long commentary", Segments: []stitch.Segment{{Type: "video", ID: "story", VideoID: video, SourceInUS: 3e6, DurationUS: 30e6}}, Captions: []stitch.Caption{{ID: "cap", SegmentID: "story", Text: "A turn", StartUS: 2e6, EndUS: 3e6}}}
	chapters := []stitch.YouTubeChapter{{Title: "Setup"}, {Title: "Reaction", StartSeconds: 10}, {Title: "Payoff", StartSeconds: 20}}
	var p string
	e = svc.DB.QueryRow(ctx, "INSERT INTO stitch_projects(created_by,title,document,editor_enabled,revision,youtube_chapters) VALUES($1,$2,$3,true,1,$4) RETURNING id::text", a.User, d.Title, data(d), data(chapters)).Scan(&p)
	fail(e)
	run := func(op string, x Input) M {
		t.Helper()
		out, e := svc.Run(ctx, a, op, x)
		if e != nil {
			t.Fatalf("%s: %v", op, e)
		}
		return out
	}
	in := Input{Project: p, Revision: 1, Ranges: []Range{{Role: "story", Video: video, Start: 1e6, End: 35e6}}}
	preview := run("preview_edit_changes", in)
	in.Key = "extend"
	in.Options = M{"preview_hash": "wrong"}
	if _, e = svc.Run(ctx, a, "extend_stitch_project", in); e == nil {
		t.Fatal("accepted stale preview")
	}
	in.Options["preview_hash"] = preview["preview_hash"]
	saved := run("extend_stitch_project", in)
	if str(saved["revision"]) != "2" {
		t.Fatal(saved)
	}
	run("extend_stitch_project", in)
	in.Key = "again"
	if _, e = svc.Run(ctx, a, "extend_stitch_project", in); !errors.Is(e, Conflict) {
		t.Fatal(e)
	}
	st := stitch.NewStore(svc.DB)
	check := func(offset float64) {
		t.Helper()
		s, err := st.ReadSnapshot(ctx, a.User, id(p))
		fail(err)
		if s.Chapters[1].StartSeconds != 10+offset || s.Document.Captions[0].StartUS != 2e6+int64(offset*1e6) {
			t.Fatal(s)
		}
	}
	check(2)
	diff := run("compare_episode_coverage", Input{Video: video, Projects: []string{p}, Revisions: map[string]int64{p: 1}})
	if diff["delta_us"] != int64(4e6) || len(diff["added"].([]Interval)) != 2 {
		t.Fatal(diff)
	}
	actor := stitch.Actor{Kind: "human", ID: a.Identity}
	_, e = st.Undo(ctx, a.User, id(p), 2, "undo", actor, "Undo extension")
	fail(e)
	check(0)
	_, e = st.Redo(ctx, a.User, id(p), 3, "redo", actor, "Redo extension")
	fail(e)
	check(2)
	q := svc.DB.Queries(ctx)
	if _, e = stitch.ApplyReview(ctx, q, id(p), a.User, stitch.ActionMarkReview); !errors.Is(e, stitch.ErrReviewNeedsThumbnail) {
		t.Fatalf("direct gate: %v", e)
	}
	var img bytes.Buffer
	fail(png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 1280, 720))))
	asset, e := st.AddAsset(ctx, a.User, id(p), &img, "cover.png", dir)
	fail(e)
	var thumb string
	e = svc.DB.QueryRow(ctx, "INSERT INTO stitch_thumbnails(project_id,size_preset,spec,status,asset_id,author_kind,author_id,last_editor_kind) VALUES($1,'yt','{}','rendered',$2,'human',$3,'human') RETURNING id::text", id(p), asset.ID, a.User).Scan(&thumb)
	fail(e)
	alternative := Input{Project: p, Revision: 4, Title: "What stopped the argument?", Options: M{"variant": "B", "rev": 1, "thumbnail_id": thumb}, Key: "alternative"}
	run("select_project_packaging", alternative)
	alternative.Key = "stale alternative"
	if _, e = svc.Run(ctx, a, "select_project_packaging", alternative); !errors.Is(e, Conflict) {
		t.Fatal(e)
	}
	unchanged, e := st.ReadSnapshot(ctx, a.User, id(p))
	fail(e)
	if unchanged.Document.Title != d.Title || unchanged.Revision != 5 {
		t.Fatal(unchanged)
	}
	packageIn := Input{Project: p, Revision: 5, Title: "The room went quiet", Options: M{"variant": "A", "rev": 1, "thumbnail_id": thumb}, Key: "package"}
	out := run("select_project_packaging", packageIn)
	if str(out["revision"]) != "6" {
		t.Fatal(out)
	}
	_, e = svc.DB.Exec(ctx, `INSERT INTO stitch_jobs(created_by,project_id,project_revision,status,file_path,censor_result) VALUES($1,$2,6,'ready',$3,'{"status":"ok","failed_words":["missed"]}')`, a.User, id(p), file)
	fail(e)
	if _, e = stitch.ApplyReview(ctx, q, id(p), a.User, stitch.ActionMarkReview); e == nil {
		t.Fatal("failed censor timing bypassed direct review")
	}
	_, e = svc.DB.Exec(ctx, `UPDATE stitch_jobs SET censor_result='{"status":"ok","failed_words":[]}' WHERE project_id=$1`, id(p))
	fail(e)
	review := Input{Projects: []string{p}, Revisions: map[string]int64{p: 6}}
	if out = run("prepare_review_batch", review); out["ready"] != true {
		t.Fatal(out)
	}
	review.Key = "submit"
	if out = run("submit_review_batch", review); len(out["submitted"].([]string)) != 1 {
		t.Fatal(out)
	}
	_, e = stitch.LeaveReviewNote(ctx, q, id(p), a.User, "Restore the commentary")
	fail(e)
	out = run("get_pending_revisions", Input{Project: p})
	if len(out["items"].([]M)) == 0 {
		t.Fatal(out)
	}
	if _, e = stitch.ApplyReview(ctx, q, id(p), a.User, stitch.ActionMarkReview); e == nil {
		t.Fatal("direct submission bypassed required feedback")
	}
	_, e = stitch.ResubmitReviewWithResponse(ctx, q, id(p), a.User, "The revised edit includes context.", 1, 6)
	fail(e)
	out = run("get_editorial_feedback", Input{Project: p})
	if items := out["items"].([]M); len(items) != 1 || items[0]["state"] != "responded" || items[0]["author_id"] != a.User.String() {
		t.Fatal(out)
	}
	fail(os.WriteFile(asset.Path, []byte("broken"), 0600))
	if _, e = stitch.ApplyReview(ctx, q, id(p), a.User, stitch.ActionMarkUpload); !errors.Is(e, stitch.ErrReviewNeedsThumbnail) {
		t.Fatalf("corrupted cover gate: %v", e)
	}
	assignment := run("create_clipping_job", Input{Video: video, Projects: []string{p}, Key: "reconcile"})
	end := Input{Job: str(assignment["id"]), Key: "finish", Revision: 1}
	if _, e = svc.Run(ctx, a, "complete_clipping_job", end); e == nil {
		t.Fatal("closed before review")
	}
	_, e = stitch.DropReview(ctx, q, id(p), a.User)
	fail(e)
	if run("complete_clipping_job", end)["status"] != "complete" {
		t.Fatal("unable to close a dropped assignment")
	}
	if _, e = svc.Run(ctx, a, "select_project_packaging", Input{Project: p, Revision: 6, Key: "closed", Title: packageIn.Title, Options: packageIn.Options}); e == nil {
		t.Fatal("closed project edited")
	}
}
