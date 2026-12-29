package editorial

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (r *request) candidates() (M, error) {
	j, e := r.job()
	if e != nil {
		return nil, e
	}
	job := id(r.Job)
	if r.op == "list_editorial_candidates" {
		rows, e := r.list("SELECT to_jsonb(c) FROM editorial_candidates c WHERE job_id=$1 ORDER BY updated_at DESC,id LIMIT $2 OFFSET $3", job, r.Limit, r.Offset)
		return M{"items": rows}, e
	}
	if r.op == "get_editorial_candidate" {
		return r.one("SELECT to_jsonb(c) FROM editorial_candidates c WHERE job_id=$1 AND id=$2", job, id(r.CandidateID))
	}
	if j["status"] != "active" {
		return nil, Conflict
	}
	if r.op == "create_project_from_candidate" {
		return r.assemble()
	}
	if len(r.Candidates) == 0 || r.op == "update_editorial_candidate" && len(r.Candidates) != 1 {
		return nil, errors.New("supply candidates")
	}
	items := []M{}
	for _, c := range r.Candidates {
		if c.State == "" {
			c.State = "proposed"
		}
		if !contains([]string{"proposed", "selected", "rejected"}, c.State) || !contains([]string{"longform", "shortform", "compilation", "revision"}, c.Format) || len(c.Ranges) == 0 || len(c.Ranges) > 100 || strings.TrimSpace(c.Title) == "" || len([]rune(c.Title)) > 200 {
			return nil, errors.New("check title, format, ranges and candidate state")
		}
		if c.Evidence == nil {
			c.Evidence = M{}
		}
		var total int64
		overlaps := []M{}
		for _, span := range c.Ranges {
			var duration int64
			if e = r.row("SELECT coalesce(duration_seconds::bigint,0)*1000000 FROM videos v JOIN editorial_sources s ON s.video_id=v.id WHERE job_id=$1 AND v.id=$2", job, id(span.Video)).Scan(&duration); e != nil {
				return nil, Missing
			}
			if span.Start < 0 || span.End <= span.Start || span.End > 86400*1e6*30 || duration > 0 && span.End > duration+999999 {
				return nil, errors.New("range outside episode bounds")
			}
			total += span.End - span.Start
			shared, e := r.list(`SELECT jsonb_build_object('project_id',p.id,'title',p.title,'review_status',p.review_status) FROM stitch_source_coverage sc JOIN stitch_projects p ON p.id=sc.project_id WHERE sc.video_id=$1 AND `+accessSQL+` AND sc.coverage && int8range($3,$4,'[)') AND p.archived_at IS NULL
 UNION ALL SELECT jsonb_build_object('candidate_id',c.id,'title',c.title) FROM editorial_candidates c WHERE job_id=$5 AND id IS DISTINCT FROM $6 AND state<>'rejected' AND EXISTS (SELECT FROM jsonb_array_elements(c.ranges) s WHERE s->>'video_id'=$7 AND (s->>'start_us')::bigint<$4 AND (s->>'end_us')::bigint>$3) LIMIT 30`, id(span.Video), r.User, span.Start, span.End, job, id(r.CandidateID), span.Video)
			if e != nil {
				return nil, e
			}
			overlaps = append(overlaps, shared...)
		}
		if c.Format == "shortform" && total > 180e6 {
			return nil, errors.New("Short exceeds three minutes")
		}
		var rec M
		if r.op == "save_clip_candidates" {
			rec, e = r.one("INSERT INTO editorial_candidates AS c(job_id,title,format,state,evidence,ranges) VALUES($1,$2,$3,$4,$5,$6) RETURNING to_jsonb(c)", job, c.Title, c.Format, c.State, data(c.Evidence), data(c.Ranges))
		} else {
			rec, e = r.change(`UPDATE editorial_candidates AS c SET title=$2,format=$3,state=$4,evidence=evidence||$5::jsonb,ranges=$6,revision=revision+1,updated_at=now() WHERE job_id=$1 AND id=$7 AND revision=$8 AND project_id IS NULL RETURNING to_jsonb(c)`, job, c.Title, c.Format, c.State, data(c.Evidence), data(c.Ranges), id(r.CandidateID), r.Revision)
		}
		if e != nil {
			return nil, e
		}
		rec["overlaps"] = overlaps
		rec["duration_us"] = total
		items = append(items, rec)
	}
	return M{"items": items}, nil
}
func (r *request) assemble() (M, error) {
	var c Candidate
	var raw []byte
	e := r.row("SELECT to_jsonb(c) FROM editorial_candidates c WHERE job_id=$1 AND id=$2 AND revision=$3 AND state='selected' AND project_id IS NULL FOR UPDATE", id(r.Job), id(r.CandidateID), r.Revision).Scan(&raw)
	if e != nil {
		return nil, Conflict
	}
	if e = json.Unmarshal(raw, &c); e != nil {
		return nil, e
	}
	clips := []string{}
	segments := []M{}
	for index, s := range c.Ranges {
		a := M{"video_id": s.Video, "start": float64(s.Start) / 1e6, "end": float64(s.End) / 1e6, "title": c.Title}
		if s.ClaimID != "" {
			a["claim_id"] = s.ClaimID
		}
		if c.Format == "shortform" {
			segments = append(segments, a)
			continue
		}
		a["operation_key"] = fmt.Sprintf("candidate-%s-%d-%d", r.CandidateID, r.Revision, index)
		clip, e := r.media("create_clip", a)
		if e != nil {
			return nil, e
		}
		if !id(str(clip["id"])).Valid {
			return nil, errors.New("clip creation failed")
		}
		clips = append(clips, str(clip["id"]))
	}
	var out M
	if c.Format == "shortform" {
		a := M{"title": c.Title, "segments": segments, "operation_key": fmt.Sprintf("candidate-%s-%d", r.CandidateID, r.Revision), "allow_long": true}
		if layout, ok := r.Options["layout"]; ok {
			a["layout"] = layout
		}
		if p := str(c.Evidence["parent_project_id"]); p != "" {
			if e = r.access(p); e != nil {
				return nil, e
			}
			a["parent_project_id"] = p
		}
		out, e = r.media("create_teaser", a)
		// With no scene analysis, preserve all speakers for manual reframing.
		if e != nil && a["layout"] == nil && strings.Contains(e.Error(), "no confident saved layout") {
			a["layout"] = M{"mode": "preserve_scene", "crops": []M{}}
			out, e = r.media("create_teaser", a)
		}
	} else {
		out, e = r.media("create_stitch_project", M{"title": c.Title, "clip_ids": clips})
	}
	if e != nil {
		return nil, e
	}
	p := str(out["project_id"])
	if !id(p).Valid || out["allowed_action"] != nil {
		return nil, fmt.Errorf("assembly stopped, check existing work: %s", str(out["allowed_action"]))
	}
	if e = r.attach(p); e != nil {
		return nil, e
	}
	return r.change("UPDATE editorial_candidates AS c SET project_id=$2,project_revision=(SELECT revision FROM stitch_projects WHERE id=$2),state='assembled',revision=revision+1,updated_at=now() WHERE id=$1 RETURNING to_jsonb(c)", id(r.CandidateID), id(p))
}
