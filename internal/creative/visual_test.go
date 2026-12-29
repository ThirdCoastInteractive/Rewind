package creative

import (
	"bytes"
	"context"
	"encoding/json"
	"image/jpeg"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/imagegen"
)

func visualTestProject() Project {
	p := Project{Revision: 3, ID: "project", Name: "Example", Items: map[string]Item{}}
	add := func(id, kind string, d map[string]any) {
		p.Items[id] = Item{ID: id, Kind: kind, Name: id, Status: "approved", Data: d}
	}
	add("lead", "character", map[string]any{"aliases": []string{"A. Example"}, "identity": "green eyes", "person_id": "38eb1c91-835a-43d7-9960-904f526a95e2"})
	add("other", "character", map[string]any{})
	add("suit", "skin", map[string]any{"character_id": "lead", "clothing": "suit", "accessories": "hat"})
	add("yawn", "expression", map[string]any{"character_id": "lead", "description": "very sleepy"})
	add("look", "style", map[string]any{"default": true, "palette": "indigo", "negative_prompt": "no fog"})
	add("scene", "shot", map[string]any{"duration_us": 1e6, "prompt": "Waiting for dawn", "cast": []map[string]any{{"character_id": "lead", "skin_id": "suit", "expression_id": "yawn", "accessories": "pipe"}}, "camera": "wide", "start_frame_id": "first"})
	add("first", "reference", map[string]any{"character_id": "lead"})
	add("profile", "reference", map[string]any{"character_id": "lead", "skin_id": "suit"})
	add("never", "reference", map[string]any{"character_id": "other"})
	p.Items["bad"] = Item{ID: "bad", Kind: "reference", Status: "rejected", Name: "bad", Data: map[string]any{"character_id": "lead"}}
	return p
}

func TestVisualCompile(t *testing.T) {
	p := visualTestProject()
	if err := validateVisual(p); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"shot_id": "scene"}
	run := func() map[string]any {
		r, err := visualCompile(t.Context(), Service{}, p, params)
		if err != nil {
			t.Fatal(err)
		}
		return r.Value.(map[string]any)
	}
	d := run()
	if !slices.Equal(d["reference_ids"].([]string), []string{"first", "profile"}) {
		t.Fatal(d)
	}
	for _, txt := range []string{"Waiting for dawn", "wide", "green eyes", "very sleepy", "indigo", "suit", "pipe"} {
		if !strings.Contains(d["prompt"].(string), txt) {
			t.Errorf("missing %q in %v", txt, d)
		}
	}
	if strings.Contains(d["prompt"].(string), "hat") || d["negative_prompt"] != "no fog" {
		t.Fatal(d)
	}
	hit, err := visualFind(t.Context(), Service{}, p, map[string]any{"q": "a. example", "kind": "skin"})
	if err != nil || len(hit.Value.([]Item)) != 1 {
		t.Fatalf("aliases %v %v", hit, err)
	}
	params["provider"] = "background"
	d = run()
	if len(d["reference_ids"].([]string)) != 0 || strings.Contains(d["prompt"].(string), "green eyes") || !strings.Contains(d["negative_prompt"].(string), imagegen.FixedNegative) {
		t.Fatal(d)
	}
	p.Items["suit"].Data["character_id"] = "other"
	if validateVisual(p) == nil {
		t.Error("accepted mismatched reference")
	}
	params["provider"] = "image"
	if _, err = visualCompile(t.Context(), Service{}, p, params); err == nil {
		t.Error("accepted mismatched skin")
	}
}

func TestVisualBudgetAndDependencies(t *testing.T) {
	p := visualTestProject()
	job := Item{ID: "job", Name: "Generation", Kind: "generation", Status: "approved", Data: map[string]any{"prompt": "still", "shot_id": "scene", "provider": "video", "state": "pending", "cost": 5}}
	p.Items[job.ID] = job
	if err := canDispatch(p, job); err != nil {
		t.Fatal(err)
	}
	job.Data["state"] = "uncertain"
	if canDispatch(p, job) == nil {
		t.Fatal("uncertain job cannot be resubmitted")
	}
	if validateVisual(p) == nil {
		t.Fatal("unbudgeted spend accepted")
	}
	budget := Item{ID: "budget", Kind: "generation_budget", Data: map[string]any{"credits": 10, "limit": 4}}
	p.Items[budget.ID] = budget
	if validateVisual(p) == nil {
		t.Fatal("spend cap exceeded")
	}
	budget.Data["limit"] = 10
	if err := validateVisual(p); err != nil {
		t.Fatal(err)
	}
	duplicate := job
	duplicate.ID = "second"
	duplicate.Data = maps.Clone(job.Data)
	p.Items[duplicate.ID] = duplicate
	if validateVisual(p) == nil {
		t.Fatal("duplicate uncertain request accepted")
	}
	duplicate.Data["state"] = "pending"
	budget.Data["paused"] = true
	if canDispatch(p, duplicate) == nil {
		t.Fatal("paused dispatch allowed")
	}
	budget.Data["paused"] = false
	duplicate.Data["dependencies"] = []string{job.ID}
	if canDispatch(p, duplicate) == nil {
		t.Fatal("unfinished dependency allowed")
	}
	job.Data["state"] = "complete"
	if err := canDispatch(p, duplicate); err != nil {
		t.Fatal(err)
	}
}

func TestVisualIssueTiming(t *testing.T) {
	raw := append(bytes.Repeat([]byte{62}, sampleSize*5), bytes.Repeat([]byte{185}, sampleSize)...)
	issues := visualIssues(raw, bytes.Repeat([]byte{170}, sampleSize), 5000000)
	if len(issues) != 3 || issues[0].Kind != "reference_drift" || issues[1].Kind != "freeze" || issues[1].At != 5000000 || issues[2].At != 6250000 {
		t.Fatalf("unexpected cues %#v", issues)
	}
}

func TestVisualIndexedCrops(t *testing.T) {
	raw, _ := json.Marshal(map[string]float64{"x1": 0, "x2": 40, "y1": 30, "y2": 90})
	row := &db.ListVideoFacesRow{Box: raw, Width: 100, Height: 100}
	crop := visualFaceCrop(row)
	if !slices.Equal(crop, []float64{0, 0, .53, 1}) {
		t.Fatalf("edge crop %v", crop)
	}
	row.Width = 0
	if visualFaceCrop(row) != nil {
		t.Fatal("accepted invalid frame")
	}
}

func TestVisualProviderOwnershipAndValidation(t *testing.T) {
	p := visualTestProject()
	s := Service{UserID: pgtype.UUID{Valid: true}}
	shot := p.Items["scene"]
	job := Item{ID: "job", Kind: "generation", Name: "Test", Status: "approved", Data: map[string]any{"shot_id": shot.ID, "prompt": "hello", "provider": "background", "state": "pending", "cost": "500"}}
	p.Items[job.ID] = job
	if err := validateVisual(p); err == nil {
		t.Fatal("string credit field bypassed validation")
	}
	job.Data["cost"] = 0
	job.Data["reference_ids"] = []string{"first"}
	if _, err := visualDispatch(t.Context(), s, p, map[string]any{"id": job.ID, "expected_revision": p.Revision}); err != imagegen.ErrPhoto {
		t.Fatalf("local image input: %v", err)
	}
	row := &db.MlJob{}
	row.Checkpoint, _ = json.Marshal(map[string]any{"owner_id": "other"})
	if _, err := visualJobStatus(s, job, row); err == nil {
		t.Fatal("foreign job visible")
	}
	row.Checkpoint, _ = json.Marshal(map[string]any{"owner_id": s.UserID.String(), "library_version_id": "result"})
	r, err := visualJobStatus(s, job, row)
	if err != nil {
		t.Fatal(err)
	}
	if d := r.Value.(Item).Data; d["state"] != "complete" || d["library_version_id"] != "result" || job.Data["state"] != "pending" {
		t.Fatalf("state %v", d)
	}
}

func TestVisualCaptureLineupAndInspection(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip(err)
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	t.Setenv("EXPORTS_DIR", dir)
	ctx := context.Background()
	path := filepath.Join(dir, "sample.mp4")
	if out, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "color=c=red:size=320x180:duration=2:rate=24", "-f", "lavfi", "-i", "anullsrc=r=48000", "-t", "2", "-c:a", "aac", "-c:v", "mpeg4", path).CombinedOutput(); err != nil {
		t.Fatalf("test source %v %s", err, out)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{UserID: pgtype.UUID{Valid: true}, TenantID: pgtype.UUID{Valid: true}}
	blob, err := s.SaveBlob(ctx, raw, "video/mp4")
	if err != nil {
		t.Fatal(err)
	}
	p := visualTestProject()
	p.Items["source"] = Item{ID: "source", Name: "Test", Kind: "media", Data: map[string]any{"blob": blob, "mime": "video/mp4"}}
	a := map[string]any{"source_id": "source", "at_us": 250000, "crop": []float64{0.25, 0.1, 0.5, 0.8}, "character_id": "lead"}
	r, err := visualCapture(ctx, s, p, a)
	if err != nil {
		t.Fatal(err)
	}
	pic := r.Value.(Item)
	p.Items[pic.ID] = pic
	if !slices.Equal(pic.Refs, []string{"source", "lead"}) || pic.Data["actual_us"] != int64(250000) {
		t.Fatalf("provenance %#v", pic)
	}
	data, err := visualImage(ctx, s, p, pic.ID)
	if err != nil {
		t.Fatal(err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != 160 || config.Height != 144 {
		t.Fatalf("crop %v %v", config, err)
	}
	a["crop"] = []float64{0.9, 0, 0.5, 1}
	if _, err := visualCapture(ctx, s, p, a); err == nil {
		t.Fatal("out of range crop allowed")
	}
	sheet := map[string]any{"reference_ids": []string{pic.ID}, "heights": map[string]any{pic.ID: 1.2}}
	if _, err := visualLineup(ctx, s, p, sheet); err != nil {
		t.Fatal(err)
	}
	result, err := visualInspect(ctx, s, p, map[string]any{"source_id": "source", "aspect": 1.0, "reference_id": pic.ID})
	if err != nil {
		t.Fatal(err)
	}
	report := result.Value.(map[string]any)
	if len(result.Media) == 0 || report["has_audio"] != true || len(report["issues"].([]visualIssue)) < 2 {
		t.Errorf("unexpected report %v", report)
	}
	p.Items["take"] = Item{ID: "take", Kind: "take", Name: "First", Data: map[string]any{"media_id": "source", "shot_id": "scene"}}
	sound, err := visualSound(ctx, s, p, map[string]any{"take_id": "take"})
	if err != nil {
		t.Fatal(err)
	}
	mix := sound.Value.(map[string]any)["mix"].(Item)
	clip := mix.Data["clips"].([]audioClip)[0]
	if mix.Kind != "audio_mix" || clip.Source != "source" || clip.Duration < 950000 || clip.Duration > 1e6 {
		t.Fatalf("mix %v", mix)
	}
}

func TestVisualShowContextAndHistory(t *testing.T) {
	p := visualTestProject()
	p.Items["rule"] = Item{Kind: "preference", ID: "rule", Name: "Grade", Status: "approved", Data: map[string]any{"text": "Blue shadows"}}
	p.Items["story"] = Item{Kind: "lore", ID: "story", Name: "Location", Status: "locked", Data: map[string]any{"text": "Old river bridge", "show": "Travel"}}
	p.Items["other_show"] = Item{Kind: "preference", ID: "other_show", Name: "News", Status: "approved", Data: map[string]any{"text": "Red logo", "show": "News"}}
	r, err := visualCompile(t.Context(), Service{}, p, map[string]any{"shot_id": "scene", "show": "Travel"})
	if err != nil {
		t.Fatal(err)
	}
	d := r.Value.(map[string]any)
	prompt := vstr(d, "prompt")
	if !strings.Contains(prompt, "Blue shadows") || !strings.Contains(prompt, "Old river bridge") || strings.Contains(prompt, "Red logo") {
		t.Fatal(prompt)
	}
	job := Item{Kind: "generation", ID: "run", Status: "approved", Name: "Run", Data: d}
	p.Items["run"] = job
	reserved := job
	reserved.Data = maps.Clone(d)
	reserved.Data["state"] = "uncertain"
	cmd := Change{ExpectedRevision: p.Revision, Put: []Item{reserved}}
	if _, err = revise(p, cmd, nil); err == nil {
		t.Fatal("manual reservation allowed")
	}
	cmd.generationID = "run"
	next, err := revise(p, cmd, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = revise(next, Change{ExpectedRevision: next.Revision}, &p); err == nil {
		t.Fatal("restore released the reservation")
	}
	if _, err = revise(next, Change{ExpectedRevision: next.Revision, Delete: []string{"run"}}, nil); err == nil {
		t.Fatal("delete released the reservation")
	}
	if _, err = visualReconcile(t.Context(), Service{}, next, map[string]any{"expected_revision": next.Revision, "id": "run", "state": "failed"}); err == nil {
		t.Fatal("failure without evidence")
	}
	if _, err = visualReconcile(t.Context(), Service{}, next, map[string]any{"expected_revision": p.Revision, "id": "run", "state": "submitted", "job_id": "job"}); err != ErrConflict {
		t.Fatalf("stale reconciliation %v", err)
	}
}
