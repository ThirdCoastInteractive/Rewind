package creative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/imagegen"
)

func init() {
	register("visual_compile", "Prepare generation data from shot_id. Optional provider (video, image, background, clipart), model, seed, width, height. Includes inherited direction and approved reference IDs. Background and clipart use local SDXL without cast or photos.", false, visualCompile)
	register("visual_dispatch", "Save a reservation for approved generation id at expected_revision. Submit local SDXL atomically or return a manual provider handoff. Never calls an external generator. Check local status using visual_poll.", true, visualDispatch)
	register("visual_poll", "Check and save submitted local generation status without resubmitting. Pass id, expected_revision. Returns the generation with library_version_id when ready.", true, visualPoll)
}

func visualCompile(_ context.Context, _ Service, p Project, a map[string]any) (Result, error) {
	shot := p.Items[vstr(a, "shot_id")]
	if shot.Kind != "shot" {
		return Result{}, errors.New("select a storyboard shot")
	}
	provider := vstr(a, "provider")
	if provider == "" {
		provider = "video"
	}
	local := provider == "background" || provider == "clipart"
	if !local && provider != "video" && provider != "image" {
		return Result{}, errors.New("unknown generation provider")
	}
	directions := []string{}
	negative := []string{}
	refs := []string{}
	sources := []string{shot.ID}
	cast := vlist[map[string]any](shot.Data["cast"])
	entities := map[string]bool{}
	styleID := vstr(shot.Data, "style_id")
	if styleID == "" {
		for _, i := range p.Items {
			if i.Kind == "style" && i.Data["default"] == true && vapproved(i) {
				styleID = i.ID
				break
			}
		}
	}
	addFields := func(data map[string]any, fields ...string) {
		for _, f := range fields {
			if v := vstr(data, f); v != "" {
				directions = append(directions, strings.ReplaceAll(f, "_", " ")+": "+v)
			}
		}
	}
	addEntity := func(id, kind string) error {
		if id == "" {
			return nil
		}
		i := p.Items[id]
		if i.Kind != kind || i.Status == "rejected" || i.Status == "superseded" {
			return fmt.Errorf("check %s %q on %s", kind, id, shot.Name)
		}
		sources = vadd(sources, id)
		entities[id] = true
		directions = append(directions, kind+": "+i.Name)
		addFields(i.Data, "description", "identity", "palette", "lighting", "linework", "composition", "movement", "mannerisms")
		if n := vstr(i.Data, "negative_prompt"); n != "" {
			negative = append(negative, n)
		}
		for _, r := range vlist[string](i.Data["reference_ids"]) {
			if vapproved(p.Items[r]) {
				refs = vadd(refs, r)
			}
		}
		return nil
	}
	if err := addEntity(styleID, "style"); err != nil {
		return Result{}, err
	}
	if err := addEntity(vstr(shot.Data, "location_id"), "location"); err != nil {
		return Result{}, err
	}
	for _, id := range vlist[string](shot.Data["prop_ids"]) {
		if err := addEntity(id, "prop"); err != nil {
			return Result{}, err
		}
	}
	if !local {
		for _, member := range cast {
			cid := vstr(member, "character_id")
			if cid == "" {
				return Result{}, errors.New("cast needs a character")
			}
			for _, k := range []string{"character", "skin", "expression"} {
				id := vstr(member, k+"_id")
				if err := addEntity(id, k); err != nil {
					return Result{}, err
				}
				if k != "character" && id != "" && vstr(p.Items[id].Data, "character_id") != cid {
					return Result{}, fmt.Errorf("%s belongs to a different character", k)
				}
			}
			for _, k := range []string{"clothing", "makeup", "accessories"} {
				v := vstr(member, k)
				if v == "" {
					v = vstr(p.Items[vstr(member, "skin_id")].Data, k)
				}
				if v != "" {
					directions = append(directions, k+": "+v)
				}
			}
			addFields(member, "position", "pose", "blocking", "performance")
		}
	}
	addFields(shot.Data, "scene", "camera", "lens", "framing", "lighting", "palette")
	if provider == "video" {
		addFields(shot.Data, "start_description", "end_description", "movement", "direction", "speed", "intensity", "environment", "dialogue", "narration", "lyrics", "lip_sync", "transition_in", "transition_out", "music", "sfx", "sound_effects")
	}
	show := vstr(a, "show")
	if show == "" {
		show = vstr(shot.Data, "show")
	}
	// Project preferences are inherited. Restrict lore to linked sources or
	// a matching show/person so unrelated episode notes never enter a prompt.
	people := map[string]bool{}
	if !local {
		for _, m := range cast {
			if id := vstr(p.Items[vstr(m, "character_id")].Data, "person_id"); id != "" {
				people[id] = true
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(p.Items)) {
		note := p.Items[id]
		if !vapproved(note) || (note.Kind != "preference" && note.Kind != "lore") {
			continue
		}
		target, person, text := vstr(note.Data, "show"), vstr(note.Data, "person_id"), vstr(note.Data, "text")
		if text == "" || target != "" && !strings.EqualFold(target, show) || person != "" && !people[person] {
			continue
		}
		if note.Kind == "lore" && (local || target == "" && person == "" && !slices.Contains(shot.Refs, id)) {
			continue
		}
		if len(text) > 2048 || len(directions) > 320 {
			continue
		}
		sources = vadd(sources, id)
		directions = append(directions, note.Kind+": "+text)
	}
	if prompt := vstr(shot.Data, "prompt"); prompt != "" {
		directions = append(directions, prompt)
	}
	if n := vstr(shot.Data, "negative_prompt"); n != "" {
		negative = append(negative, n)
	}
	data := map[string]any{"provider": provider, "shot_id": shot.ID, "shot_revision": p.Revision, "source_ids": sources, "prompt": strings.Join(directions, ". "), "negative_prompt": strings.Join(negative, ", "), "seed": vnum(a, "seed"), "state": "pending", "model": vstr(a, "model")}
	data["show"] = show
	if data["model"] == "" {
		data["model"] = vstr(shot.Data, "model")
	}
	if vstr(data, "prompt") == "" {
		data["prompt"] = shot.Name
	}
	for _, k := range []string{"width", "height"} {
		data[k] = vnum(a, k)
	}
	if local {
		req := localJob(data, Service{}, p)
		if err := imagegen.Validate(req); err != nil {
			return Result{}, err
		}
		req = imagegen.Normalized(req)
		data["width"], data["height"], data["model"] = req.Width, req.Height, imagegen.ModelID
		data["prompt"], data["negative_prompt"] = req.Prompt, req.Negative
		data["reference_ids"] = []string{}
		return Result{Value: data}, nil
	}
	if provider == "video" {
		data["duration_us"] = shot.Data["duration_us"]
	}
	for _, key := range []string{"start_frame_id", "end_frame_id"} {
		if key == "end_frame_id" && provider != "video" {
			continue
		}
		if id := vstr(shot.Data, key); id != "" {
			if !vapproved(p.Items[id]) {
				return Result{}, fmt.Errorf("approve %s before generation", key)
			}
			data[key] = id
			refs = vadd(refs, id)
		}
	}
	for _, id := range vlist[string](shot.Data["reference_ids"]) {
		if vapproved(p.Items[id]) {
			refs = vadd(refs, id)
		}
	}
	candidates := []string{}
	for _, i := range p.Items {
		if i.Kind != "reference" || !vapproved(i) {
			continue
		}
		matched, other := false, false
		for _, k := range visualParents {
			if id := vstr(i.Data, k+"_id"); id != "" {
				matched = matched || entities[id]
				other = other || !entities[id]
			}
		}
		if matched && !other {
			candidates = append(candidates, i.ID)
		}
	}
	sort.Strings(candidates)
	for _, id := range candidates {
		refs = vadd(refs, id)
	}
	data["reference_ids"] = refs
	return Result{Value: data}, nil
}

func localJob(d map[string]any, s Service, p Project) imagegen.Request {
	return imagegen.Request{OwnerID: s.UserID.String(), ProjectID: p.ID, Mode: vstr(d, "provider"), Prompt: vstr(d, "prompt"), Negative: vstr(d, "negative_prompt"), Seed: int64(vnum(d, "seed")), Width: int(vnum(d, "width")), Height: int(vnum(d, "height"))}
}

func checkCreditUnits(d map[string]any, fields ...string) error {
	for _, field := range fields {
		if _, ok := d[field]; !ok {
			continue
		}
		switch d[field].(type) {
		case float64, int, int64, json.Number:
		default:
			return fmt.Errorf("%s must be numeric", field)
		}
		v := vnum(d, field)
		if v < 0 || v > 1e9 || math.Trunc(v) != v {
			return fmt.Errorf("%s must be a nonnegative whole number", field)
		}
	}
	return nil
}

func validateJobs(p Project) error {
	var budget Item
	reserved := 0.
	active := map[string]bool{}
	for _, i := range p.Items {
		if i.Kind == "take" {
			shotID, jobID, mediaID := vstr(i.Data, "shot_id"), vstr(i.Data, "generation_id"), vstr(i.Data, "media_id")
			if p.Items[shotID].Kind != "shot" {
				return errors.New("a take needs a shot")
			}
			if jobID != "" && (p.Items[jobID].Kind != "generation" || vstr(p.Items[jobID].Data, "shot_id") != shotID) {
				return errors.New("the generation and take must use the same shot")
			}
			if mediaID != "" {
				if p.Items[mediaID].ID == "" || mediaID == i.ID || vstr(i.Data, "video_id") != "" {
					return errors.New("select one output for this take")
				}
			} else if _, err := uuid.Parse(vstr(i.Data, "video_id")); err != nil {
				return errors.New("use a media ID or archive video UUID for this take")
			}
			if err := checkCreditUnits(i.Data, "rating"); err != nil || vnum(i.Data, "rating") > 5 {
				return errors.New("rating must be 0–5")
			}
		}
		if i.Kind == "generation_budget" {
			if err := checkCreditUnits(i.Data, "limit", "credits", "max_active"); err != nil {
				return err
			}
			if paused, ok := i.Data["paused"]; ok {
				if _, ok := paused.(bool); !ok {
					return errors.New("paused must be boolean")
				}
			}
			if budget.ID != "" {
				return errors.New("only one project generation budget is allowed")
			}
			budget = i
			continue
		}
		if i.Kind != "generation" {
			continue
		}
		d := i.Data
		if p.Items[vstr(d, "shot_id")].Kind != "shot" || vstr(d, "prompt") == "" {
			return fmt.Errorf("%s needs a linked shot and prompt", i.Name)
		}
		provider := vstr(d, "provider")
		if !slices.Contains([]string{"image", "video", "background", "clipart"}, provider) {
			return errors.New("invalid generation provider")
		}
		if err := checkCreditUnits(d, "cost", "width", "height"); err != nil {
			return err
		}
		cost := vnum(d, "cost")
		for _, key := range []string{"dependencies", "reference_ids"} {
			if d[key] == nil {
				continue
			}
			ids := vlist[string](d[key])
			if ids == nil {
				return fmt.Errorf("%s must be a list of IDs", key)
			}
			for _, id := range ids {
				if id == i.ID || p.Items[id].ID == "" {
					return fmt.Errorf("invalid %s link on %s", key, i.Name)
				}
			}
		}
		switch vstr(d, "state") {
		case "pending", "failed", "cancelled":
		case "submitted", "uncertain", "complete":
			reserved += cost
			if vstr(d, "state") != "complete" {
				raw, _ := json.Marshal([]any{provider, d["model"], d["shot_id"], d["prompt"], d["negative_prompt"], d["seed"], d["reference_ids"], d["width"], d["height"]})
				if active[string(raw)] {
					return errors.New("identical generation is in flight or uncertain, reconcile it first")
				}
				active[string(raw)] = true
			}
		default:
			return errors.New("invalid generation state")
		}
	}
	if reserved > min(vnum(budget.Data, "limit"), vnum(budget.Data, "credits")) {
		return errors.New("generation exceeds project limit or available credits")
	}
	return nil
}

func canDispatch(p Project, i Item) error {
	if i.Kind != "generation" || i.Status != "approved" || vstr(i.Data, "state") != "pending" {
		return errors.New("choose an approved pending generation")
	}
	active := 0
	for _, j := range p.Items {
		if j.Kind == "generation" && slices.Contains([]string{"uncertain", "submitted"}, vstr(j.Data, "state")) {
			active++
		}
	}
	for _, j := range p.Items {
		if j.Kind == "generation_budget" {
			if j.Data["paused"] == true {
				return errors.New("generation is paused")
			}
			if limit := vnum(j.Data, "max_active"); limit > 0 && float64(active) >= limit {
				return errors.New("generation concurrency limit reached")
			}
		}
	}
	for _, id := range vlist[string](i.Data["dependencies"]) {
		dep := p.Items[id]
		if dep.Kind == "generation" {
			if vstr(dep.Data, "state") != "complete" {
				return errors.New("generation dependency is incomplete")
			}
		} else if !vapproved(dep) {
			return errors.New("asset dependency needs approval")
		}
	}
	for _, id := range vlist[string](i.Data["reference_ids"]) {
		if !vapproved(p.Items[id]) {
			return errors.New("a generation reference is no longer approved")
		}
	}
	return nil
}

// The local ML job and its credit reservation commit together. External requests
// remain uncertain until the operator reconciles the manual handoff.
func visualDispatch(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	i := p.Items[vstr(a, "id")]
	if vnum(a, "expected_revision") != float64(p.Revision) {
		return Result{}, errors.New("refresh before dispatching")
	}
	if err := canDispatch(p, i); err != nil {
		return Result{}, err
	}
	req := localJob(i.Data, s, p)
	local := req.Mode == "background" || req.Mode == "clipart"
	i.Data = maps.Clone(i.Data)
	i.Data["state"] = "uncertain"
	i.Data["attempt"] = vnum(i.Data, "attempt") + 1
	save := func(s Service) (Result, error) {
		_, err := s.Apply(ctx, p.ID, Change{generationID: i.ID, ExpectedRevision: p.Revision, OperationKey: "dispatch-" + uuid.NewString(), Summary: "Reserve generation " + i.ID, Put: []Item{i}})
		return Result{Value: i}, err
	}
	if !local {
		return save(s)
	}
	if len(vlist[string](i.Data["reference_ids"])) != 0 || vstr(i.Data, "start_frame_id") != "" || vstr(i.Data, "end_frame_id") != "" {
		return Result{}, imagegen.ErrPhoto
	}
	if err := imagegen.Validate(req); err != nil {
		return Result{}, err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	s.writer = db.New(tx)
	row, err := imagegen.Enqueue(ctx, s.writer, pgtype.UUID{}, req)
	if err != nil {
		return Result{}, err
	}
	result, err := visualJobStatus(s, i, row)
	if err != nil {
		return Result{}, err
	}
	i = result.Value.(Item)
	if _, err = save(s); err != nil {
		return Result{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Result{}, errors.New("submission uncertain, refresh before trying again")
	}
	return result, nil
}

func visualPoll(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	i := p.Items[vstr(a, "id")]
	req := localJob(i.Data, s, p)
	if i.Kind != "generation" || imagegen.Validate(req) != nil {
		return Result{}, errors.New("select a local generation")
	}
	row, err := s.DB.Queries(ctx).GetImageGenByIdentity(ctx, &db.GetImageGenByIdentityParams{ModelDigest: imagegen.CheckpointSHA, PromptVersion: imagegen.PromptVersion, InputHash: imagegen.InputHash(req)})
	if err != nil {
		return Result{}, errors.New("local job not found, confirm its status before retrying")
	}
	if vnum(a, "expected_revision") != float64(p.Revision) {
		return Result{}, ErrConflict
	}
	if vstr(i.Data, "state") != "submitted" || row.ID.String() != vstr(i.Data, "job_id") {
		return Result{}, errors.New("choose a submitted local job")
	}
	result, err := visualJobStatus(s, i, row)
	if err != nil {
		return Result{}, err
	}
	_, err = s.Apply(ctx, p.ID, Change{generationID: i.ID, ExpectedRevision: p.Revision, OperationKey: uuid.NewString(), Summary: "Check local job " + i.ID, Put: []Item{result.Value.(Item)}})
	return result, err
}

func visualJobStatus(s Service, i Item, row *db.MlJob) (Result, error) {
	var checkpoint struct {
		Owner   string `json:"owner_id"`
		Version string `json:"library_version_id"`
		Step    int    `json:"step"`
		Steps   int    `json:"steps"`
	}
	if json.Unmarshal(row.Checkpoint, &checkpoint) != nil || checkpoint.Owner != s.UserID.String() {
		return Result{}, errors.New("job unavailable to this owner")
	}
	i.Data = maps.Clone(i.Data)
	d := i.Data
	d["job_id"], d["provider_status"], d["step"], d["steps"] = row.ID.String(), row.Status, checkpoint.Step, checkpoint.Steps
	d["state"] = "submitted"
	if checkpoint.Version != "" {
		d["state"], d["library_version_id"], d["mime"] = "complete", checkpoint.Version, "image/png"
	} else if row.Status == "failed" || row.Status == "cancelled" {
		d["state"] = "failed"
	}
	return Result{Value: i}, nil
}
