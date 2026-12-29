// Package feedback stores retry requests shared by creative editor surfaces.
package feedback

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

var ErrNotFound = errors.New("feedback request not found")

// Actor identifies an authenticated collaborator and, for bots, a stable client identity.
type Actor struct {
	UserID, ActorID pgtype.UUID
	Kind, Name      string
}

func (a Actor) id() pgtype.UUID {
	if a.ActorID.Valid {
		return a.ActorID
	}
	return a.UserID
}

// RetryRequest is a human request to revise an existing creative asset.
type RetryRequest struct {
	ID               pgtype.UUID `json:"id"`
	Kind             string      `json:"kind"`
	TargetID         pgtype.UUID `json:"target_id"`
	ProjectID        pgtype.UUID `json:"project_id"`
	Note             string      `json:"note"`
	RequestedBy      pgtype.UUID `json:"requested_by"`
	RequestedAt      time.Time   `json:"requested_at"`
	TargetAuthorKind string      `json:"target_author_kind,omitempty"`
	TargetAuthorID   pgtype.UUID `json:"target_author_id,omitempty"`
	Status           string      `json:"status"`
	Resolution       string      `json:"resolution,omitempty"`
	NewTargetID      pgtype.UUID `json:"new_target_id,omitempty"`
	ResolvedBy       pgtype.UUID `json:"resolved_by,omitempty"`
	ResolvedAt       *time.Time  `json:"resolved_at,omitempty"`
	Comment          string      `json:"comment,omitempty"`
}

// ListFilter restricts retry requests visible within a project.
type ListFilter struct {
	ProjectID    pgtype.UUID
	Kind, Status string
	AuthorID     *pgtype.UUID
	AuthorBotMe  bool
	Limit        int
}

// OverlayTargetResolver verifies an overlay id and returns its canonical project and author.
type OverlayTargetResolver interface {
	ResolveOverlayTarget(context.Context, pgtype.UUID) (pgtype.UUID, string, pgtype.UUID, error)
}

// Service provides the shared retry request API for thumbnails and overlays.
type Service struct {
	db       *db.DatabaseConnection
	projects *stitch.Store
	overlays OverlayTargetResolver
}

// NewService creates a feedback service backed by the shared application database.
func NewService(database *db.DatabaseConnection) *Service {
	return &Service{db: database, projects: stitch.NewStore(database), overlays: newStitchOverlayResolver(database)}
}

// SetOverlayTargetResolver connects feedback to an authoritative overlay lookup.
func (s *Service) SetOverlayTargetResolver(r OverlayTargetResolver) { s.overlays = r }

func (s *Service) authorize(ctx context.Context, a Actor, project pgtype.UUID) error {
	if !a.UserID.Valid || (a.Kind != "human" && a.Kind != "bot") {
		return errors.New("authenticated human or bot actor required")
	}
	if _, err := s.projects.ResolveOwner(ctx, a.UserID, project); err != nil {
		return ErrNotFound
	}
	return nil
}

// RequestRetry creates an open request for a thumbnail or overlay.
func (s *Service) RequestRetry(ctx context.Context, a Actor, kind string, target, project pgtype.UUID, note string) (RetryRequest, error) {
	if kind != "thumbnail" && kind != "overlay" {
		return RetryRequest{}, errors.New("kind must be thumbnail or overlay")
	}
	var authorKind *string
	var authorID pgtype.UUID
	if kind == "thumbnail" {
		thumbnail, err := s.db.Queries(ctx).GetStitchThumbnail(ctx, target)
		if err != nil {
			return RetryRequest{}, ErrNotFound
		}
		actualProject := thumbnail.ProjectID
		if errors.Is(err, pgx.ErrNoRows) {
			return RetryRequest{}, ErrNotFound
		}
		if err != nil {
			return RetryRequest{}, err
		}
		if project.Valid && actualProject != project {
			return RetryRequest{}, ErrNotFound
		}
		project = actualProject
		authorKind = &thumbnail.AuthorKind
		authorID = thumbnail.AuthorID
	} else {
		if s.overlays == nil {
			return RetryRequest{}, errors.New("overlay feedback target resolver is unavailable")
		}
		actualProject, authorKindValue, authorIDValue, e := s.overlays.ResolveOverlayTarget(ctx, target)
		if e != nil || (project.Valid && actualProject != project) {
			return RetryRequest{}, ErrNotFound
		}
		project = actualProject
		authorKind = &authorKindValue
		authorID = authorIDValue
	}
	if err := s.authorize(ctx, a, project); err != nil {
		return RetryRequest{}, err
	}
	dbRequest, err := s.db.Queries(ctx).CreateRetryRequest(ctx, &db.CreateRetryRequestParams{Kind: kind, TargetID: target, ProjectID: project, Note: strings.TrimSpace(note), RequestedBy: a.id(), TargetAuthorKind: authorKind, TargetAuthorID: authorID})
	if err != nil {
		return RetryRequest{}, err
	}
	return fromDBRetry(dbRequest), nil
}

// List returns matching requests after checking project access.
func (s *Service) List(ctx context.Context, a Actor, f ListFilter) ([]RetryRequest, error) {
	if !a.UserID.Valid || (a.Kind != "human" && a.Kind != "bot") {
		return nil, errors.New("authenticated human or bot actor required")
	}
	if f.ProjectID.Valid {
		if err := s.authorize(ctx, a, f.ProjectID); err != nil {
			return nil, err
		}
	}
	if f.Limit < 1 || f.Limit > 200 {
		f.Limit = 100
	}
	if f.Status == "" {
		f.Status = "open"
	}
	if f.Kind != "" && f.Kind != "thumbnail" && f.Kind != "overlay" {
		return nil, errors.New("invalid feedback kind")
	}
	if f.Status != "open" && f.Status != "resolved" {
		return nil, errors.New("invalid feedback status")
	}
	var projectID pgtype.UUID
	if f.ProjectID.Valid {
		projectID = f.ProjectID
	}
	var kind, status *string
	if f.Kind != "" {
		kind = &f.Kind
	}
	if f.Status != "" {
		status = &f.Status
	}
	authorID := pgtype.UUID{}
	if f.AuthorID != nil {
		authorID = *f.AuthorID
	}
	if f.AuthorBotMe {
		authorID = a.id()
	}
	rows, err := s.db.Queries(ctx).ListRetryRequests(ctx, &db.ListRetryRequestsParams{ProjectID: projectID, UserID: a.UserID, Kind: kind, Status: status, AuthorID: authorID, RowLimit: int32(f.Limit)})
	if err != nil {
		return nil, err
	}
	out := make([]RetryRequest, 0, len(rows))
	for _, row := range rows {
		if _, e := s.projects.ResolveOwner(ctx, a.UserID, row.ProjectID); e != nil {
			continue
		}
		out = append(out, fromDBRetry(row))
	}
	return out, nil
}

type scanner interface{ Scan(...any) error }

func scanRequest(row scanner) (RetryRequest, error) {
	var r RetryRequest
	err := row.Scan(&r.ID, &r.Kind, &r.TargetID, &r.ProjectID, &r.Note, &r.RequestedBy, &r.RequestedAt, &r.TargetAuthorKind, &r.TargetAuthorID, &r.Status, &r.Resolution, &r.NewTargetID, &r.ResolvedBy, &r.ResolvedAt, &r.Comment)
	return r, err
}

// Resolve closes a request with the result of the retry attempt.
func (s *Service) Resolve(ctx context.Context, a Actor, id pgtype.UUID, resolution string, newTarget pgtype.UUID, comment string) (RetryRequest, error) {
	if resolution != "redone" && resolution != "declined" {
		return RetryRequest{}, errors.New("resolution must be redone or declined")
	}
	row, err := s.db.Queries(ctx).GetRetryRequest(ctx, id)
	if err != nil {
		return RetryRequest{}, ErrNotFound
	}
	project, kind := row.ProjectID, row.Kind
	if err := s.authorize(ctx, a, project); err != nil {
		return RetryRequest{}, err
	}
	if resolution == "redone" && !newTarget.Valid {
		return RetryRequest{}, errors.New("redone resolution requires new_target_id")
	}
	if newTarget.Valid && kind == "thumbnail" {
		replacement, e := s.db.Queries(ctx).GetStitchThumbnail(ctx, newTarget)
		if e != nil || replacement.ProjectID != project {
			return RetryRequest{}, errors.New("replacement thumbnail must belong to the same project")
		}
	} else if newTarget.Valid && kind == "overlay" {
		if s.overlays == nil {
			return RetryRequest{}, errors.New("overlay feedback target resolver is unavailable")
		}
		p, _, _, e := s.overlays.ResolveOverlayTarget(ctx, newTarget)
		if e != nil || p != project {
			return RetryRequest{}, errors.New("replacement overlay must belong to the same project")
		}
	}
	resolutionCopy := resolution
	resolved, err := s.db.Queries(ctx).ResolveRetryRequest(ctx, &db.ResolveRetryRequestParams{Resolution: &resolutionCopy, NewTargetID: newTarget, ResolvedBy: a.id(), Comment: strings.TrimSpace(comment), ID: id})
	if err != nil {
		return RetryRequest{}, ErrNotFound
	}
	return fromDBRetry(resolved), nil
}

func fromDBRetry(row *db.RetryRequest) RetryRequest {
	if row == nil {
		return RetryRequest{}
	}
	r := RetryRequest{ID: row.ID, Kind: row.Kind, TargetID: row.TargetID, ProjectID: row.ProjectID, Note: row.Note, RequestedBy: row.RequestedBy, RequestedAt: row.RequestedAt.Time, TargetAuthorID: row.TargetAuthorID, Status: row.Status, NewTargetID: row.NewTargetID, ResolvedBy: row.ResolvedBy, Comment: row.Comment}
	if row.TargetAuthorKind != nil {
		r.TargetAuthorKind = *row.TargetAuthorKind
	}
	if row.Resolution != nil {
		r.Resolution = *row.Resolution
	}
	if row.ResolvedAt.Valid {
		t := row.ResolvedAt.Time
		r.ResolvedAt = &t
	}
	return r
}

// ProjectFeedback groups open retry requests for a project's creative assets.
type ProjectFeedback struct {
	RetryRequests []RetryRequest `json:"retry_requests"`
	RecentHistory []HistoryEntry `json:"recent_history"`
}

// HistoryEntry is a compact shared view of a thumbnail edit.
type HistoryEntry struct {
	ThumbnailID                             pgtype.UUID `json:"thumbnail_id"`
	Rev                                     int         `json:"rev"`
	At                                      time.Time   `json:"at"`
	AuthorKind, AuthorName, Action, Summary string
}

// GetProjectFeedback returns open requests and recent thumbnail history.
func (s *Service) GetProjectFeedback(ctx context.Context, a Actor, project pgtype.UUID) (ProjectFeedback, error) {
	requests, err := s.List(ctx, a, ListFilter{ProjectID: project, Status: "open", Limit: 100})
	if err != nil {
		return ProjectFeedback{}, err
	}
	rows, err := s.db.Queries(ctx).GetProjectThumbnailHistory(ctx, &db.GetProjectThumbnailHistoryParams{ProjectID: project, RowLimit: 50})
	if err != nil {
		return ProjectFeedback{}, err
	}
	out := ProjectFeedback{RetryRequests: requests, RecentHistory: []HistoryEntry{}}
	for _, row := range rows {
		h := HistoryEntry{ThumbnailID: row.ThumbnailID, Rev: int(row.Rev), At: row.At.Time, AuthorKind: row.AuthorKind, AuthorName: row.AuthorName, Action: row.Action, Summary: row.Summary}
		out.RecentHistory = append(out.RecentHistory, h)
	}
	return out, nil
}
