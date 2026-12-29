// Package voicecampaign persists explicitly authorized, show-scoped voice work.
package voicecampaign

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

var ErrNotFound = errors.New("voice campaign not found")
var ErrInvalid = errors.New("invalid voice campaign")
var ErrBusy = errors.New("voice stage already owned or running")
var ErrCancelled = errors.New("voice campaign stopped")

const lockID = int64(8261570143)

type Request struct {
	ShowID       string
	PersonID     string
	ScanExisting bool
	AutoNew      bool
	MaxVideos    int
}
type Status struct {
	ID, ShowID, ShowName, PersonID, State, CurrentVideoTitle, LastError string
	AutoNew, Paused                                                     bool
	MaxVideos, Selected, Pending, Running, Completed, Failed, Cancelled int
}
type PreviewResult struct{ Eligible, Existing int }
type Service struct{ db *db.DatabaseConnection }

func New(dbc *db.DatabaseConnection) *Service { return &Service{db: dbc} }

type scopeKey struct{}

func WithScope(ctx context.Context) context.Context { return context.WithValue(ctx, scopeKey{}, true) }
func Scoped(ctx context.Context) bool               { v, _ := ctx.Value(scopeKey{}).(bool); return v }
func id(raw string) (pgtype.UUID, error) {
	u, e := uuid.Parse(strings.TrimSpace(raw))
	if e != nil {
		return pgtype.UUID{}, fmt.Errorf("%w: invalid UUID", ErrInvalid)
	}
	return pgtype.UUID{Bytes: u, Valid: true}, nil
}
func tenant(ctx context.Context) (pgtype.UUID, bool, error) {
	raw, scoped := plugin.TenantScope(ctx)
	if !scoped {
		return pgtype.UUID{Valid: true}, false, nil
	}
	u, e := id(raw)
	return u, true, e
}
func normalize(req Request) (Request, error) {
	if req.MaxVideos == 0 {
		req.MaxVideos = 20
	}
	if req.MaxVideos < 1 || req.MaxVideos > 100 {
		return req, fmt.Errorf("%w: max_videos must be 1..100", ErrInvalid)
	}
	return req, nil
}
func (s *Service) begin(ctx context.Context) (pgx.Tx, error) {
	tx, e := s.db.Begin(ctx)
	if e != nil {
		return nil, e
	}
	if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lockID); e != nil {
		tx.Rollback(ctx)
		return nil, e
	}
	return tx, nil
}
func (s *Service) validate(ctx context.Context, actor pgtype.UUID, req Request) (Request, pgtype.UUID, pgtype.UUID, pgtype.UUID, bool, error) {
	req, e := normalize(req)
	if e != nil {
		return req, pgtype.UUID{}, pgtype.UUID{}, pgtype.UUID{}, false, e
	}
	if !actor.Valid {
		return req, pgtype.UUID{}, pgtype.UUID{}, pgtype.UUID{}, false, ErrNotFound
	}
	show, e := id(req.ShowID)
	if e != nil {
		return req, show, pgtype.UUID{}, pgtype.UUID{}, false, e
	}
	var person pgtype.UUID
	if req.PersonID != "" {
		person, e = id(req.PersonID)
		if e != nil {
			return req, show, person, pgtype.UUID{}, false, e
		}
	}
	tn, scoped, e := tenant(ctx)
	if e != nil {
		return req, show, person, tn, scoped, e
	}
	var ok bool
	e = func() error {
		v, err := sqlcQueries(s.db.Pool).ServiceValidateArgs(ctx, show, person, actor)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&ok, v); err != nil {
			return err
		}
		return nil
	}()
	if e == nil && !ok {
		e = fmt.Errorf("%w: choose a known show association", ErrInvalid)
	}
	return req, show, person, tn, scoped, e
}

const eligibleVideos = `SELECT v.id FROM videos v WHERE EXISTS(SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=$1) AND (NOT $2 OR v.tenant_id=$3) AND NULLIF(btrim(v.video_path),'') IS NOT NULL ORDER BY v.created_at DESC,v.id LIMIT $4`

func (s *Service) Preview(ctx context.Context, actor pgtype.UUID, req Request) (PreviewResult, error) {
	req, show, _, tn, scoped, e := s.validate(ctx, actor, req)
	if e != nil {
		return PreviewResult{}, e
	}
	var n int
	e = s.db.Pool.QueryRow(ctx, `SELECT count(*) FROM (`+eligibleVideos+`) selected`, show, scoped, tn, req.MaxVideos).Scan(&n)
	existing := 0
	if req.ScanExisting {
		existing = n
	}
	return PreviewResult{Eligible: n, Existing: existing}, e
}
func (s *Service) Start(ctx context.Context, actor pgtype.UUID, req Request) (Status, error) {
	req, show, person, tn, scoped, e := s.validate(ctx, actor, req)
	if e != nil {
		return Status{}, e
	}
	if !req.ScanExisting && !req.AutoNew {
		return Status{}, fmt.Errorf("%w: choose existing episodes or new episodes", ErrInvalid)
	}
	tx, e := s.begin(ctx)
	if e != nil {
		return Status{}, e
	}
	defer tx.Rollback(ctx)
	var campaign pgtype.UUID
	e = func() error {
		v, err := sqlcQueries(tx).ServiceStartArgs(ctx, actor, show, person, tn, scoped)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&campaign, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(e, pgx.ErrNoRows) {
		var count int
		if e = func() error {
			v, err := sqlcQueries(tx).ServiceStart2Args(ctx, actor)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&count, v); err != nil {
				return err
			}
			return nil
		}(); e != nil {
			return Status{}, e
		}
		if count >= 5 {
			return Status{}, fmt.Errorf("%w: at most five active scopes", ErrInvalid)
		}
		e = func() error {
			v, err := sqlcQueries(tx).ServiceStart3Args(ctx, actor, tn, scoped, show, person, req.AutoNew, req.MaxVideos)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&campaign, v); err != nil {
				return err
			}
			return nil
		}()
	} else if e == nil {
		e = sqlcQueries(tx).ServiceStart4Args(ctx, campaign, req.AutoNew)
	}
	if e != nil {
		return Status{}, e
	}
	if req.ScanExisting {
		_, e = tx.Exec(ctx, `INSERT INTO voice_campaign_targets(campaign_id,video_id,origin) SELECT $5,selected.id,'existing' FROM (`+eligibleVideos+`) selected ON CONFLICT(campaign_id,video_id) DO NOTHING`, show, scoped, tn, req.MaxVideos, campaign)
		if e != nil {
			return Status{}, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return Status{}, e
	}
	return s.Get(ctx, actor, uuid.UUID(campaign.Bytes).String())
}

const statusQuery = `WITH chosen AS (SELECT c.* FROM voice_campaigns c WHERE EXISTS(SELECT 1 FROM users actor WHERE actor.id=$1 AND actor.enabled AND actor.deleted_at IS NULL AND (c.user_id=actor.id OR (actor.role='admin' AND c.tenant_scoped=$4 AND c.tenant_id=$5))) AND ($2::uuid IS NULL OR c.id=$2) AND ($3::uuid IS NULL OR c.show_id=$3) AND (NOT $4 OR (c.tenant_scoped AND c.tenant_id=$5)) ORDER BY c.created_at DESC LIMIT 20)
SELECT c.id::text,c.show_id::text,cr.name,COALESCE(c.person_id::text,''),c.state,c.auto_new,c.max_videos,c.last_error,
 count(t.id)::int,count(t.id) FILTER(WHERE t.state='pending')::int,count(t.id) FILTER(WHERE t.state='running')::int,count(t.id) FILTER(WHERE t.state='completed')::int,count(t.id) FILTER(WHERE t.state='failed')::int,count(t.id) FILTER(WHERE t.state='cancelled')::int,COALESCE(max(v.title) FILTER(WHERE t.state='running'),'')
FROM chosen c JOIN creators cr ON cr.id=c.show_id LEFT JOIN voice_campaign_targets t ON t.campaign_id=c.id LEFT JOIN videos v ON v.id=t.video_id
GROUP BY c.id,c.show_id,cr.name,c.person_id,c.state,c.auto_new,c.max_videos,c.last_error,c.created_at ORDER BY c.created_at DESC`

func (s *Service) list(ctx context.Context, actor, campaign, show pgtype.UUID) ([]Status, error) {
	tn, scoped, e := tenant(ctx)
	if e != nil {
		return nil, e
	}
	rows, e := sqlcQueries(s.db.Pool).StatusArgs(ctx, actor, campaign, show, scoped, tn)
	if e != nil {
		return nil, e
	}
	out := []Status{}
	for _, sqlcRow := range rows {
		var x Status
		if e = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&x.ID, sqlcRow.CID); err != nil {
				return err
			}
			if err := sqlcAssign(&x.ShowID, sqlcRow.CShowID); err != nil {
				return err
			}
			if err := sqlcAssign(&x.ShowName, sqlcRow.Name); err != nil {
				return err
			}
			if err := sqlcAssign(&x.PersonID, sqlcRow.Coalesce); err != nil {
				return err
			}
			if err := sqlcAssign(&x.State, sqlcRow.State); err != nil {
				return err
			}
			if err := sqlcAssign(&x.AutoNew, sqlcRow.AutoNew); err != nil {
				return err
			}
			if err := sqlcAssign(&x.MaxVideos, sqlcRow.MaxVideos); err != nil {
				return err
			}
			if err := sqlcAssign(&x.LastError, sqlcRow.LastError); err != nil {
				return err
			}
			if err := sqlcAssign(&x.Selected, sqlcRow.Column9); err != nil {
				return err
			}
			if err := sqlcAssign(&x.Pending, sqlcRow.Column10); err != nil {
				return err
			}
			if err := sqlcAssign(&x.Running, sqlcRow.Column11); err != nil {
				return err
			}
			if err := sqlcAssign(&x.Completed, sqlcRow.Column12); err != nil {
				return err
			}
			if err := sqlcAssign(&x.Failed, sqlcRow.Column13); err != nil {
				return err
			}
			if err := sqlcAssign(&x.Cancelled, sqlcRow.Column14); err != nil {
				return err
			}
			if err := sqlcAssign(&x.CurrentVideoTitle, sqlcRow.Coalesce_2); err != nil {
				return err
			}
			return nil
		}(); e != nil {
			return nil, e
		}
		x.Paused = x.State == "paused"
		out = append(out, x)
	}
	return out, e
}
func (s *Service) List(ctx context.Context, actor pgtype.UUID, showRaw string) ([]Status, error) {
	var show pgtype.UUID
	var e error
	if showRaw != "" {
		show, e = id(showRaw)
		if e != nil {
			return nil, e
		}
	}
	return s.list(ctx, actor, pgtype.UUID{}, show)
}
func (s *Service) Get(ctx context.Context, actor pgtype.UUID, raw string) (Status, error) {
	campaign, e := id(raw)
	if e != nil {
		return Status{}, e
	}
	rows, e := s.list(ctx, actor, campaign, pgtype.UUID{})
	if e != nil {
		return Status{}, e
	}
	if len(rows) == 0 {
		return Status{}, ErrNotFound
	}
	return rows[0], nil
}
func (s *Service) SetPaused(ctx context.Context, actor pgtype.UUID, raw string, paused bool) (Status, error) {
	state := "active"
	if paused {
		state = "paused"
	}
	return s.control(ctx, actor, raw, state)
}
func (s *Service) Cancel(ctx context.Context, actor pgtype.UUID, raw string) (Status, error) {
	return s.control(ctx, actor, raw, "cancelled")
}
func (s *Service) control(ctx context.Context, actor pgtype.UUID, raw, state string) (Status, error) {
	campaign, e := id(raw)
	if e != nil {
		return Status{}, e
	}
	if _, e = s.Get(ctx, actor, raw); e != nil {
		return Status{}, e
	}
	tn, scoped, e := tenant(ctx)
	if e != nil {
		return Status{}, e
	}
	tx, e := s.begin(ctx)
	if e != nil {
		return Status{}, e
	}
	defer tx.Rollback(ctx)
	tag, e := sqlcQueries(tx).ServiceControlArgs(ctx, campaign, actor, state, scoped, tn)
	if e != nil {
		return Status{}, e
	}
	if tag == 0 {
		return Status{}, ErrCancelled
	}
	if state != "active" {
		jobState := "paused"
		targetState := "pending"
		if state == "cancelled" {
			jobState = "cancelled"
			targetState = "cancelled"
		}
		e = sqlcQueries(tx).ServiceControl2Args(ctx, campaign, jobState)
		if e != nil {
			return Status{}, e
		}
		e = sqlcQueries(tx).ServiceControl3Args(ctx, campaign, state)
		if e != nil {
			return Status{}, e
		}
		e = sqlcQueries(tx).ServiceControl4Args(ctx, campaign, targetState)
		if e != nil {
			return Status{}, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return Status{}, e
	}
	return s.Get(ctx, actor, raw)
}

// Refresh only discovers post-opt-in episodes; a completed existing snapshot never refills.
func (s *Service) Refresh(ctx context.Context) error {
	tx, e := s.begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	e = sqlcQueries(tx).ServiceRefresh(ctx)
	if e != nil {
		return e
	}
	e = sqlcQueries(tx).ServiceRefresh2(ctx)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}

type Task struct {
	ID, CampaignID, VideoID, Lease, PreviousJobID, ActorID pgtype.UUID
	TenantID                                               string
	TenantScoped                                           bool
	Attempts                                               int
	Origin, ActorRole                                      string
}

func (s *Service) Next(ctx context.Context) (Task, error) {
	tx, e := s.begin(ctx)
	if e != nil {
		return Task{}, e
	}
	defer tx.Rollback(ctx)
	e = sqlcQueries(tx).ServiceNext(ctx)
	if e != nil {
		return Task{}, e
	}
	e = sqlcQueries(tx).ServiceNext2(ctx)
	if e != nil {
		return Task{}, e
	}
	var t Task
	e = func() error {
		v, err := sqlcQueries(tx).ServiceNext3(ctx)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&t.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&t.CampaignID, v.CampaignID); err != nil {
			return err
		}
		if err = sqlcAssign(&t.VideoID, v.VideoID); err != nil {
			return err
		}
		if err = sqlcAssign(&t.Lease, v.LeaseToken); err != nil {
			return err
		}
		if err = sqlcAssign(&t.PreviousJobID, v.StageJobID); err != nil {
			return err
		}
		if err = sqlcAssign(&t.Attempts, v.Attempts); err != nil {
			return err
		}
		if err = sqlcAssign(&t.Origin, v.Origin); err != nil {
			return err
		}
		return nil
	}()
	if e != nil {
		return Task{}, e
	}
	e = func() error {
		v, err := sqlcQueries(tx).ServiceNext4Args(ctx, t.CampaignID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&t.TenantID, v.CTenantID); err != nil {
			return err
		}
		if err = sqlcAssign(&t.TenantScoped, v.TenantScoped); err != nil {
			return err
		}
		if err = sqlcAssign(&t.ActorID, v.UserID); err != nil {
			return err
		}
		if err = sqlcAssign(&t.ActorRole, v.URole); err != nil {
			return err
		}
		return nil
	}()
	if e != nil {
		return Task{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return Task{}, e
	}
	return t, nil
}
func (s *Service) Heartbeat(ctx context.Context, t Task) (bool, error) {
	tag, e := sqlcQueries(s.db.Pool).ServiceHeartbeatArgs(ctx, t.ID, t.Lease)
	return tag > 0, e
}
func (s *Service) Finish(ctx context.Context, t Task, state, note string, retry time.Duration, attempted bool) error {
	tx, e := s.begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if len(note) > 2000 {
		note = note[:2000]
	}
	var attempts int32
	if attempted {
		attempts = 1
	}
	tag, e := sqlcQueries(tx).ServiceFinishArgs(ctx, t.ID, t.Lease, state, note, int(retry.Seconds()), attempts)
	if e != nil {
		return e
	}
	if tag == 0 {
		return ErrCancelled
	}
	if state == "completed" || state == "failed" || state == "cancelled" {
		e = sqlcQueries(tx).ServiceFinish2Args(ctx, t.ID)
		if e != nil {
			return e
		}
	}
	// Completed stages relinquish their reservation; terminal targets cannot strand work.
	e = sqlcQueries(tx).ServiceFinish3Args(ctx, t.ID, state)
	if e != nil {
		return e
	}
	e = sqlcQueries(tx).ServiceFinish4Args(ctx, t.CampaignID, note)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}

type JobSpec struct{ Kind, InputHash, Model, ModelAlias, Prompt string }

// Assign reserves only a matching idle job. An existing running/manual job is never stolen.
func (s *Service) Assign(ctx context.Context, t Task, spec JobSpec) (pgtype.UUID, error) {
	if spec.Kind != "audio_events" && spec.Kind != "diarize" && spec.Kind != "voice_match" {
		return pgtype.UUID{}, ErrInvalid
	}
	tx, e := s.begin(ctx)
	if e != nil {
		return pgtype.UUID{}, e
	}
	defer tx.Rollback(ctx)
	var active bool
	e = func() error {
		v, err := sqlcQueries(tx).ServiceAssignArgs(ctx, t.ID, t.Lease)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&active, v); err != nil {
			return err
		}
		return nil
	}()
	if e != nil {
		return pgtype.UUID{}, e
	}
	if !active {
		return pgtype.UUID{}, ErrCancelled
	}
	var job, owner pgtype.UUID
	var state, input, prompt, model, lastError string
	created := false
	e = func() error {
		v, err := sqlcQueries(tx).ServiceAssign2Args(ctx, t.VideoID, spec.Kind, spec.InputHash, spec.Prompt, spec.Model, spec.ModelAlias)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&job, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&state, v.Status); err != nil {
			return err
		}
		if err = sqlcAssign(&input, v.InputHash); err != nil {
			return err
		}
		if err = sqlcAssign(&prompt, v.PromptVersion); err != nil {
			return err
		}
		if err = sqlcAssign(&owner, v.VoiceCampaignTargetID); err != nil {
			return err
		}
		if err = sqlcAssign(&lastError, v.LastError); err != nil {
			return err
		}
		if err = sqlcAssign(&model, v.ModelDigest); err != nil {
			return err
		}
		return nil
	}()
	if e == nil {
		if state == "paused" && lastError != "voice campaign paused" {
			return pgtype.UUID{}, ErrBusy
		}
		if state == "processing" || (owner.Valid && owner != t.ID) || input != spec.InputHash || prompt != spec.Prompt || (model != spec.Model && (spec.ModelAlias == "" || model != spec.ModelAlias)) {
			return pgtype.UUID{}, ErrBusy
		}
		if (t.PreviousJobID.Valid && t.PreviousJobID == job) && (state == "cancelled" || state == "failed") {
			return pgtype.UUID{}, fmt.Errorf("%w: prior stage %s", ErrCancelled, state)
		}
		if t.Origin == "new" && ((state == "paused" && lastError != "voice campaign paused") || state == "cancelled") {
			return pgtype.UUID{}, ErrCancelled
		}
	} else if errors.Is(e, pgx.ErrNoRows) {
		e = func() error {
			v, err := sqlcQueries(tx).ServiceAssign3Args(ctx, t.VideoID, spec.Kind, spec.InputHash, spec.Model, spec.Prompt, t.ID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&job, v); err != nil {
				return err
			}
			return nil
		}()
		created = true
		if errors.Is(e, pgx.ErrNoRows) {
			return pgtype.UUID{}, ErrBusy
		}
	}
	if e != nil {
		return pgtype.UUID{}, e
	}
	// Reactivating a terminal or scope-paused row is new work owned by this scope,
	// even when the row itself predates it. Stopping must not leave it claimable.
	if state == "succeeded" || state == "superseded" || state == "failed" || state == "cancelled" || (state == "paused" && lastError == "voice campaign paused") {
		created = true
	}
	e = sqlcQueries(tx).ServiceAssign4Args(ctx, job, t.ID)
	if e != nil {
		return pgtype.UUID{}, e
	}
	e = sqlcQueries(tx).ServiceAssign5Args(ctx, t.ID, t.Lease, job, created)
	if e != nil {
		return pgtype.UUID{}, e
	}
	return job, tx.Commit(ctx)
}
