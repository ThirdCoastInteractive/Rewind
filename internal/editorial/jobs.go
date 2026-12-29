package editorial

import (
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"strings"
	"thirdcoast.systems/rewind/internal/db"
)

func (r *request) job() (M, error) {
	if !id(r.Job).Valid {
		return nil, Missing
	}
	return r.one("SELECT to_jsonb(j) FROM editorial_jobs j WHERE j.id=$1 AND j.owner_id=$2", id(r.Job), r.User)
}
func (r *request) attach(p string) error {
	if e := r.access(p); e != nil {
		return e
	}
	tag, e := r.tx.Exec(r, `INSERT INTO editorial_deliverables(job_id,project_id,attached_revision)
 SELECT $1,p.id,p.revision FROM stitch_projects p WHERE p.id=$2 AND EXISTS
 (SELECT 1 FROM stitch_source_coverage sc JOIN editorial_sources es USING(video_id) WHERE sc.project_id=p.id AND es.job_id=$1)
 ON CONFLICT(job_id,project_id) DO UPDATE SET attached_revision=excluded.attached_revision`, id(r.Job), id(p))
	if e == nil && tag.RowsAffected() == 0 {
		return errors.New("project does not use this assignment's sources")
	}
	return e
}
func (r *request) projects() ([]M, error) {
	return r.list(`SELECT jsonb_build_object('id',p.id,'project_id',p.id,'created_by',p.created_by_agent,'title',p.title,'revision',p.revision,'review_status',p.review_status,'archived',p.archived_at IS NOT NULL,'parent_project_id',p.parent_project_id,'variants',p.variants,'thumbnail_id',p.thumbnail_id,'attached_revision',d.attached_revision,'note',p.review_note,'note_version',p.review_note_version,'format',p.format,'height',p.document->'height','width',p.document->'width') FROM stitch_projects p JOIN editorial_deliverables d ON d.project_id=p.id WHERE d.job_id=$1 AND `+accessSQL+` ORDER BY p.created_at,p.id`, id(r.Job), r.User)
}
func (r *request) tasks() ([]M, error) {
	return r.list("SELECT to_jsonb(t)||jsonb_build_object('expired',COALESCE(lease_until<=now(),false)) FROM editorial_tasks t WHERE job_id=$1 ORDER BY ordinal", id(r.Job))
}
func (r *request) jobs() (M, error) {
	switch r.op {
	case "list_clipping_jobs":
		rows, e := r.list(`SELECT to_jsonb(j)-'profile' || jsonb_build_object('project_count',(SELECT count(*) FROM editorial_deliverables d WHERE d.job_id=j.id),'tasks_done',(SELECT count(*) FROM editorial_tasks t WHERE t.job_id=j.id AND t.status='complete')) FROM editorial_jobs j WHERE owner_id=$1 AND ($2::uuid IS NULL OR EXISTS(SELECT 1 FROM editorial_sources s WHERE s.job_id=j.id AND s.video_id=$2)) ORDER BY updated_at DESC,id LIMIT $3 OFFSET $4`, r.User, id(r.Video), r.Limit, r.Offset)
		return M{"items": rows}, e
	case "create_clipping_job":
		if len(r.Videos) == 0 && r.Video != "" {
			r.Videos = []string{r.Video}
		}
		if len(r.Videos) == 0 || r.Job != "" {
			return nil, errors.New("choose at least one episode")
		}
		if len(r.Formats) == 0 {
			r.Formats = []string{"longform", "shortform"}
		}
		for _, v := range r.Formats {
			if !contains([]string{"longform", "shortform", "compilation", "revision"}, v) {
				return nil, errors.New("unknown deliverable format")
			}
		}
		r.Video = r.Videos[0]
		p, e := r.resolved()
		if e != nil {
			return nil, e
		}
		if r.Title == "" {
			if e = r.row("SELECT title FROM videos WHERE id=$1", id(r.Video)).Scan(&r.Title); e != nil {
				return nil, e
			}
		}
		if r.Values == nil {
			r.Values = M{}
		}
		creator := r.Actor.CreatedBy
		if r.Human {
			creator = "manual"
		} else if creator == "" {
			creator = "rewind-assistant"
		}
		if e = r.row("INSERT INTO editorial_jobs(owner_id,title,instructions,formats,profile,overrides,created_by) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id::text", r.User, r.Title, r.Instructions, r.Formats, data(p), data(r.Values), creator).Scan(&r.Job); e != nil {
			return nil, e
		}
		for i, v := range r.Videos {
			if e = r.exec("INSERT INTO editorial_sources(job_id, video_id, ordinal) VALUES($1,$2,$3)", id(r.Job), id(v), i); e != nil {
				return nil, e
			}
		}
		for i, stage := range []string{"readiness", "discovery", "selection", "editing", "packaging", "validation", "review"} {
			if e = r.exec("INSERT INTO editorial_tasks(job_id,stage,ordinal) VALUES($1,$2,$3)", id(r.Job), stage, i); e != nil {
				return nil, e
			}
		}
		for _, v := range r.Projects {
			if e = r.attach(v); e != nil {
				return nil, e
			}
		}
	}
	j, e := r.job()
	if e != nil {
		return nil, e
	}
	job := id(r.Job)
	switch r.op {
	case "create_clipping_job", "get_clipping_job":
		if j["sources"], e = r.list(`SELECT jsonb_build_object('video_id',v.id,'title',v.title,'duration_seconds',v.duration_seconds,'has_media',COALESCE(v.video_path,'')<>'') FROM editorial_sources es JOIN videos v ON v.id=es.video_id WHERE job_id=$1 ORDER BY ordinal`, job); e != nil {
			return nil, e
		}
		tasks, e := r.tasks()
		if e != nil {
			return nil, e
		}
		j["tasks"] = tasks
		if j["runs"], e = r.list("SELECT jsonb_build_object('id',a.id,'status',a.status,'calls',a.calls,'joined_at',r.joined_at) FROM editorial_runs r JOIN agent_runs a ON a.id=r.run_id WHERE r.job_id=$1 AND a.user_id=$2 ORDER BY joined_at DESC LIMIT $3", job, r.User, r.Limit); e != nil {
			return nil, e
		}
		for _, t := range tasks {
			if t["status"] != "complete" {
				j["next_action"] = t["stage"]
				break
			}
		}
		if j["candidates"], e = r.list("SELECT to_jsonb(c) FROM editorial_candidates c WHERE job_id=$1 ORDER BY updated_at DESC,id LIMIT $2 OFFSET $3", job, r.Limit, r.Offset); e != nil {
			return nil, e
		}
		if j["projects"], e = r.projects(); e != nil {
			return nil, e
		}
		if j["events"], e = r.list("SELECT to_jsonb(e)-'result'-'digest'-'request_key' FROM editorial_events e WHERE job_id=$1 ORDER BY id DESC LIMIT $2", job, r.Limit); e != nil {
			return nil, e
		}
		if r.Options["compact"] == true {
			profile, _ := j["profile"].(M)
			summary := M{"job_id": r.Job, "id": r.Job, "created_by": j["created_by"], "title": j["title"], "instructions": j["instructions"], "status": j["status"], "reason": j["reason"], "revision": j["revision"], "formats": j["formats"], "preferences": profile["values"], "next_action": j["next_action"], "sources": j["sources"], "human_review": true}
			for _, t := range tasks {
				if t["stage"] == j["next_action"] {
					summary["next_task"] = t
					break
				}
			}
			projects := []M{}
			for _, item := range j["projects"].([]M) {
				projects = append(projects, M{"project_id": item["id"], "created_by": item["created_by"], "title": item["title"], "revision": item["revision"], "status": item["review_status"]})
			}
			summary["projects"] = projects
			var count int
			if e := r.row("SELECT count(*) FROM editorial_candidates WHERE job_id=$1", job).Scan(&count); e != nil {
				return nil, e
			}
			summary["candidate_count"] = count
			return summary, nil
		}
		return j, nil
	case "get_clipping_job_tasks":
		items, e := r.tasks()
		return M{"items": items}, e
	case "update_clipping_job", "complete_clipping_job":
		if j["status"] == "complete" || j["status"] == "cancelled" {
			return nil, Conflict
		}
		if int64(j["revision"].(float64)) != r.Revision {
			return nil, Conflict
		}
		if r.Status == "" {
			r.Status = str(j["status"])
		}
		if !contains([]string{"active", "paused", "blocked", "cancelled", "failed"}, r.Status) {
			return nil, errors.New("invalid job state")
		}
		if r.Status != "active" && strings.TrimSpace(r.Reason) == "" {
			return nil, errors.New("give a reason and recovery instructions")
		}
		if r.op == "complete_clipping_job" {
			if len(r.Projects) > 0 || r.Values != nil || r.Refresh || r.Preset != "" {
				return nil, errors.New("save assignment changes before completing")
			}
			if e = r.exec("SELECT p.id FROM stitch_projects p JOIN editorial_deliverables d ON d.project_id=p.id WHERE d.job_id=$1 ORDER BY p.id FOR SHARE OF p", job); e != nil {
				return nil, e
			}
			var count, open int
			if e = r.row(`SELECT count(*),count(*) FILTER(WHERE (p.review_status='dropped' OR (p.review_status='upload' AND p.upload_ready_revision=p.revision) OR coalesce(p.youtube_video_id,'')<>'') IS NOT TRUE) FROM editorial_deliverables d JOIN stitch_projects p ON p.id=d.project_id WHERE job_id=$1`, job).Scan(&count, &open); e != nil {
				return nil, e
			}
			if count == 0 || open > 0 {
				return nil, errors.New("reconcile all deliverables with human review first")
			}
			r.Status = "complete"
			r.Reason = fmt.Sprintf("%d deliverables reconciled. %s", count, r.Reason)
		}
		p := j["profile"].(M)
		overrides := j["overrides"].(M)
		if r.Refresh || r.Values != nil || r.Preset != "" {
			if r.Preset == "" {
				r.Preset = str(p["preset"])
			}
			if r.Show == "" {
				r.Show = str(p["show_id"])
			}
			if e = r.row("SELECT video_id::text FROM editorial_sources WHERE job_id=$1 AND ordinal=0", job).Scan(&r.Video); e != nil {
				return nil, e
			}
			merge(overrides, r.Values)
			r.Values = overrides
			r.Refresh = true
			p, e = r.resolved()
			if e != nil {
				return nil, e
			}
		}
		if r.Preview {
			return M{"before": j["profile"], "after": p, "revision": r.Revision}, nil
		}
		for _, v := range r.Projects {
			if e = r.attach(v); e != nil {
				return nil, e
			}
		}
		if r.Status != "active" {
			if e = r.exec("UPDATE agent_runs a SET cancel_requested=true FROM editorial_runs er WHERE er.job_id=$1 AND a.id=er.run_id AND a.status IN ('queued','running','waiting_capacity','waiting_input','waiting_approval')", job); e != nil {
				return nil, e
			}
			if e = r.exec("UPDATE editorial_tasks SET status=CASE WHEN $2='complete' THEN 'complete' ELSE 'pending' END,holder=NULL,lease_until=NULL,revision=revision+1 WHERE job_id=$1 AND status<>'complete'", job, r.Status); e != nil {
				return nil, e
			}
		}
		return r.change(`UPDATE editorial_jobs AS j SET status=$3,reason=$4,profile=$5,overrides=$6,revision=revision+1,updated_at=now() WHERE id=$1 AND revision=$2 RETURNING to_jsonb(j)`, job, r.Revision, r.Status, r.Reason, data(p), data(overrides))
	}
	if j["status"] != "active" {
		return nil, Conflict
	}
	if e = r.row("SELECT status FROM editorial_jobs WHERE id=$1 AND status='active' FOR SHARE", job).Scan(&r.Status); e != nil {
		return nil, Conflict
	}
	if r.op == "claim_clipping_task" {
		return r.change(`UPDATE editorial_tasks AS t SET holder=$3,status='claimed',lease_until=now()+interval '10 minutes',revision=revision+1 WHERE id=$1 AND job_id=$2 AND revision=$4 AND (status='pending' OR (status='claimed' AND lease_until<=now())) RETURNING to_jsonb(t)`, id(r.Task), job, r.Identity, r.Revision)
	}
	done := r.op == "complete_clipping_task"
	if r.Checkpoint == nil {
		r.Checkpoint = M{}
	}
	return r.change(`UPDATE editorial_tasks AS t SET checkpoint=checkpoint||$5::jsonb,revision=revision+1,lease_until=CASE WHEN $6 THEN NULL ELSE now()+interval '10 minutes' END,status=CASE WHEN $6 THEN 'complete' ELSE 'claimed' END WHERE id=$1 AND job_id=$2 AND holder=$3 AND revision=$4 AND status='claimed' AND lease_until>now() RETURNING to_jsonb(t)`, id(r.Task), job, r.Identity, r.Revision, data(r.Checkpoint), done)
}
func (r *request) source(v string) (*db.EditorialSourceRow, error) {
	row, e := r.q.EditorialSource(r, id(v))
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, Missing
	}
	return row, e
}
