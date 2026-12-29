package editorial

import (
	"errors"
	"strings"
	"thirdcoast.systems/rewind/internal/stitch"
)

func (r *request) examples() (M, error) {
	rows, e := r.list(`SELECT jsonb_build_object('project_id',p.id,'title',p.title,'variants',p.variants,'thumbnail_id',p.thumbnail_id,'revision',p.revision,'height',p.document->'height','width',p.document->'width','web_path','/stitch/'||p.id) FROM stitch_projects p WHERE (p.review_status='upload' AND p.upload_ready_revision=p.revision OR coalesce(p.youtube_video_id,'')<>'') AND p.archived_at IS NULL AND `+accessSQL+` AND ($1::uuid IS NULL OR EXISTS(SELECT 1 FROM stitch_source_coverage sc JOIN videos v ON v.id=sc.video_id JOIN videos orig ON orig.id=$1 WHERE sc.project_id=p.id AND (v.id=orig.id OR v.channel_row_id=orig.channel_row_id OR v.show_creator_id=orig.show_creator_id))) ORDER BY p.updated_at DESC,p.id LIMIT $3 OFFSET $4`, id(r.Video), r.User, r.Limit, r.Offset)
	return M{"items": rows}, e
}
func (r *request) feedback() (M, error) {
	switch r.op {
	case "get_approved_examples":
		return r.examples()
	case "get_pending_revisions":
		rows, e := r.list(`SELECT jsonb_build_object('project_id',p.id,'title',p.title,'revision',p.revision,'note',p.review_note,'note_version',p.review_note_version,'marks',p.review_marks,'categories',f.categories,'scope',f.scope,'web_path','/stitch/'||p.id) FROM stitch_projects p LEFT JOIN editorial_feedback f ON f.project_id=p.id AND f.note_version=p.review_note_version WHERE `+accessSQL+` AND p.archived_at IS NULL AND p.review_status='' AND p.review_note<>'' AND p.review_response_revision IS NULL AND COALESCE(p.youtube_video_id,'')='' AND NOT EXISTS(SELECT 1 FROM youtube_uploads u WHERE u.project_id=p.id AND u.status='uploaded') AND ($1::uuid IS NULL OR EXISTS(SELECT 1 FROM editorial_deliverables d WHERE d.project_id=p.id AND d.job_id=$1)) ORDER BY p.updated_at DESC,p.id LIMIT $3 OFFSET $4`, id(r.Job), r.User, r.Limit, r.Offset)
		return M{"items": rows}, e
	case "get_editorial_feedback":
		rows, e := r.list(`SELECT to_jsonb(f)||jsonb_build_object('title',p.title) FROM editorial_feedback f LEFT JOIN stitch_projects p ON p.id=f.project_id WHERE ((p.id IS NOT NULL AND `+accessSQL+`) OR (f.project_id IS NULL AND (f.author_id=$2 OR $6::boolean))) AND ($1::uuid IS NULL OR f.project_id=$1) AND ($3::uuid IS NULL OR f.job_id=$3) ORDER BY f.created_at DESC,f.id LIMIT $4 OFFSET $5`, id(r.Project), r.User, id(r.Job), r.Limit, r.Offset, r.Profiles)
		return M{"items": rows}, e
	}
	if r.Project == "" || strings.TrimSpace(r.Reason) == "" {
		return nil, errors.New("project_id and reason required")
	}
	p := id(r.Project)
	var rev int64
	if e := r.row("SELECT revision FROM stitch_projects WHERE id=$1 FOR UPDATE", p).Scan(&rev); e != nil || rev != r.Revision {
		return nil, Conflict
	}
	if r.op == "respond_to_revision" {
		result, e := stitch.ResubmitReviewWithResponse(r, r.q, p, r.User, r.Reason, r.Note, r.Revision)
		if e != nil {
			return nil, e
		}
		return M{"project_id": r.Project, "revision": rev, "review_status": result.Status}, nil
	}
	if !r.Human {
		return nil, Denied
	}
	if r.Scope == "" {
		r.Scope = "project"
	}
	if !contains([]string{"project", "assignment", "format", "show", "installation"}, r.Scope) {
		return nil, errors.New("unknown feedback scope")
	}
	for _, c := range r.Categories {
		if !contains(strings.Fields("too_short too_long missing_context missing_payoff weak_opening weak_title bad_thumbnail framing captions audio excessive_censorship content missing_commentary other"), c) {
			return nil, errors.New("unknown feedback category")
		}
	}
	if len(r.Categories) == 0 {
		r.Categories = []string{"other"}
	}
	if _, e := stitch.LeaveReviewNote(r, r.q, p, r.User, r.Reason); e != nil {
		return nil, e
	}
	return r.one(`INSERT INTO editorial_feedback AS f(project_id,job_id,author_id,project_revision,note_version,categories,scope,note,marks,state)
 SELECT id,$2,$3,revision,review_note_version,$4,$5,review_note,review_marks,'pending' FROM stitch_projects WHERE id=$1
 ON CONFLICT(project_id,note_version) DO UPDATE SET categories=excluded.categories,scope=excluded.scope,job_id=excluded.job_id RETURNING to_jsonb(f)`, p, id(r.Job), r.User, r.Categories, r.Scope)
}
