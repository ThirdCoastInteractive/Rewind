package editorial

import (
	"reflect"
	"testing"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCoverageFrozenNestedAndSelectedJob(t *testing.T) {
	svc, a, v := editorialFixture(t)
	ctx := t.Context()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	video := func(key string, start, length int64) stitch.Segment {
		return stitch.Segment{Type: "video", ID: key, VideoID: v, DurationUS: length, SourceInUS: start}
	}
	doc := func(s stitch.Segment) stitch.Document {
		return stitch.Document{Version: 1, FPS: 30, Width: 1920, Height: 1080, Title: "Coverage test", Segments: []stitch.Segment{s}}
	}
	add := func(d stitch.Document, parent string) string {
		t.Helper()
		var p string
		check(svc.DB.QueryRow(ctx, "INSERT INTO stitch_projects(created_by,title,editor_enabled,revision,document,parent_project_id) VALUES($1,$2,true,1,$3,$4) RETURNING id::text", a.User, d.Title, data(d), id(parent)).Scan(&p))
		return p
	}
	old := doc(video("sped", 20e6, 20e6))
	old.Segments[0].Speed = 2
	var export string
	check(svc.DB.QueryRow(ctx, "INSERT INTO stitch_jobs(created_by,document_snapshot,status) VALUES($1,$2,'ready') RETURNING id::text", a.User, data(M{"document": old, "options": M{"scope": "range", "start_us": int64(3e6), "end_us": int64(18e6)}})).Scan(&export))
	parent := doc(video("story", 10e6, 20e6))
	parent.Segments = append(parent.Segments, stitch.Segment{ID: "nested", Type: "stitch", ExportJobID: export, StartUS: 20e6, SourceInUS: 2e6, DurationUS: 10e6})
	parent.Tracks = []stitch.Track{{ID: "overlay", Kind: "video", Clips: []stitch.TrackClip{{ID: "extra", VideoID: v, SourceInUS: 70e6, DurationUS: 10e6}}}}
	p := add(parent, "")
	short := doc(video("teaser", 15e6, 10e6))
	short.Height = 1920
	short.Width = 1080
	q := add(short, p)
	other := add(doc(video("other", 90e6, 10e6)), "")
	run := func(op string, in Input) M { t.Helper(); out, e := svc.Run(ctx, a, op, in); check(e); return out }
	jid := str(run("create_clipping_job", Input{Video: v, Projects: []string{p, q}, Key: "job"})["id"])
	report := run("get_episode_coverage", Input{Video: v, Job: jid})
	if len(report["projects"].([]M)) != 2 || report["partial"] != false || report["unique_us"] != int64(50e6) || report["shortform_us"] != int64(10e6) || report["repeated_us"] != int64(10e6) {
		t.Fatal(report)
	}
	if !reflect.DeepEqual(report["teaser_reuse"], []Interval{{15e6, 25e6}}) || !reflect.DeepEqual(report["uncovered"], []Interval{{0, 10e6}, {50e6, 70e6}, {80e6, 5400e6}}) {
		t.Fatal(report)
	}
	compared := run("compare_episode_coverage", Input{Video: v, Projects: []string{other}, Compare: []string{p}})
	if compared["delta_us"] != int64(-40e6) || !reflect.DeepEqual(compared["added"], []Interval{{90e6, 100e6}}) || len(compared["projects"].([]M)) != 1 {
		t.Fatal(compared)
	}
}
