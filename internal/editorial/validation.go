package editorial

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func preferenceBound(m M, k string) int64 {
	switch n := m[k].(type) {
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return int64(Defaults()[k].(int))
}

func applyPreferences(v *stitch.ReviewReport, values M) {
	if v.Portrait && v.Duration > 0 {
		lo, hi := preferenceBound(values, "seconds_min"), preferenceBound(values, "seconds_max")
		if v.Duration < lo*1e6 || v.Duration > hi*1e6 {
			v.Add("preferred_duration", "warning", "warning", "project", M{"duration_us": v.Duration, "min_seconds": lo, "max_seconds": hi}, "Check the setup and payoff before changing length.")
		}
		if values["captions"] == false {
			v.Checks = slices.DeleteFunc(v.Checks, func(c stitch.ReviewCheck) bool { return c.Code == "captions" && c.Status == "warning" })
		}
	}
	title := strings.TrimSpace(strings.Split(v.Title, "|")[0])
	if title != "" && (len(strings.Fields(title)) < 3 || strings.EqualFold(title, "untitled project")) {
		v.Add("title_specificity", "warning", "warning", "title", title, "Consider a specific question or unexpected detail that the cut delivers on.")
	}
}

func (r *request) validate() (M, error) {
	if r.op == "record_validation_evidence" {
		return r.recordObservation()
	}
	submit := r.op == "submit_review_batch"
	projects := slices.Clone(r.Projects)
	if r.Project != "" {
		projects = []string{r.Project}
	}
	fullJob := len(projects) == 0 && r.Job != ""
	var profile M
	shortsRequested := false
	if r.Job != "" {
		j, e := r.job()
		if e != nil {
			return nil, e
		}
		profile, _ = j["profile"].(M)
		if formats, ok := j["formats"].([]any); ok {
			shortsRequested = slices.Contains(formats, any("shortform"))
		}
		attached, e := r.projects()
		if e != nil {
			return nil, e
		}
		allowed := map[string]bool{}
		for _, item := range attached {
			p := str(item["project_id"])
			allowed[p] = true
			if fullJob {
				projects = append(projects, p)
			}
		}
		for _, p := range projects {
			if !allowed[p] {
				return nil, Missing
			}
		}
	} else {
		var e error
		profile, e = r.resolved()
		if e != nil {
			return nil, e
		}
	}
	if len(projects) == 0 && !fullJob {
		return nil, errors.New("choose a project or assignment to validate")
	}
	slices.Sort(projects)
	projects = slices.Compact(projects)
	values, _ := profile["values"].(M)
	reports := []stitch.ReviewReport{}
	submitted := []string{}
	warnings := []string{}
	ready := true
	shorts := int64(0)
	revisions := map[string]int64{}
	eligible := []string{}
	for _, p := range projects {
		if e := r.access(p); e != nil {
			return nil, e
		}
		pid := id(p)
		if submit {
			if _, e := r.q.LockEditorialReview(r, pid); e != nil {
				return nil, e
			}
		}
		row, e := r.q.GetStitchReviewState(r, &db.GetStitchReviewStateParams{ID: pid, UserID: r.User})
		if e != nil {
			return nil, e
		}
		closed := row.Archived || row.Uploaded || row.ReviewStatus == stitch.ReviewDropped || row.ReviewStatus == stitch.ReviewUpload
		revisions[p] = row.Revision
		if submit && !closed && row.ReviewStatus != stitch.ReviewReady {
			expected, ok := r.Revisions[p]
			if !ok && p == r.Project {
				expected, ok = r.Revision, r.Revision > 0
			}
			if !ok || expected != row.Revision {
				return nil, Conflict
			}
			if !row.CanMark {
				return nil, Denied
			}
		}
		v, e := stitch.InspectReview(r, r.q, row, false)
		if e != nil {
			return nil, e
		}
		applyPreferences(&v, values)
		if v.Portrait && !row.Archived && row.ReviewStatus != stitch.ReviewDropped {
			shorts++
		}
		if closed {
			v.Add("closed", "skipped", "info", "review", row.ReviewStatus, "Protected project. Left unchanged.")
		} else {
			if !v.Ready {
				ready = false
			} else if row.ReviewStatus != stitch.ReviewReady {
				eligible = append(eligible, p)
			}
		}
		if e = r.exec("INSERT INTO editorial_checks(project_id,revision,job_id,profile,evidence) VALUES($1,$2,$3,$4,$5)", pid, row.Revision, id(r.Job), data(profile), data(v)); e != nil {
			return nil, e
		}
		reports = append(reports, v)
	}
	if len(projects) == 0 {
		ready = false
		warnings = append(warnings, "Attach a project to begin review.")
	}
	if fullJob && shortsRequested {
		lo, hi := preferenceBound(values, "shorts_min"), preferenceBound(values, "shorts_max")
		if shorts < lo || shorts > hi {
			warnings = append(warnings, fmt.Sprintf("The assignment has %d Shorts. The preferred range is %d–%d.", shorts, lo, hi))
		}
	}
	if submit {
		// All revision checks run under ordered project locks before advancing any item.
		for _, p := range eligible {
			if _, err := stitch.ApplyReview(r, r.q, id(p), r.User, stitch.ActionMarkReview); err != nil {
				return nil, err
			}
			submitted = append(submitted, p)
		}
	}
	out := M{"projects": reports, "ready": ready, "warnings": warnings, "submitted": submitted, "eligible": eligible, "revisions": revisions}
	if r.op == "get_validation_evidence" {
		if r.Project == "" {
			return nil, errors.New("project_id required")
		}
		history, e := r.list("SELECT to_jsonb(c) FROM editorial_checks c WHERE project_id=$1 ORDER BY created_at DESC,id LIMIT $2 OFFSET $3", id(r.Project), r.Limit, r.Offset)
		if e != nil {
			return nil, e
		}
		out["history"] = history
	}
	return out, nil
}
