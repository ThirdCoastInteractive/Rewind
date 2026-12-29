package editorial

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

// Use a dedicated, migrated disposable database. No default application DSN.
func editorialFixture(t *testing.T) (*Service, Actor, string) {
	t.Helper()
	url := os.Getenv("REWIND_EDITORIAL_TEST_URL")
	if url == "" {
		t.Skip("set REWIND_EDITORIAL_TEST_URL to a disposable migrated test database")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AfterConnect = func(_ context.Context, c *pgx.Conn) error {
		c.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var uid, vid string
	err = pool.QueryRow(ctx, `WITH n AS (SELECT gen_random_uuid() as id)
 INSERT INTO users(id,user_name,password,email,role,enabled) SELECT id,'ed'||left(id::text,10),'fixture',id::text||'@example.test','admin',true FROM n RETURNING id::text`).Scan(&uid)
	if err != nil {
		t.Fatal(err)
	}
	err = pool.QueryRow(ctx, `INSERT INTO videos(src,archived_by,title,duration_seconds) VALUES('fixture:'||gen_random_uuid()::text,$1,'Ben Avery • December 10 • Full episode',5400) RETURNING id::text`, id(uid)).Scan(&vid)
	if err != nil {
		t.Fatal(err)
	}
	return &Service{DB: &db.DatabaseConnection{Pool: pool}}, Actor{User: id(uid), Identity: "human:" + uid, Human: true, Write: true, Profiles: true}, vid
}
func TestEpisodeAssignment(t *testing.T) {
	svc, a, v := editorialFixture(t)
	ctx := t.Context()
	agent := Actor{User: a.User, Identity: "token:editor", Write: true, CreatedBy: "kino-clipper"}
	read := agent
	read.Write = false
	call := func(actor Actor, op string, x Input) M {
		t.Helper()
		out, e := svc.Run(ctx, actor, op, x)
		if e != nil {
			t.Fatalf("%s %v", op, e)
		}
		return out
	}
	profile := Input{Scope: "preset", Target: v, Values: M{"seconds_min": float64(80)}, Key: "preset"}
	if _, e := svc.Run(ctx, agent, "update_clipping_profile", profile); !errors.Is(e, Denied) {
		t.Fatal(e)
	}
	call(a, "update_clipping_profile", profile)
	x := Input{Key: "start", Video: v, Preset: v}
	if _, e := svc.Run(ctx, read, "create_clipping_job", x); !errors.Is(e, Denied) {
		t.Fatal(e)
	}
	job := call(agent, "create_clipping_job", x)
	if job["created_by"] != "kino-clipper" {
		t.Fatalf("assignment attribution %v", job["created_by"])
	}
	jid := str(job["id"])
	if str(call(agent, "create_clipping_job", x)["id"]) != jid {
		t.Fatal("duplicated job")
	}
	x.Title = "different"
	if _, e := svc.Run(ctx, agent, "create_clipping_job", x); !errors.Is(e, Conflict) {
		t.Fatal(e)
	}
	profile.Key = "second"
	profile.Revision = 1
	profile.Values["seconds_min"] = float64(85)
	call(a, "update_clipping_profile", profile)
	if call(agent, "get_clipping_profile", Input{Job: jid})["values"].(M)["seconds_min"] != float64(80) {
		t.Fatal("snapshot changed")
	}
	profile.Key = "undo"
	profile.Revision = 2
	profile.Restore = 1
	call(a, "restore_profile_revision", profile)
	task := job["tasks"].([]M)[0]
	claim := Input{Job: jid, Task: str(task["id"]), Revision: 1, Key: "claim"}
	type result struct {
		who Actor
		err error
	}
	results := make(chan result, 2)
	for _, who := range []Actor{a, agent} {
		go func() { _, e := svc.Run(ctx, who, "claim_clipping_task", claim); results <- result{who, e} }()
	}
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, Conflict) {
		t.Fatal(winner.err, loser.err)
	}
	claim.Key = "progress"
	claim.Revision = 2
	claim.Checkpoint = M{"position": 23}
	call(winner.who, "checkpoint_clipping_task", claim)
	if _, e := svc.DB.Exec(ctx, "UPDATE editorial_tasks SET lease_until=now()-interval '2 minutes' WHERE id=$1", id(claim.Task)); e != nil {
		t.Fatal(e)
	}
	claim.Key = "recover"
	claim.Revision = 3
	if call(loser.who, "claim_clipping_task", claim)["checkpoint"].(M)["position"] != float64(23) {
		t.Fatal("checkpoint lost")
	}
	clips := []Candidate{{Title: "The argument and its aftermath", Format: "longform", Ranges: []Range{{Video: v, Start: 0, End: 1800e6}}}}
	for i := range 10 {
		start := int64(i) * 140e6
		clips = append(clips, Candidate{Title: fmt.Sprintf("Reaction %d", i), Format: "shortform", Ranges: []Range{{Video: v, Start: start, End: start + 110e6}}, Evidence: M{"commentary": true}})
	}
	saved := call(agent, "save_clip_candidates", Input{Job: jid, Key: "candidates", Candidates: clips})["items"].([]M)
	if len(saved) != 11 || len(saved[1]["overlaps"].([]M)) != 1 {
		t.Fatal("missing candidate or overlap")
	}
	for _, op := range []string{"list_clipping_jobs", "get_clipping_job", "get_clipping_job_tasks", "get_episode_coverage", "get_pending_revisions", "get_approved_examples", "list_editorial_candidates", "get_editorial_feedback", "get_profile_history", "list_clipping_profiles"} {
		call(read, op, Input{Video: v, Job: jid})
	}
}
func TestHalfOpen(t *testing.T) {
	long := []Interval{{3, 10}, {10, 13}}
	short := []Interval{{6, 8}, {6, 12}}
	got := measure(20, long, short, []Interval{{11, 15}}, append(long, union(20, short)...))
	if got["unique_us"] != int64(8) || !reflect.DeepEqual(got["uncovered"], []Interval{{0, 3}, {15, 20}}) || !reflect.DeepEqual(got["repeated"], []Interval{{6, 12}}) {
		t.Fatal(got)
	}
}
func TestImmutableRules(t *testing.T) {
	for _, m := range []M{{"seconds_min": 80.0, "seconds_max": 60.0}, {"automatic_publication": true}, {"human_review": false}, {"shorts_min": -1.0}, {"commentary": "false"}} {
		if preferences(m) == nil {
			t.Errorf("accepted invalid preference %v", m)
		}
	}
}

func TestAssignmentSourceMix(t *testing.T) {
	svc, actor, first := editorialFixture(t)
	ctx := t.Context()
	episodes := []string{first}
	for _, source := range []struct {
		title    string
		duration int
	}{{"Gaming highlights", 2100}, {"Interview • panel of four", 2880}, {"Critical watch-along", 1600}, {"Brief update without captions", 42}} {
		var video string
		e := svc.DB.QueryRow(ctx, "INSERT INTO videos(title,duration_seconds,archived_by,src) VALUES($1,$2,$3,gen_random_uuid()::text) RETURNING id::text", source.title, source.duration, actor.User).Scan(&video)
		if e != nil {
			t.Fatal(e)
		}
		episodes = append(episodes, video)
	}
	run := func(op string, in Input) M {
		t.Helper()
		m, e := svc.Run(ctx, actor, op, in)
		if e != nil {
			t.Fatal(op, e)
		}
		return m
	}
	j := run("create_clipping_job", Input{Key: "multisource", Videos: episodes, Formats: []string{"compilation", "shortform"}})
	jid := str(j["id"])
	video := episodes[4]
	gap := run("get_coverage_gap_context", Input{Video: video, Ranges: []Range{{Start: 0, End: 42e6}}})
	if gap["transcript_status"] != "unchecked" || gap["frames_status"] != "unchecked" {
		t.Fatalf("missing observations passed: %v", gap)
	}
	in := Input{Job: jid, Key: "mix", Candidates: []Candidate{
		{Title: "A surprising comparison", Format: "compilation", Ranges: []Range{{Video: episodes[1], Start: 0, End: 120e6}, {Video: episodes[2], Start: 20e6, End: 75e6}, {Video: episodes[3], Start: 10e6, End: 100e6}}, Evidence: M{"speakers": []string{"host", "guest", "panelist"}, "commentary": true, "callbacks": []string{"first round"}}},
		{Title: "A short stream", Format: "shortform", Ranges: []Range{{Video: video, Start: 0, End: 42e6}}}}}
	run("update_clipping_job", Input{Job: jid, Status: "paused", Reason: "Waiting for a source", Revision: 1, Key: "pause"})
	if _, e := svc.Run(ctx, actor, "save_clip_candidates", in); !errors.Is(e, Conflict) {
		t.Fatal("wrote to paused job", e)
	}
	run("update_clipping_job", Input{Job: jid, Status: "active", Revision: 2, Key: "resume"})
	items := run("save_clip_candidates", in)["items"].([]M)
	if len(items) != 2 || items[0]["duration_us"] != int64(265e6) || items[1]["duration_us"] != int64(42e6) {
		t.Fatal(items)
	}
	in.Key = "invalid"
	in.Candidates[1].Ranges[0].End = 75e6
	if _, e := svc.Run(ctx, actor, "save_clip_candidates", in); e == nil {
		t.Fatal("accepted interval beyond recording")
	}
	if len(run("list_editorial_candidates", Input{Job: jid})["items"].([]M)) != 2 {
		t.Fatal("failed batch partially committed")
	}
}
