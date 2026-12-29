package creative

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

func init() {
	register("visual_reconcile", "Save an external job update. Pass id, expected_revision, state submitted|failed|complete, job_id. Failure needs reason. Completion needs media_id or archive video_id, optional name. Returns the saved job and a new take on completion.", true, visualReconcile)
}

// Generic edits and restoring an old storyboard must never release a reservation,
// replay a dispatch, change what was approved or erase a provider receipt.
func checkVisualRevision(prev, next map[string]Item, authorized string) error {
	for id, old := range prev {
		if old.Kind != "generation" || id == authorized || vstr(old.Data, "state") == "pending" {
			continue
		}
		if n := next[id]; n.Kind != old.Kind || !reflect.DeepEqual(old.Data, n.Data) || !slices.Equal(old.Refs, n.Refs) {
			return fmt.Errorf("cannot rewrite dispatched generation %q, reconcile its status or restore selected assets only", old.Name)
		}
	}
	for id, n := range next {
		if n.Kind != "generation" || id == authorized || vstr(n.Data, "state") == "pending" {
			continue
		}
		if prev[id].Kind != "generation" || vstr(prev[id].Data, "state") == "pending" {
			return errors.New("dispatch pending jobs through visual_dispatch")
		}
	}
	return nil
}

func visualReconcile(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	if vnum(a, "expected_revision") != float64(p.Revision) {
		return Result{}, ErrConflict
	}
	i := p.Items[vstr(a, "id")]
	provider := vstr(i.Data, "provider")
	if i.Kind != "generation" || (provider != "image" && provider != "video") || !slices.Contains([]string{"uncertain", "submitted"}, vstr(i.Data, "state")) {
		return Result{}, errors.New("choose a reserved external generation")
	}
	state := vstr(a, "state")
	job := vstr(a, "job_id")
	if prev := vstr(i.Data, "job_id"); prev != "" {
		if job != "" && job != prev {
			return Result{}, errors.New("submission ID differs from the recorded job")
		}
		job = prev
	}
	if len(job) > 256 || job == "" && state != "failed" {
		return Result{}, errors.New("enter the provider job ID")
	}
	if job != "" {
		for _, other := range p.Items {
			if other.ID != i.ID && other.Kind == "generation" && vstr(other.Data, "provider") == provider && vstr(other.Data, "model") == vstr(i.Data, "model") && vstr(other.Data, "job_id") == job {
				return Result{}, errors.New("this provider receipt belongs to another request")
			}
		}
	}
	i.Data = maps.Clone(i.Data)
	i.Data["state"], i.Data["job_id"] = state, job
	var take Item
	switch state {
	case "submitted":
		if vstr(p.Items[i.ID].Data, "state") == "submitted" {
			return Result{Value: map[string]any{"generation": i}}, nil
		}
	case "failed":
		reason := vstr(a, "reason")
		if reason == "" || len(reason) > 500 {
			return Result{}, errors.New("record how the failed outcome was confirmed")
		}
		i.Data["failure_reason"] = reason
	case "complete":
		id, vid := vstr(a, "media_id"), vstr(a, "video_id")
		if (id == "") == (vid == "") {
			return Result{}, errors.New("choose either a project media ID or an archive UUID")
		}
		if id != "" && p.Items[id].Kind != "media" {
			return Result{}, errors.New("choose an uploaded media item")
		}
		source := id
		if provider == "image" {
			if id == "" {
				return Result{}, errors.New("image handoffs require uploaded media")
			}
			if _, err := visualImage(ctx, s, p, id); err != nil {
				return Result{}, err
			}
		} else {
			archive := p
			if vid != "" {
				source = vid
				archive = Project{}
			}
			path, err := s.Source(ctx, archive, source)
			if err != nil {
				return Result{}, err
			}
			timed, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			stream, err := exec.CommandContext(timed, "ffprobe", "-v", "error", "-protocol_whitelist", "file,pipe", "-format_whitelist", "mov,matroska,webm,avi,mp4,3gp,3g2,mj2,mpeg,mpegts", "-select_streams", "v:0", "-show_entries", "stream=codec_type", "-of", "csv=p=0", path).Output()
			if err != nil || strings.TrimSpace(string(stream)) != "video" {
				return Result{}, errors.New("the selected output has no readable video stream")
			}
		}
		name := vstr(a, "name")
		if name == "" {
			name = i.Name
		}
		shot := vstr(i.Data, "shot_id")
		take = Item{ID: uuid.NewString(), Kind: "take", Name: name, Status: "draft", Refs: vadd([]string{i.ID, shot}, id), Data: map[string]any{"generation_id": i.ID, "shot_id": shot, "media_id": id, "video_id": vid}}
		i.Data["output_id"] = source
		i.Refs = vadd(i.Refs, id)
	default:
		return Result{}, errors.New("choose submitted, failed or complete")
	}
	put := []Item{i}
	out := map[string]any{"generation": i}
	if take.ID != "" {
		put = append(put, take)
		out["take"] = take
	}
	_, err := s.Apply(ctx, p.ID, Change{generationID: i.ID, ExpectedRevision: p.Revision, OperationKey: uuid.NewString(), Summary: "Reconcile " + i.ID + " as " + state, Put: put})
	return Result{Value: out}, err
}
