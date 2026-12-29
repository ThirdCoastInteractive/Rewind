package editorial

import (
	"encoding/json"
	"errors"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func (r *request) recordObservation() (M, error) {
	var o struct {
		Category string       `json:"category"`
		Status   string       `json:"status"`
		Start    int64        `json:"start_us"`
		End      int64        `json:"end_us"`
		Box      *observedBox `json:"subject_box,omitempty"`
	}
	note := strings.TrimSpace(r.Reason)
	if r.Project == "" || json.Unmarshal(data(r.Options), &o) != nil || len(note) == 0 || len(note) > 4000 ||
		!contains(strings.Fields("framing rendered_audio editorial_context platform monetization rights"), o.Category) ||
		!contains(strings.Fields("confirmed reviewed concern"), o.Status) {
		return nil, errors.New("provide project, observation category, status and note")
	}
	if o.Status == "confirmed" && (!r.Human || o.Category != "framing") {
		return nil, Denied
	}
	p := id(r.Project)
	rev, e := r.q.LockEditorialReview(r, p)
	if e != nil {
		return nil, e
	}
	if rev != r.Revision {
		return nil, Conflict
	}
	row, e := r.q.GetStitchReviewState(r, &db.GetStitchReviewStateParams{ID: p, UserID: r.User})
	if e != nil {
		return nil, e
	}
	if row.Archived || row.Uploaded || row.ReviewStatus == stitch.ReviewDropped || row.ReviewStatus == stitch.ReviewUpload {
		return nil, Conflict
	}
	if r.Job != "" {
		var linked bool
		if e = r.row("SELECT EXISTS(SELECT 1 FROM editorial_deliverables WHERE job_id=$1 AND project_id=$2)", id(r.Job), p).Scan(&linked); e != nil {
			return nil, e
		}
		if !linked {
			return nil, Missing
		}
	}
	pr, e := r.q.EditorialReviewProject(r, p)
	if e != nil {
		return nil, e
	}
	var doc stitch.Document
	if len(pr.Document) == 0 || string(pr.Document) == "null" {
		legacy, err := r.q.GetStitchProject(r, p)
		if err != nil {
			return nil, err
		}
		doc, e = stitch.FromLegacy(legacy.Title, legacy.Format, legacy.Quality, legacy.Segments, legacy.GlobalFilters)
	} else {
		e = json.Unmarshal(pr.Document, &doc)
	}
	if e != nil {
		return nil, e
	}
	tl, e := stitch.ProjectTimeline(doc, nil)
	if e != nil {
		return nil, e
	}
	if o.Start < 0 || o.End <= o.Start || o.End > tl.DurationUS {
		return nil, errors.New("supply a non-empty range inside the current edit")
	}
	var measurement M
	if o.Box != nil {
		if o.Category != "framing" {
			return nil, errors.New("subject_box is only valid for framing")
		}
		measurement, e = measureSubject(tl, *o.Box, o.Start, o.End, r.sourceDimensions)
		if e != nil {
			return nil, e
		}
		if o.Status == "reviewed" && (measurement["classification"] == "clipped" || measurement["classification"] == "outside") {
			o.Status = "concern"
		}
	}
	ver, e := stitch.ReviewVersion(r, r.q, p, rev)
	if e != nil {
		return nil, e
	}
	n, e := r.q.RecordEditorialObservation(r, &db.RecordEditorialObservationParams{ProjectID: p, Revision: rev, Actor: r.Identity, AuthorID: r.User, Human: r.Human, Category: o.Category, Status: o.Status, StartUs: o.Start, EndUs: o.End, Note: note, ReviewVersion: ver})
	out := M{"id": n, "revision": rev, "category": o.Category, "status": o.Status, "start_us": o.Start, "end_us": o.End, "reason": note}
	if measurement != nil {
		out["measurement"] = measurement
	}
	return out, e
}
