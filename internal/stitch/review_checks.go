package stitch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// ReviewCheck distinguishes a missing observation from a confirmed defect.
type ReviewCheck struct {
	Code     string `json:"code"`
	Status   string `json:"status"`
	Severity string `json:"severity"`
	Revision int64  `json:"revision"`
	Location string `json:"location"`
	Evidence any    `json:"evidence"`
	Repair   string `json:"repair"`
}
type ReviewReport struct {
	ID       string        `json:"project_id"`
	Revision int64         `json:"revision"`
	Title    string        `json:"title"`
	Review   string        `json:"review_status"`
	Duration int64         `json:"duration_us"`
	Portrait bool          `json:"portrait"`
	Ready    bool          `json:"ready"`
	Checks   []ReviewCheck `json:"checks"`
}

type reviewBlock struct{ check ReviewCheck }

func (b *reviewBlock) Error() string {
	return fmt.Sprintf("Review blocked by %s at %s. %s", b.check.Code, b.check.Location, b.check.Repair)
}

// ReviewVersion binds a gallery decision to the exact revision, feedback and
// rendered cover seen by the reviewer. Cover changes need not bump the edit.
func ReviewVersion(ctx context.Context, q *db.Queries, p pgtype.UUID, revision int64) (string, error) {
	if plugin.LiveIngest() != nil {
		return "", nil
	}
	state, err := q.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: p})
	if err != nil {
		return "", err
	}
	return versionWithCurrentCover(ctx, q, state, revision)
}

func versionWithCurrentCover(ctx context.Context, q *db.Queries, state *db.GetStitchReviewStateRow, revision int64) (string, error) {
	cover, e := q.StitchProjectRenderedThumbnail(ctx, state.ID)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return "", e
	}
	return reviewVersion(state.ID, revision, state.Title, state.ReviewNoteVersion, cover)
}

// WaitingReviewVersion uses the same snapshot as the displayed card without
// fetching state and artwork again for every project in the gallery.
func WaitingReviewVersion(row *db.ListStitchReviewWaitingRow) string {
	cover := &db.StitchProjectRenderedThumbnailRow{ID: row.RenderedID, Rev: row.RenderedRev}
	version, _ := reviewVersion(row.ID, row.Revision, row.Title, row.ReviewNoteVersion, cover)
	return version
}

func reviewVersion(p pgtype.UUID, revision int64, title string, noteVersion int64, cover *db.StitchProjectRenderedThumbnailRow) (string, error) {
	b, e := json.Marshal([]any{p, revision, title, noteVersion, cover})
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func ReviewGalleryAction(ctx context.Context, q *db.Queries, p, actor pgtype.UUID, version string, action ReviewAction, note string) (ReviewResult, error) {
	if q == nil || !p.Valid || !actor.Valid {
		return ReviewResult{}, ErrNotFound
	}
	return reviewTransaction(ctx, q, p, func(locked *db.Queries) (ReviewResult, error) {
		if plugin.LiveIngest() == nil || version != "" {
			if version == "" {
				return ReviewResult{}, ErrReviewConflict
			}
			row, e := locked.GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: p, UserID: actor})
			if e != nil {
				return ReviewResult{}, e
			}
			current, e := versionWithCurrentCover(ctx, locked, row, row.Revision)
			if e != nil {
				return ReviewResult{}, e
			}
			if version != current {
				return ReviewResult{}, ErrReviewConflict
			}
		}
		if action == ActionDrop {
			return DropReview(ctx, locked, p, actor)
		}
		if action == ActionClearReview && note != "" {
			return LeaveReviewNote(ctx, locked, p, actor, note)
		}
		return applyReviewLocked(ctx, locked, p, actor, action)
	})
}

func (v *ReviewReport) Add(code, status, severity, where string, evidence any, repair string) {
	if severity == "error" && status == "failed" {
		v.Ready = false
	}
	v.Checks = append(v.Checks, ReviewCheck{code, status, severity, v.Revision, where, evidence, repair})
}
func (v *ReviewReport) fail(code, where string, evidence any, repair string) {
	v.Add(code, "failed", "error", where, evidence, repair)
}

func (v *ReviewReport) verifyParent(p *db.EditorialReviewProjectRow, d Document) {
	if !p.ParentProjectID.Valid || p.ParentValid {
		return
	}
	// A direct-source Short keeps its own timeline when a reviewer drops
	// the related long form. The link records provenance, not a media input.
	if v.Portrait && p.ParentDropped && !slices.ContainsFunc(d.Segments, func(s Segment) bool { return s.Type == "stitch" }) {
		v.Add("parent", "warning", "warning", "project", "Parent dropped", "This Short can be approved independently. Choose another parent to link a long form.")
		return
	}
	v.fail("parent", "project", "Unavailable parent", "Select an accessible active parent.")
}

func (v *ReviewReport) verifyTimeline(d Document) bool {
	if err := Validate(d); err != nil {
		v.fail("timeline", "project", err.Error(), "Correct the invalid timeline and rerun validation.")
		return false
	}
	tl, err := ProjectTimeline(d, nil)
	if err != nil || len(tl.Segments) == 0 || tl.DurationUS <= 0 {
		msg := "No playable segments"
		if err != nil {
			msg = err.Error()
		}
		v.fail("timeline", "project", msg, "Add a playable source segment.")
		return false
	}
	v.Duration = tl.DurationUS
	v.Portrait = d.Height > d.Width
	v.Add("timeline", "passed", "info", "project", v.Duration, "")
	for _, c := range d.Captions {
		if c.StartUS < 0 || c.EndUS <= c.StartUS || c.EndUS > tl.DurationUS+int64(1e6/d.FPS) {
			v.fail("caption_timing", c.ID, []int64{c.StartUS, c.EndUS}, "Keep the caption within playable time.")
		}
		for _, w := range c.Words {
			if w.StartUS < c.StartUS || w.EndUS > c.EndUS || w.EndUS <= w.StartUS {
				v.fail("word_timing", c.ID, []int64{w.StartUS, w.EndUS}, "Realign the caption words.")
				break
			}
		}
	}
	for _, m := range d.CensorMarks {
		if m.StartUS < 0 || m.EndUS > tl.DurationUS+int64(1e6/d.FPS) || m.EndUS <= m.StartUS {
			v.fail("censor_timing", m.ID, []int64{m.StartUS, m.EndUS}, "Move the censor mark inside the program.")
		}
	}
	if v.Portrait {
		report := CheckTeaserSafeZone(d, false, nil)
		if !report.OK {
			for _, shot := range report.Shots {
				if !shot.OK {
					v.fail("safe_zone", fmt.Sprintf("%.2fs", shot.Start), shot.Problems, "Move the caption or overlay clear of platform controls.")
				}
			}
		} else {
			v.Add("safe_zone", "passed", "info", "project", "Geometry checked", "")
		}
	}
	return true
}

func syncReviewNote(ctx context.Context, q *db.Queries, project, actor pgtype.UUID) error {
	if plugin.LiveIngest() != nil {
		return nil
	}
	return q.SyncEditorialReviewNote(ctx, &db.SyncEditorialReviewNoteParams{ID: project, ActorID: actor})
}

// VerifySavedArtwork verifies that the bytes behind a project-owned asset
// still decode and match the immutable digest recorded when it was saved.
func VerifySavedArtwork(ctx context.Context, q *db.Queries, p, asset pgtype.UUID) error {
	record, e := q.EditorialAsset(ctx, &db.EditorialAssetParams{ProjectID: p, ID: asset})
	if e != nil {
		return e
	}
	f, e := os.Open(record.Path)
	if e != nil {
		return errors.New("artwork file unavailable")
	}
	defer f.Close()
	b, _, hash, e := ValidateAsset(f)
	if e != nil || hash != record.Hash || int64(len(b)) != record.Size {
		return errors.New("artwork bytes no longer match the saved render")
	}
	return nil
}

// InspectReview runs against current source, cover and review state. The caller
// must authorize access before exposing this report to a client.
func InspectReview(ctx context.Context, q *db.Queries, row *db.GetStitchReviewStateRow, responding bool) (ReviewReport, error) {
	v := ReviewReport{ID: row.ID.String(), Revision: row.Revision, Title: row.Title, Review: row.ReviewStatus, Ready: true}
	p, e := q.EditorialReviewProject(ctx, row.ID)
	if e != nil {
		return v, e
	}
	if p.Revision != row.Revision {
		return v, ErrReviewConflict
	}
	if strings.TrimSpace(p.Title) == "" {
		v.fail("title", "project", "Missing title", "Set the project title.")
	}
	if row.ReviewNote != "" && !responding && (row.ReviewResponseRevision == nil || *row.ReviewResponseRevision != row.Revision || strings.TrimSpace(row.ReviewResponse) == "") {
		v.fail("feedback", "review", row.ReviewNoteVersion, "Respond to the current reviewer note at the saved revision.")
	}
	cover, e := q.EditorialReviewCover(ctx, row.ID)
	if errors.Is(e, pgx.ErrNoRows) {
		v.fail("cover", "project", "No rendered asset selected", "Select a current render belonging to the project.")
	} else if e != nil {
		return v, e
	} else {
		if e = VerifySavedArtwork(ctx, q, row.ID, cover.AssetID); e != nil {
			v.fail("cover", "project", cover.AssetID.String(), "Render and select the cover again. Its saved file is missing or damaged.")
		} else {
			v.Add("cover", "passed", "info", "project", map[string]any{"asset_id": cover.AssetID.String(), "revision": cover.Rev}, "")
		}
		var spec struct {
			Layers []struct {
				Words [][]any `json:"words"`
			} `json:"layers"`
		}
		if json.Unmarshal(cover.Spec, &spec) == nil {
			var words []string
			for _, layer := range spec.Layers {
				for _, pair := range layer.Words {
					if len(pair) > 0 {
						if word, ok := pair[0].(string); ok {
							words = append(words, word)
						}
					}
				}
			}
			if len(words) > 0 && strings.EqualFold(strings.TrimSpace(strings.Split(p.Title, "|")[0]), strings.Join(words, " ")) {
				v.Add("title_repeats_cover", "warning", "warning", "cover", "The title repeats the cover copy.", "Use the image or text to add a clue.")
			}
		}
	}
	if hit, err := q.GetStitchSameWork(ctx, row.ID); err == nil {
		if hit.State != "overlap_needs_override" {
			v.fail("overlap", "project", hit.OverlapUs, "Open the existing project or correct the source selection.")
		} else {
			v.Add("overlap", "warning", "warning", "project", hit.OverlapUs, "Verify intentional reuse.")
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return v, err
	}
	var d Document
	if len(p.Document) == 0 || string(p.Document) == "null" {
		legacy, err := q.GetStitchProject(ctx, row.ID)
		if err != nil {
			return v, err
		}
		d, e = FromLegacy(legacy.Title, legacy.Format, legacy.Quality, legacy.Segments, legacy.GlobalFilters)
	} else {
		e = json.Unmarshal(p.Document, &d)
	}
	if e != nil {
		v.fail("timeline", "project", e.Error(), "Open the project in Stitch and repair the document.")
		return v, nil
	}
	if !v.verifyTimeline(d) {
		return v, nil
	}
	v.verifyParent(p, d)
	for _, o := range d.Overlays {
		if !o.Visible || o.AssetID == "" {
			continue
		}
		asset, err := parseUUID(o.AssetID)
		if err != nil || VerifySavedArtwork(ctx, q, row.ID, asset) != nil {
			v.fail("overlay_asset", o.ID, o.AssetID, "Reconnect or replace the overlay artwork.")
		}
	}
	seen := map[string]bool{}
	verify := func(video, location string) error {
		if seen[video] {
			return nil
		}
		seen[video] = true
		uid, err := parseUUID(video)
		if err != nil {
			v.fail("media", location, "Source reference missing", "Reconnect the recording.")
			return nil
		}
		src, err := q.EditorialSource(ctx, uid)
		if errors.Is(err, pgx.ErrNoRows) {
			v.fail("media", location, video, "Reconnect the recording.")
			return nil
		}
		if err != nil {
			return err
		}
		path := ""
		var duration float64
		if src.VideoPath != nil {
			path = *src.VideoPath
		}
		if src.DurationSeconds != nil {
			duration = float64(*src.DurationSeconds)
		}
		if file, err := frames.Resolve(video, path, duration); err != nil || file.File == "" {
			v.fail("media", location, video, "Restore or relink the missing recording.")
		} else {
			v.Add("media", "passed", "info", location, video, "")
		}
		return nil
	}
	for _, seg := range d.Segments {
		switch seg.Type {
		case "title", "gap":
			continue
		case "stitch":
			ref, err := parseUUID(seg.ExportJobID)
			if err != nil {
				v.fail("nested_media", seg.ID, seg.ExportJobID, "Replace the nested export.")
				continue
			}
			j, err := q.EditorialNestedSource(ctx, ref)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return v, err
			}
			if j == nil || j.Status != "ready" || j.Removed == true {
				v.fail("nested_media", seg.ID, seg.ExportJobID, "Restore the nested export.")
			}
		default:
			if err := verify(seg.VideoID, seg.ID); err != nil {
				return v, err
			}
		}
	}
	for _, tr := range d.Tracks {
		for _, cl := range tr.Clips {
			if err := verify(cl.VideoID, cl.ID); err != nil {
				return v, err
			}
		}
	}
	if v.Portrait {
		visual := VisualCoverage(ctx, q, d, false)
		switch visual["status"] {
		case "failed":
			// A cached face can belong to a guest or a person on a shared screen.
			// Keep the export guard distinct from editorial confirmation.
			visual["note"] = "A stored face extends outside a crop. Inspect the rendered shot to determine whose face it is and whether the intended subject is clipped."
			v.Add("framing", "warning", "warning", "project", visual, "Check the indicated frames. A cached face may belong to a different speaker. Confirm visible clipping on the rendered edit.")
		case "passed":
			v.Add("framing", "passed", "info", "project", visual, "")
		default:
			v.Add("framing", "unchecked", "info", "project", visual, "Inspect frames where visual evidence is missing.")
		}
		if len(d.Captions) == 0 {
			v.Add("captions", "warning", "warning", "project", "No captions", "Check whether captions are intended.")
		}
	}
	var evidence struct {
		Status    string            `json:"status"`
		Failed    []json.RawMessage `json:"failed_words"`
		Unaligned []json.RawMessage `json:"fallback_words"`
		Flagged   int               `json:"words_flagged"`
		Aligned   *int              `json:"words_aligned"`
	}
	export, e := q.LatestReadyYouTubeExport(ctx, row.ID)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return v, e
	}
	if e == nil {
		rows, err := q.ExportCensorLookup(ctx, &db.ExportCensorLookupParams{ID: export, CreatedBy: row.CreatedBy})
		if err != nil {
			return v, err
		}
		if len(rows) > 0 && rows[0].ProjectRevision == row.Revision {
			if err = json.Unmarshal(rows[0].CensorResult, &evidence); err != nil {
				evidence.Status = "unknown"
			}
			if retry, reason := censor.NeedsReexport(rows[0].CensorResult); retry {
				evidence.Status = reason
			}
		}
	}
	findings := map[string]any{"export_id": export, "timing": evidence.Status, "failed_words": len(evidence.Failed), "fallback_words": len(evidence.Unaligned)}
	switch {
	case evidence.Status == "failed" || evidence.Status == "missing_span" || len(evidence.Failed) > 0:
		v.fail("export_censor", "export", findings, "Repair failed censor timing and render this revision again.")
	case evidence.Status == "incomplete" || len(evidence.Unaligned) > 0 || evidence.Aligned != nil && *evidence.Aligned < evidence.Flagged:
		v.Add("export_censor", "warning", "warning", "export", findings, "Listen to flagged words with incomplete timing.")
	case evidence.Status == "ok":
		v.Add("export_censor", "passed", "info", "export", findings, "Stored timing only. Check the rendered audio separately.")
	default:
		v.Add("export_censor", "unchecked", "info", "export", findings, "Check censor timing on a current export. If word timings are missing, transcribe the source or repair word timing first.")
	}
	if d.Settings.Censor != nil && !d.Settings.Censor.Enabled || evidence.Status == "disabled" {
		if ids, known := censorSourceIDs(d); known {
			allowed, err := q.AllSourcesAllowUncensored(ctx, ids)
			if err != nil {
				return v, err
			}
			if !allowed {
				v.fail("censor", "project", "Required censoring disabled", "Restore the required show censor settings.")
			}
		}
	}
	covered := map[string]bool{}
	if plugin.LiveIngest() == nil {
		version, e := ReviewVersion(ctx, q, row.ID, row.Revision)
		if e != nil {
			return v, e
		}
		observations, e := q.EditorialObservations(ctx, &db.EditorialObservationsParams{ProjectID: row.ID, Revision: row.Revision, ReviewVersion: version})
		if e != nil {
			return v, e
		}
		for _, o := range observations {
			where := fmt.Sprintf("%.3f–%.3f s", float64(o.StartUs)/1e6, float64(o.EndUs)/1e6)
			proof := map[string]any{"id": o.ID, "note": o.Note, "human": o.Human, "actor": o.Actor, "created_at": o.CreatedAt, "start_us": o.StartUs, "end_us": o.EndUs}
			if len(o.Measurement) > 0 {
				proof["measurement"] = json.RawMessage(o.Measurement)
			}
			if o.StartUs == 0 && o.EndUs == v.Duration {
				covered[o.Category] = true
			}
			switch o.Status {
			case "confirmed":
				v.fail(o.Category, where, proof, "Repair the crop and inspect the new revision before submission.")
			case "concern":
				v.Add(o.Category, "warning", "warning", where, proof, "Review the recorded concern in context.")
			case "reviewed":
				v.Add(o.Category, "reviewed", "info", where, proof, "")
			}
		}
	}
	for _, code := range []string{"rendered_audio", "editorial_context", "platform", "monetization", "rights"} {
		if covered[code] {
			continue
		}
		v.Add(code, "unchecked", "info", "project", "Requires a separate assessment.", "Inspect the final cut in context.")
	}
	return v, nil
}

func enforceReview(ctx context.Context, q *db.Queries, row *db.GetStitchReviewStateRow, responding bool) error {
	if plugin.LiveIngest() != nil {
		return nil
	}
	report, err := InspectReview(ctx, q, row, responding)
	if err != nil {
		return err
	}
	for _, c := range report.Checks {
		if c.Status == "failed" && c.Severity == "error" {
			if c.Code == "cover" {
				return ErrReviewNeedsThumbnail
			}
			return &reviewBlock{check: c}
		}
	}
	return nil
}

// Gate and state change share a row lock, even when the caller supplied a pool.
func reviewTransaction(ctx context.Context, q *db.Queries, p pgtype.UUID, run func(*db.Queries) (ReviewResult, error)) (ReviewResult, error) {
	if plugin.LiveIngest() != nil {
		return run(q)
	}
	locked, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return ReviewResult{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = locked.LockEditorialReview(ctx, p); errors.Is(err, pgx.ErrNoRows) {
		return ReviewResult{}, ErrNotFound
	} else if err != nil {
		return ReviewResult{}, err
	}
	result, err := run(locked)
	if err != nil {
		return ReviewResult{}, err
	}
	return result, tx.Commit(ctx)
}
