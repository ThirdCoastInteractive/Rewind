package creative

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func init() {
	register("dashboard", "See owner assignments, approvals, missing media, linked Stitch timelines, latest export status, the last five changes and prioritized work. Optional media_offset to check the next 100 sources.", false, dashboard)
	register("claim", "Claim a task, shot or track without taking another actor's assignment. Pass id, expected_revision, operation_key and optionally release=true.", true, claimItem)
	register("revise_text", "Change only a selected passage. id, expected_revision, operation_key, start and end (Unicode character offsets), original, replacement, optional comment_id. Pass dry_run=true for a preview.", true, reviseText)
}

func (s Service) linkTimeline(ctx context.Context, p Project, name string, r Result) error {
	if name != "story_stitch" && name != "story_template" && name != "audio_stitch" {
		return nil
	}
	v, _ := r.Value.(map[string]any)
	key := "stitch_id"
	if name == "audio_stitch" {
		key = "project_id"
	}
	raw := vstr(v, key)
	if raw == "" {
		return nil
	}
	uid, err := projectID(raw)
	if err != nil {
		return err
	}
	pid, err := projectID(p.ID)
	if err != nil {
		return err
	}
	return s.DB.Queries(ctx).CreativeLinkTimeline(ctx, &db.CreativeLinkTimelineParams{OwnerID: s.UserID, TenantID: s.TenantID, ProjectID: pid, ID: uid, Revision: p.Revision, Origin: name})
}
func dashboard(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	pid, e := projectID(p.ID)
	if e != nil {
		return Result{}, e
	}
	q := s.DB.Queries(ctx)
	links, e := q.CreativeTimelines(ctx, &db.CreativeTimelinesParams{OwnerID: s.UserID, TenantID: s.TenantID, ProjectID: pid})
	if e != nil {
		return Result{}, e
	}
	ids := make([]pgtype.UUID, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.StitchID)
	}
	jobs, e := q.LatestStitchJobPerProject(ctx, ids)
	if e != nil {
		return Result{}, e
	}
	timeline := []map[string]any{}
	for _, l := range links {
		t := map[string]any{"title": l.Title, "stitch_id": l.StitchID.String(), "revision": l.Revision, "origin": l.Origin}
		for _, job := range jobs {
			if job.ProjectID == l.StitchID {
				t["export_id"] = job.ID.String()
				t["status"] = job.Status
				t["progress"] = job.ProgressPct
			}
		}
		timeline = append(timeline, t)
	}
	missing := []string{}
	owners := map[string]string{}
	needsReview := []string{}
	offset := max(0, int(vnum(a, "media_offset")))
	seen := 0
	for _, id := range sortedItemIDs(p) {
		i := p.Items[id]
		if i.Status == "proposed" {
			needsReview = append(needsReview, id)
		}
		if owner := vstr(i.Data, "owner"); owner != "" {
			owners[id] = owner
		}
		if i.Kind == "media" || i.Data["blob"] != nil || i.Data["library_version_id"] != nil || i.Data["bed_id"] != nil || vstr(i.Data, "video_id") != "" && i.Kind != "shot" {
			seen++
			if seen <= offset || seen-offset > 100 {
				continue
			}
			if _, e := s.Source(ctx, p, id); e != nil {
				missing = append(missing, id)
			}
		}
	}
	events, e := s.History(ctx, p.ID, 0)
	if e != nil {
		return Result{}, e
	}
	return Result{Value: map[string]any{"overview": overview(p), "timelines": timeline, "review_ids": needsReview, "missing_ids": missing, "media_total": seen, "owners": owners, "recent": events[:min(len(events), 5)]}}, nil
}
func claimItem(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	i := p.Items[vstr(a, "id")]
	if !slices.Contains([]string{"task", "shot", "audio_mix", "music_take", "track"}, i.Kind) || accepted(i) {
		return Result{}, errors.New("select an open task, shot or recording")
	}
	if i.Kind == "task" && slices.Contains(overview(p).Blocked, i.ID) {
		return Result{}, errors.New("finish dependencies before claiming")
	}
	i.Data = maps.Clone(i.Data)
	if old := vstr(i.Data, "owner"); old != "" && old != s.Actor.ID && old != s.Actor.Name {
		return Result{}, fmt.Errorf("assigned to %s", old)
	}
	i.Data["owner"] = s.Actor.ID
	if a["release"] == true {
		delete(i.Data, "owner")
	}
	return applySelection(ctx, s, p, a, []Item{i}, "Update assignment")
}
func reviseText(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	i := p.Items[vstr(a, "id")]
	if !slices.Contains([]string{"writing", "lore", "preference", "lyric"}, i.Kind) || accepted(i) {
		return Result{}, errors.New("select an unapproved text item or create an alternate")
	}
	original, ok := a["original"].(string)
	replacement, has := a["replacement"].(string)
	body := []rune(vstrRaw(i.Data, "text"))
	start, end := int(vnum(a, "start")), int(vnum(a, "end"))
	if !ok || !has || start < 0 || end < start || end > len(body) || string(body[start:end]) != original {
		return Result{}, errors.New("selected characters no longer match")
	}
	i.Data = maps.Clone(i.Data)
	i.Data["text"] = string(body[:start]) + replacement + string(body[end:])
	i.Status = "draft"
	put := []Item{i}
	if id := vstr(a, "comment_id"); id != "" {
		c := p.Items[id]
		if c.Kind != "comment" || !slices.Contains(c.Refs, i.ID) {
			return Result{}, errors.New("comment must refer to this item")
		}
		c.Data = maps.Clone(c.Data)
		c.Data["resolved_revision"] = p.Revision + 1
		c.Status = "approved"
		put = append(put, c)
	}
	return applySelection(ctx, s, p, a, put, "Revise selected text")
}
func vstrRaw(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func applySelection(ctx context.Context, s Service, p Project, a map[string]any, items []Item, summary string) (Result, error) {
	revision := int64(vnum(a, "expected_revision"))
	if revision != p.Revision {
		return Result{}, ErrConflict
	}
	saved, e := s.Apply(ctx, p.ID, Change{OperationKey: strings.TrimSpace(vstr(a, "operation_key")), ExpectedRevision: revision, Summary: summary, Put: items, DryRun: a["dry_run"] == true})
	return Result{Value: saved}, e
}
