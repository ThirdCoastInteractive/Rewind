package creative

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCreativeChangeAndDependencies(t *testing.T) {
	a := Item{ID: "a", Name: "Task", Kind: "task", Refs: []string{"b"}, Data: map[string]any{}}
	b := Item{ID: "b", Name: "Dependency", Kind: "task", Status: "draft", Data: map[string]any{}}
	p, e := revise(Project{Name: "Test"}, Change{Put: []Item{a, b}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	if o := overview(p); len(o.Ready) != 1 || o.Ready[0] != "b" || len(o.Blocked) != 1 {
		t.Fatal(o)
	}
	if _, e = revise(p, Change{Delete: []string{"b"}}, nil); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	if _, e = revise(p, Change{ExpectedRevision: 1, Delete: []string{"b"}}, nil); e == nil {
		t.Fatal("missing ref accepted")
	}
	b.Refs = []string{"a"}
	if _, e = revise(p, Change{ExpectedRevision: 1, Put: []Item{b}}, nil); e == nil {
		t.Fatal("cycle")
	}
	if len(p.Items["b"].Refs) != 0 {
		t.Fatal("input mutated")
	}
	b.Refs = nil
	b.Status = "locked"
	next, e := revise(p, Change{ExpectedRevision: 1, Put: []Item{b}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = revise(next, Change{ExpectedRevision: 2}, &p); e == nil {
		t.Fatal("restored over lock")
	}
	b.Status = "approved"
	b.Name = "changed"
	if _, e = revise(next, Change{ExpectedRevision: 2, Put: []Item{b}}, nil); e == nil {
		t.Fatal("changed locked item")
	}
	b.Name = "Dependency"
	if _, e = revise(next, Change{ExpectedRevision: 2, Put: []Item{b}}, nil); e != nil {
		t.Fatal(e)
	}
}
func TestCreativeMediaAndBumpers(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("ffmpeg required")
	}
	ctx := t.Context()
	t.Setenv("EXPORTS_DIR", t.TempDir())
	s := Service{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, TenantID: db.OSSTenant()}
	raw, e := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "anoisesrc=duration=3:seed=1", "-f", "wav", "pipe:1").Output()
	if e != nil {
		t.Fatal(e)
	}
	key, e := s.SaveBlob(ctx, raw, "audio/wav")
	if e != nil {
		t.Fatal(e)
	}
	repeat, e := s.SaveBlob(ctx, raw, "audio/wav")
	if e != nil || key != repeat {
		t.Fatal(repeat, e)
	}
	p := Project{ID: "p", Name: "Test", Items: map[string]Item{"sound": {ID: "sound", Kind: "media", Name: "Noise", Data: map[string]any{"blob": key}}}}
	other := s
	other.UserID.Bytes = uuid.New()
	if _, e = other.Source(ctx, p, "sound"); e == nil {
		t.Fatal("cross-owner media access")
	}
	if _, e = s.SaveBlob(ctx, []byte("not an audio file"), "audio/wav"); e == nil {
		t.Fatal("accepted text")
	}
	if _, e = s.Run(ctx, "", "archive_media", nil, false); e == nil || !strings.Contains(e.Error(), "editing access") {
		t.Fatal(e)
	}
	arg := map[string]any{"source": "sound", "duration_us": 2e6, "length_us": .5e6}
	r, e := suggestCuts(ctx, s, p, arg)
	if e != nil || len(r.Value.([]passage)) == 0 {
		t.Fatal(r, e)
	}
	r, e = preview(ctx, s, p, arg)
	if e != nil || len(r.Media) < 1000 || r.MIME != "audio/mpeg" {
		t.Fatal(e)
	}
	arg["fit_us"] = 3e6
	r, e = extractCut(ctx, s, p, arg)
	if e != nil {
		t.Fatal(e)
	}
	i := r.Value.(Item)
	i.Status = "approved"
	i.Data["cooldown"] = 1.
	p.Items[i.ID] = i
	r, e = brandSelect(ctx, s, p, nil)
	if e != nil {
		t.Fatal(e)
	}
	record := r.Value.(map[string]any)["record"].(Item)
	p.Items[record.ID] = record
	if _, e = brandSelect(ctx, s, p, nil); e == nil {
		t.Fatal("cooldown ignored")
	}
}
func TestCreativeEndCard(t *testing.T) {
	data := map[string]any{"heading": []float64{.1, .1, .8, .2}, "video": []float64{.1, .4, .4, .5}, "subscribe": []float64{.6, .4, .3, .5}, "title": "Next", "animate": true}
	p := Project{Items: map[string]Item{"card": {Kind: "end_card", Name: "Card", Status: "approved", Data: data}}}
	d := stitch.Document{Width: 1280, Height: 720}
	if e := applyEndCard(p, "card", 1e6, 5e6, &d); e != nil || len(d.Overlays) != 7 {
		t.Fatal(e)
	}
	if d.Overlays[0].StartUS != 1e6 || d.Overlays[6].EndUS != 5e6 {
		t.Fatal("timing")
	}
	data["motion"] = "glitch"
	d.Overlays = nil
	if e := applyEndCard(p, "card", 1e6, 5e6, &d); e != nil || len(d.Overlays) != 7 {
		t.Fatal("glitch", e)
	}
	if d.Overlays[1].X <= d.Overlays[0].X || d.Overlays[2].X >= d.Overlays[0].X || d.Overlays[6].X != d.Overlays[0].X || d.Overlays[1].Opacity != 1 {
		t.Fatal("expected horizontal jumps, then a stable title")
	}
	data["heading"] = data["video"]
	if _, e := checkCard(context.Background(), Service{}, p, map[string]any{"id": "card"}); e == nil {
		t.Fatal("overlap")
	}
}
