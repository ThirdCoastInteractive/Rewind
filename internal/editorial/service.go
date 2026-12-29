// Package editorial owns the self-hosted clipping workflow. Transports supply a
// verified actor and a narrow bridge to the existing media operations.
package editorial

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"slices"
	"strings"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
	"time"
)

type M = map[string]any
type Range struct {
	ClaimID string `json:"claim_id,omitempty" jsonschema:"When reserved, pass the claim_range ID for this source span."`
	Video   string `json:"video_id"`
	Start   int64  `json:"start_us"`
	End     int64  `json:"end_us"`
	Role    string `json:"role,omitempty"`
}
type Candidate struct {
	Title    string  `json:"title"`
	Format   string  `json:"format"`
	State    string  `json:"state,omitempty"`
	Ranges   []Range `json:"ranges"`
	Evidence M       `json:"evidence,omitempty" jsonschema:"Premise, hook, payoff, speakers, callbacks, context IDs, flags, frames, concerns, parent, decision and reason"`
}
type Input struct {
	Model        string           `json:"model,omitempty"`
	Role         string           `json:"role,omitempty"`
	Level        string           `json:"level,omitempty"`
	DownloadID   string           `json:"download_id,omitempty"`
	Preferences  M                `json:"preferences,omitempty"`
	Video        string           `json:"video_id,omitempty"`
	Videos       []string         `json:"video_ids,omitempty"`
	Creator      string           `json:"creator_id,omitempty"`
	Show         string           `json:"show_id,omitempty"`
	Channel      string           `json:"channel_id,omitempty"`
	Scope        string           `json:"scope,omitempty"`
	Target       string           `json:"target,omitempty"`
	Values       M                `json:"values,omitempty" jsonschema:"Partial preferences. Null fields inherit."`
	Preset       string           `json:"preset,omitempty"`
	Source       string           `json:"wiki_slug,omitempty"`
	Job          string           `json:"job_id,omitempty"`
	Title        string           `json:"title,omitempty"`
	Formats      []string         `json:"formats,omitempty"`
	Instructions string           `json:"instructions,omitempty"`
	Status       string           `json:"status,omitempty"`
	Reason       string           `json:"reason,omitempty"`
	Task         string           `json:"task_id,omitempty"`
	Checkpoint   M                `json:"checkpoint,omitempty"`
	CandidateID  string           `json:"candidate_id,omitempty"`
	Candidates   []Candidate      `json:"candidates,omitempty"`
	Project      string           `json:"project_id,omitempty"`
	Projects     []string         `json:"project_ids,omitempty"`
	Compare      []string         `json:"compare_project_ids,omitempty"`
	Feedback     string           `json:"feedback_id,omitempty"`
	Categories   []string         `json:"categories,omitempty"`
	Note         int64            `json:"expected_note_version,omitempty"`
	Revision     int64            `json:"expected_revision,omitempty"`
	Restore      int64            `json:"restore_revision,omitempty"`
	Revisions    map[string]int64 `json:"revisions,omitempty"`
	Key          string           `json:"operation_key,omitempty" jsonschema:"Unique key required for changes. Repeat only the identical request."`
	Preview      bool             `json:"preview,omitempty"`
	Refresh      bool             `json:"refresh_profile,omitempty"`
	Ranges       []Range          `json:"ranges,omitempty"`
	At           int64            `json:"at_us,omitempty"`
	Options      M                `json:"options,omitempty"`
	Limit        int              `json:"limit,omitempty"`
	Offset       int              `json:"offset,omitempty"`
}
type Actor struct {
	CreatedBy                      string
	User                           pgtype.UUID
	Identity                       string
	Write, Profiles, Human, Models bool
}
type Bridge func(context.Context, string, M) (M, error)
type Service struct {
	DB         *db.DatabaseConnection
	Media      Bridge
	PreviewURL func(string, time.Time) (string, error)
}
type request struct {
	context.Context
	*Service
	Actor
	Input
	tx pgx.Tx
	q  *db.Queries
	op string
}

var Conflict = errors.New("stale revision or unavailable task, refresh and retry")
var Denied = errors.New("permission denied")
var Missing = errors.New("resource unavailable")

func id(s string) pgtype.UUID { var u pgtype.UUID; _ = u.Scan(s); return u }
func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func data(v any) []byte { b, _ := json.Marshal(v); return b }
func object(b []byte) M {
	m := M{}
	_ = json.Unmarshal(b, &m)
	if m == nil {
		return M{}
	}
	return m
}
func (r *request) row(s string, a ...any) pgx.Row { return r.tx.QueryRow(r, s, a...) }
func (r *request) list(s string, a ...any) ([]M, error) {
	rows, e := r.tx.Query(r, s, a...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []M{}
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		out = append(out, object(b))
	}
	return out, rows.Err()
}
func (r *request) one(s string, a ...any) (M, error) {
	var b []byte
	e := r.row(s, a...).Scan(&b)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, Missing
	}
	return object(b), e
}
func (r *request) change(s string, a ...any) (M, error) {
	v, e := r.one(s, a...)
	if errors.Is(e, Missing) {
		return nil, Conflict
	}
	return v, e
}
func (r *request) exec(s string, a ...any) error { _, e := r.tx.Exec(r, s, a...); return e }
func (r *request) media(op string, a M) (M, error) {
	if r.Media == nil {
		return nil, errors.New("media service unavailable")
	}
	ctx, cancel := context.WithTimeout(r.Context, 90*time.Second)
	defer cancel()
	return r.Media(ctx, op, a)
}
func (s *Service) Run(ctx context.Context, actor Actor, op string, a Input) (M, error) {
	spec, ok := Catalog[op]
	if !ok || plugin.LiveIngest() != nil || !actor.User.Valid || actor.Identity == "" {
		return nil, Denied
	}
	write := spec.Write && !(a.Preview && (op == "extend_stitch_project" || op == "update_clipping_job" || op == "update_clipping_profile"))
	if spec.Group == "models" && (spec.Write || op == "plan_model_download") && op != "consult_processing_model" && !actor.Models {
		return nil, Denied
	}
	if spec.Write && !actor.Write {
		return nil, Denied
	}
	if (op == "update_clipping_profile" || op == "restore_profile_revision") && !actor.Profiles {
		return nil, Denied
	}
	if write && (strings.TrimSpace(a.Key) == "" || len(a.Key) > 200) {
		return nil, errors.New("operation_key required (1–200 characters)")
	}
	if a.Limit < 1 || a.Limit > 100 {
		a.Limit = 40
	}
	if a.Offset < 0 || a.Offset > 1000000 {
		return nil, errors.New("invalid offset")
	}
	for _, v := range append(append(append([]string{a.Video, a.Creator, a.Show, a.Channel, a.Project, a.Job, a.Feedback, a.CandidateID, a.Task}, a.Videos...), a.Projects...), a.Compare...) {
		if v != "" && !id(v).Valid {
			return nil, errors.New("invalid identifier")
		}
	}
	if len(a.Projects) > 100 || len(a.Candidates) > 100 || len(a.Ranges) > 100 || len(a.Videos) > 100 {
		return nil, errors.New("batch limit is 100")
	}
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(context.Background())
	r := &request{ctx, s, actor, a, tx, db.New(tx), op}
	hash := fmt.Sprintf("%x", sha256.Sum256(data([]any{op, a})))
	if write {
		if e = r.exec("SELECT pg_advisory_xact_lock(hashtextextended($1,0))", actor.User.String()+actor.Identity+a.Key); e != nil {
			return nil, e
		}
		var b []byte
		var prior string
		e = r.row("SELECT digest,result FROM editorial_events WHERE user_id=$1 AND actor=$2 AND request_key=$3", actor.User, actor.Identity, a.Key).Scan(&prior, &b)
		if e == nil {
			if prior != hash {
				return nil, Conflict
			}
			return object(b), nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return nil, e
		}
	}
	if a.Job != "" {
		if write {
			lock := " FOR SHARE"
			changing := op == "update_clipping_job" || op == "complete_clipping_job"
			if changing {
				lock = " FOR UPDATE"
			}
			var state string
			if e = r.row("SELECT status FROM editorial_jobs WHERE id=$1 AND owner_id=$2"+lock, id(a.Job), actor.User).Scan(&state); e != nil {
				if errors.Is(e, pgx.ErrNoRows) {
					return nil, Missing
				}
				return nil, e
			}
			if !changing && state != "active" && op != "cancel_project_preview" {
				return nil, Conflict
			}
		} else if _, e = r.job(); e != nil {
			return nil, e
		}
	}
	if a.Project != "" {
		if e = r.access(a.Project); e != nil {
			return nil, e
		}
	}
	out, e := r.run()
	if e != nil {
		return nil, e
	}
	if write {
		if e = r.exec("INSERT INTO editorial_events(user_id,actor,job_id,operation,request_key,digest,result) VALUES($1,$2,$3,$4,$5,$6,$7)", actor.User, actor.Identity, id(r.Job), op, a.Key, hash, data(out)); e != nil {
			return nil, e
		}
		if e = r.exec("SELECT pg_notify('editorial_changed',$1)", actor.User.String()); e != nil {
			return nil, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	return out, nil
}
func (r *request) access(p string) error {
	var ok bool
	e := r.row("SELECT EXISTS(SELECT 1 FROM stitch_projects p WHERE p.id=$1 AND "+accessSQL+")", id(p), r.User).Scan(&ok)
	if e != nil {
		return e
	}
	if !ok {
		return Missing
	}
	return nil
}

const accessSQL = "(p.created_by=$2 OR EXISTS(SELECT 1 FROM stitch_project_grants g WHERE g.project_id=p.id AND g.user_id=$2 AND role='editor'))"

func (r *request) run() (M, error) {
	switch Catalog[r.op].Group {
	case "models":
		return r.models()
	case "clipping-profiles":
		return r.profile()
	case "clipping-jobs":
		return r.jobs()
	case "editorial-candidates":
		return r.candidates()
	case "episodes":
		return r.coverage()
	case "editorial-feedback":
		return r.feedback()
	case "review-batches", "validation":
		return r.validate()
	case "setup", "agent-connections":
		return r.diagnostics()
	default:
		return r.edits()
	}
}
func contains(list []string, s string) bool { return slices.Contains(list, s) }
