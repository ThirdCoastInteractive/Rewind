package editorial

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func (r *request) editActor() (stitch.Actor, string) {
	kind := "bot"
	if r.Human {
		kind = "human"
	}
	digest := sha256.Sum256(data([]string{r.User.String(), r.Identity, r.op, r.Key}))
	return stitch.Actor{Kind: kind, ID: r.Identity, Name: r.Identity}, fmt.Sprintf("editorial-%x", digest)
}

func (r *request) edits() (M, error) {
	if r.op == "get_clipping_examples" {
		return r.examples()
	}
	if r.Project == "" {
		return nil, errors.New("project_id required")
	}
	if r.op == "get_project_preview" || r.op == "cancel_project_preview" {
		return r.readPreview()
	}
	p := id(r.Project)
	store := stitch.NewStore(r.DB)
	if r.op == "extend_stitch_project" && !r.Preview || r.op == "select_project_packaging" {
		if !r.Write {
			return nil, Denied
		}
		if !r.Human {
			if err := r.exec("SELECT set_config('rewind.actor','bot',true)"); err != nil {
				return nil, err
			}
		}
		if r.op == "select_project_packaging" {
			t, e := r.q.GetStitchThumbnailForUpdate(r, id(str(r.Options["thumbnail_id"])))
			if e != nil || t.ProjectID != p {
				return nil, Missing
			}
		}
		if _, e := r.q.LockEditorialReview(r, p); e != nil {
			return nil, e
		}
		row, e := r.q.GetStitchReviewState(r, &db.GetStitchReviewStateParams{ID: p, UserID: r.User})
		if e != nil {
			return nil, e
		}
		if row.Revision != r.Revision {
			return nil, Conflict
		}
		scheduled, e := r.q.StitchProjectIsScheduled(r, p)
		if e != nil {
			return nil, e
		}
		if scheduled {
			return nil, stitch.ErrReviewScheduled
		}
		if row.Archived || row.Uploaded || row.ReviewStatus == stitch.ReviewUpload || row.ReviewStatus == stitch.ReviewDropped {
			return nil, errors.New("protected project, return it to editing first")
		}
	}
	if r.op == "preview_title_cover_pair" || r.op == "select_project_packaging" {
		return r.packaging(store)
	}
	snap, e := store.ReadSnapshot(r, r.User, p)
	if e != nil {
		return nil, e
	}
	if snap.Revision != r.Revision {
		return nil, Conflict
	}
	switch r.op {
	case "get_thumbnail_candidates":
		args := M{"project_id": r.Project, "n": min(r.Limit, 20)}
		if req, ok := r.Options["request"].(M); ok {
			args["request"] = req
		}
		return r.media("suggest_thumbnail_frames", args)
	case "preview_edit_changes", "extend_stitch_project":
		ranges := []stitch.ExtensionRange{}
		for _, x := range r.Ranges {
			src, err := r.q.EditorialSource(r, id(x.Video))
			if err != nil {
				return nil, Missing
			}
			if src.DurationSeconds != nil && *src.DurationSeconds > 0 && x.End > int64(*src.DurationSeconds)*1e6+999999 {
				return nil, errors.New("extension exceeds recording duration")
			}
			ranges = append(ranges, stitch.ExtensionRange{VideoID: x.Video, SegmentID: x.Role, In: x.Start, Out: x.End})
		}
		plan, err := stitch.PlanExtension(snap, ranges)
		if err != nil {
			return nil, err
		}
		out := object(data(plan))
		out["revision"] = snap.Revision
		out["project_id"] = r.Project
		if r.Options["include_document"] != true {
			delete(out, "proposed")
		}
		if r.op == "extend_stitch_project" && !r.Preview {
			if str(r.Options["preview_hash"]) != plan.Hash {
				return nil, errors.New("preview this revision and pass the returned preview_hash in options")
			}
			actor, key := r.editActor()
			res, e := store.CommitExtension(r, r.tx, r.User, p, r.Revision, key, actor, ranges, plan.Hash)
			if e != nil {
				return nil, e
			}
			out["revision"] = res.Revision
			out["changed_ids"] = res.ChangedIDs
		}
		return out, nil
	}
	tl, e := stitch.ProjectTimeline(snap.Document, nil)
	if e != nil {
		return nil, e
	}
	switch r.op {
	case "get_edit_context":
		return r.editContext(snap, tl)
	case "preview_project_contact_sheet", "get_review_audio_batch":
		return r.sampleBatch(snap, tl)
	default:
		return nil, Missing
	}
}

// Bound the number of concurrent decode operations across all clients. The
// underlying canonical frame renderer caches by source fingerprint + revision.
var decodeSlots = make(chan struct{}, 2)

func (r *request) sample(a, b int64, audio bool) (M, error) {
	select {
	case decodeSlots <- struct{}{}:
		defer func() { <-decodeSlots }()
	case <-r.Done():
		return nil, r.Err()
	}
	if audio {
		return r.media("stitch_audio_preview", M{"project_id": r.Project, "revision": r.Revision, "start_us": a, "end_us": b})
	}
	return r.media("preview_caption_frame", M{"project_id": r.Project, "revision": r.Revision, "time_us": a + (b-a)/2})
}

func (r *request) editContext(snap stitch.Snapshot, tl stitch.Timeline) (M, error) {
	if r.At < 0 || r.At >= tl.DurationUS {
		return nil, errors.New("at_us must be in the program")
	}
	out := M{"project_id": r.Project, "revision": snap.Revision, "duration_us": tl.DurationUS, "chapters": snap.Chapters}
	segments := []M{}
	evidence := []M{}
	for _, a := range tl.Segments {
		segments = append(segments, M{"id": a.ID, "video_id": a.VideoID, "source_in_us": a.SourceInUS, "source_out_us": a.SourceOutUS, "start_us": a.StartUS, "end_us": a.EndUS, "type": a.Type, "rate": a.SourceRate})
		if r.At < a.StartUS || r.At >= a.EndUS || a.VideoID == "" {
			continue
		}
		rate := a.SourceRate
		if rate == 0 {
			rate = 1
		}
		at := a.SourceInUS + int64(math.Round(float64(r.At-a.StartUS)*rate))
		item := M{"segment_id": a.ID, "video_id": a.VideoID, "source_us": at}
		tr, e := r.media("get_transcript", M{"id": a.VideoID, "start": float64(max(0, at-12e6)) / 1e6, "end": float64(at+12e6) / 1e6})
		if e != nil {
			item["transcript_status"] = "unchecked"
			item["reason"] = e.Error()
		} else {
			item["transcript"] = tr
		}
		evidence = append(evidence, item)
	}
	captions := []stitch.Caption{}
	for _, c := range snap.Document.Captions {
		if c.EndUS > r.At-12e6 && c.StartUS < r.At+12e6 {
			captions = append(captions, c)
		}
	}
	out["segments"] = segments
	out["sources"] = evidence
	out["captions"] = captions
	if r.Options["skip_frame"] != true {
		if f, e := r.sample(r.At, r.At, false); e == nil {
			out["frame"] = f
		} else {
			out["frame_error"] = e.Error()
		}
	}
	return out, nil
}

func defaultSamples(d stitch.Document, tl stitch.Timeline, audio bool) []Range {
	ranges := []Range{}
	if audio {
		add := func(t int64, role string) {
			ranges = append(ranges, Range{Start: max(0, t-2e6), End: min(t+2e6, tl.DurationUS), Role: role})
		}
		for i, a := range tl.Segments {
			if i > 0 {
				add(a.StartUS, "join")
			}
		}
		for _, a := range d.CensorMarks {
			add((a.StartUS+a.EndUS)/2, "censor")
		}
		for _, a := range d.AudioMarkers {
			add(a.TimeUS, "marker")
		}
		if len(ranges) == 0 {
			add(tl.DurationUS/2, "midpoint")
		}
	} else {
		for i := int64(0); i < 6; i++ {
			a := i * tl.DurationUS / 6
			b := (i + 1) * tl.DurationUS / 6
			if b > a {
				ranges = append(ranges, Range{Start: a, End: b, Role: "program"})
			}
		}
	}
	return ranges
}

func (r *request) sampleBatch(snap stitch.Snapshot, tl stitch.Timeline) (M, error) {
	audio := r.op == "get_review_audio_batch"
	ranges := r.Ranges
	if len(ranges) == 0 {
		ranges = defaultSamples(snap.Document, tl, audio)
	}
	start := min(len(ranges), r.Offset)
	end := min(len(ranges), start+min(r.Limit, 12))
	if start == end {
		return nil, errors.New("no more preview ranges")
	}
	for _, a := range ranges[start:end] {
		if a.Start < 0 || a.End <= a.Start || a.End > tl.DurationUS || audio && a.End-a.Start > 4e6 {
			return nil, errors.New("choose a valid project range, at most four seconds for audio")
		}
	}
	return r.queuePreview(ranges, start, end, audio)
}

func (r *request) packaging(store *stitch.Store) (M, error) {
	v, e := stitch.NormalizeVariant(str(r.Options["variant"]))
	if e != nil {
		return nil, e
	}
	p := id(r.Project)
	current, e := r.one("SELECT jsonb_build_object('revision',revision,'title',title,'description',description,'variants',variants,'thumbnail_id',thumbnail_id) FROM stitch_projects WHERE id=$1", p)
	if e != nil {
		return nil, e
	}
	if str(current["revision"]) != strconv.FormatInt(r.Revision, 10) {
		return nil, Conflict
	}
	title := strings.TrimSpace(r.Title)
	thumb := str(r.Options["thumbnail_id"])
	if r.op == "preview_title_cover_pair" {
		choices, e := r.media("list_thumbnails", M{"project_id": r.Project})
		if e != nil {
			return nil, e
		}
		var items []M
		if e = json.Unmarshal(data(choices["items"]), &items); e != nil {
			return nil, e
		}
		if thumb == "" {
			thumb = str(current["thumbnail_id"])
		}
		found := false
		for _, x := range items {
			x["preview_url"] = x["url"]
			if str(x["thumbnail_id"]) == thumb {
				found = true
				current["preview_url"] = x["url"]
				current["rev"] = x["rev"]
			}
		}
		if thumb != "" && found {
			detail, e := r.media("get_thumbnail", M{"thumbnail_id": thumb})
			if e != nil {
				return nil, e
			}
			current["safe_zone"] = detail["safe_zone"]
			current["renders"] = detail["renders"]
		} else if str(r.Options["thumbnail_id"]) != "" {
			return nil, Missing
		}
		if title != "" {
			current["title"] = title
		}
		current["project_id"] = r.Project
		current["variant"] = v
		current["thumbnail_id"] = thumb
		current["thumbnails"] = items
		return current, nil
	}
	if title == "" || len([]rune(title)) > 100 {
		return nil, errors.New("supply a title of 1–100 characters")
	}
	selected, e := r.q.GetStitchThumbnailForUpdate(r, id(thumb))
	if e != nil || selected.ProjectID != p {
		return nil, Missing
	}
	if str(selected.Rev) != str(r.Options["rev"]) {
		return nil, Conflict
	}
	if selected.Status != "rendered" || !selected.AssetID.Valid {
		return nil, errors.New("render the selected cover before saving")
	}
	asset := selected.AssetID.String()
	if e = stitch.VerifySavedArtwork(r, r.q, p, selected.AssetID); e != nil {
		return nil, e
	}
	merged, variants, e := stitch.ApplyProjectVariant(data(current["variants"]), v, &title, &asset)
	if e != nil {
		return nil, e
	}
	actor, key := r.editActor()
	// Every slot belongs to the same project revision. An alternate pair
	// changes the saved choices while keeping the live title and cover.
	liveTitle := title
	if v != stitch.VariantA {
		liveTitle = str(current["title"])
	}
	res, e := store.CommitPackagingTitle(r, r.tx, r.User, p, r.Revision, key, actor, liveTitle)
	if e != nil {
		return nil, e
	}
	newRev := res.Revision
	if v == stitch.VariantA {
		owner, e := store.ResolveOwner(r, r.User, p)
		if e != nil {
			return nil, e
		}
		before, e := r.q.GetProjectThumbnailForUpdate(r, &db.GetProjectThumbnailForUpdateParams{ID: p, OwnerID: owner})
		if e != nil {
			return nil, e
		}
		if _, e = r.q.SetProjectThumbnail(r, &db.SetProjectThumbnailParams{ID: p, OwnerID: owner, ThumbnailID: selected.ID}); e != nil {
			return nil, e
		}
		if e = r.q.AppendThumbnailHistory(r, &db.AppendThumbnailHistoryParams{ThumbnailID: selected.ID, Rev: selected.Rev + 1, AuthorKind: actor.Kind, AuthorID: r.User, AuthorName: r.Identity, Action: "set_project_thumbnail", Summary: "Select title and cover", SpecBefore: selected.Spec, SpecAfter: selected.Spec, ProjectThumbnailBefore: before, ProjectThumbnailAfter: selected.ID}); e != nil {
			return nil, e
		}
		n, e := r.q.RecordThumbnailProjectSelection(r, &db.RecordThumbnailProjectSelectionParams{AuthorKind: actor.Kind, ID: selected.ID, Rev: selected.Rev})
		if e != nil {
			return nil, e
		}
		if n != 1 {
			return nil, Conflict
		}
		selected.Rev++
	}
	if e = r.exec("UPDATE stitch_projects SET variants=$1,updated_at=now() WHERE id=$2", merged, p); e != nil {
		return nil, e
	}
	return M{"project_id": r.Project, "title": title, "variant": v, "variants": variants, "asset_id": asset, "thumbnail_id": thumb, "rev": selected.Rev, "revision": newRev}, nil
}
