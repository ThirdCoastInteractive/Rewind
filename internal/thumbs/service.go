// Package thumbs provides the shared, durable application service for Stitch thumbnails.
package thumbs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/library"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

var (
	ErrNotFound  = errors.New("thumbnail not found")
	ErrConflict  = errors.New("thumbnail revision conflict")
	ErrHumanWork = errors.New("thumbnail was last edited by a human")
)

// Actor describes the human or bot making a thumbnail operation.
type Actor struct {
	UserID  pgtype.UUID `json:"user_id"`
	ActorID pgtype.UUID `json:"actor_id,omitempty"`
	Kind    string      `json:"kind"` // human or bot
	Name    string      `json:"name"`
}

func (a Actor) id() pgtype.UUID {
	if a.ActorID.Valid {
		return a.ActorID
	}
	return a.UserID
}

// Thumbnail is the durable thumbnail and its current editable spec.
type Thumbnail struct {
	ID                   pgtype.UUID     `json:"thumbnail_id"`
	ProjectID            pgtype.UUID     `json:"project_id"`
	Name                 string          `json:"name"`
	Size                 string          `json:"size"`
	Spec                 json.RawMessage `json:"spec"`
	Rev                  int             `json:"rev"`
	Status               string          `json:"status"`
	AssetID              pgtype.UUID     `json:"asset_id"`
	Width, Height, Bytes int
	Error                string    `json:"error,omitempty"`
	Author               Actor     `json:"author"`
	LastEditor           Actor     `json:"last_editor"`
	LastEditorKind       string    `json:"last_editor_kind"`
	UpdatedAt            time.Time `json:"updated_at"`
	SnappedTo            []string  `json:"snapped_to,omitempty"`
}

// CreateInput contains the initial size, layout, style, and optional full spec.
type CreateInput struct {
	Name          string          `json:"name"`
	Size          string          `json:"size"`
	Layout        string          `json:"layout"`
	Style         string          `json:"style"`
	Spec          json.RawMessage `json:"spec,omitempty"`
	ConvertLegacy bool            `json:"convert_legacy,omitempty"`
}

// ConflictError reports the latest revision and author after a rejected write.
type ConflictError struct {
	CurrentRev int
	LastEditor Actor
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("thumbnail conflict: current revision %d", e.CurrentRev)
}
func (e *ConflictError) Unwrap() error { return ErrConflict }

// EditorStubError is returned when Render is asked to flatten the template placeholder.
// The pinned JPEG stays attached.
type EditorStubError struct {
	CurrentRev int
}

func (e *EditorStubError) Error() string {
	return "template placeholder cannot replace the pinned cover"
}

func (e *EditorStubError) Unwrap() error { return ErrConflict }

// RenderArtifact is a renderer result before it is stored as an immutable project asset.
type RenderArtifact struct {
	JPEG                   []byte
	Width, Height, Quality int
	Problems               []string
}

// RenderRecord identifies one immutable JPEG render attached to a thumbnail revision.
type RenderRecord struct {
	ID                            int64       `json:"id"`
	Revision                      int         `json:"rev"`
	AssetID                       pgtype.UUID `json:"asset_id"`
	CreatedAt                     time.Time   `json:"created_at"`
	Quality, Width, Height, Bytes int
}

// Renderer runs the server-side poster renderer on a canonical persisted spec.
type Renderer interface {
	Render(context.Context, pgtype.UUID, json.RawMessage, bool) (RenderArtifact, error)
}

// AssetWriter stores rendered bytes as an immutable project asset.
type AssetWriter interface {
	AddThumbnailAsset(context.Context, pgtype.UUID, pgtype.UUID, []byte) (pgtype.UUID, error)
}

// PosterRenderer adapts the layered poster package to the service contract.
type PosterRenderer struct {
	Frames           poster.FrameProvider
	Faces            poster.FaceProvider
	SVGs             poster.SVGReader
	Library          poster.LibraryReader
	Masks            poster.MaskReader
	ResolveStyle     func(context.Context, pgtype.UUID, string) (poster.Style, error)
	ResolveSpecStyle func(context.Context, pgtype.UUID, poster.Spec) (poster.Style, error)
}

type renderProviders struct {
	frames poster.FrameProvider
	faces  poster.FaceProvider
}

var _ poster.SubjectMaskProvider = renderProviders{}

func (p renderProviders) Grab(ctx context.Context, video string, t float64, width int) (image.Image, error) {
	return p.frames.Grab(ctx, video, t, width)
}
func (p renderProviders) Faces(ctx context.Context, video string, t float64) ([]poster.Face, error) {
	if p.faces == nil {
		return nil, errors.New("face detection unavailable")
	}
	return p.faces.Faces(ctx, video, t)
}

// SubjectMask forwards to the frame source. A missing segmenter error is returned
// unchanged. There is no face-ellipse fallback.
func (r PosterRenderer) SubjectMask(ctx context.Context, video string, t float64) (image.Image, error) {
	return renderProviders{frames: r.Frames, faces: r.faceProvider()}.SubjectMask(ctx, video, t)
}

func (p renderProviders) SubjectMask(ctx context.Context, video string, t float64) (image.Image, error) {
	sp, ok := p.frames.(poster.SubjectMaskProvider)
	if !ok || sp == nil {
		return nil, errors.New("subject mask unavailable")
	}
	return sp.SubjectMask(ctx, video, t)
}

// Render validates and renders a thumbnail spec through the shared frame provider.
func (r PosterRenderer) Render(ctx context.Context, project pgtype.UUID, raw json.RawMessage, force bool) (RenderArtifact, error) {
	spec, err := poster.ParseSpec(raw)
	if err != nil {
		return RenderArtifact{}, err
	}
	spec.SVGs = r.SVGs
	spec.Library = r.Library
	spec.Masks = r.Masks
	if r.ResolveSpecStyle != nil {
		resolved, e := r.ResolveSpecStyle(ctx, project, spec)
		if e != nil {
			return RenderArtifact{}, e
		}
		spec.ResolvedStyle = &resolved
	} else if r.ResolveStyle != nil && spec.Style != "" {
		resolved, e := r.ResolveStyle(ctx, project, spec.Style)
		if e != nil {
			return RenderArtifact{}, e
		}
		spec.ResolvedStyle = &resolved
	}
	result, err := poster.RenderSpec(ctx, spec, renderProviders{frames: r.Frames, faces: r.faceProvider()}, force)
	if err != nil {
		return RenderArtifact{}, err
	}
	return RenderArtifact{JPEG: result.JPEG, Width: result.Width, Height: result.Height, Quality: result.Quality, Problems: result.SafeZone.Problems}, nil
}

func (r PosterRenderer) faceProvider() poster.FaceProvider {
	if r.Faces != nil {
		return r.Faces
	}
	if f, ok := r.Frames.(poster.FaceProvider); ok {
		return f
	}
	return nil
}

func (r PosterRenderer) renderPreview(ctx context.Context, spec poster.Spec, width int) (RenderArtifact, error) {
	spec.SVGs = r.SVGs
	spec.Library = r.Library
	spec.Masks = r.Masks
	result, err := poster.RenderSpecPreview(ctx, spec, renderProviders{frames: r.Frames, faces: r.faceProvider()}, width)
	if err != nil {
		return RenderArtifact{}, err
	}
	return RenderArtifact{JPEG: result.JPEG, Width: result.Width, Height: result.Height, Quality: result.Quality, Problems: result.SafeZone.Problems}, nil
}

// StitchAssetWriter stores thumbnail JPEG bytes in immutable Stitch asset storage.
type StitchAssetWriter struct {
	Store      *stitch.Store
	ExportsDir string
}

// AddThumbnailAsset saves a rendered JPEG as a project-owned immutable asset.
func (w StitchAssetWriter) AddThumbnailAsset(ctx context.Context, owner, project pgtype.UUID, data []byte) (pgtype.UUID, error) {
	if w.Store == nil {
		return pgtype.UUID{}, errors.New("stitch asset store is required")
	}
	asset, err := w.Store.AddAsset(ctx, owner, project, bytes.NewReader(data), "", w.ExportsDir)
	return asset.ID, err
}

// Service owns thumbnail authorization, revision checks, persistence, history, and rendering.
type Service struct {
	db       *db.DatabaseConnection
	projects *stitch.Store
	renderer Renderer
	assets   AssetWriter
	clipart  StickerLibrary
	library  *library.Store
	capturer SubjectCapturer
}

// NewService creates the shared thumbnail service backed by PostgreSQL.
func NewService(database *db.DatabaseConnection, renderer Renderer, assets AssetWriter) *Service {
	return &Service{db: database, projects: stitch.NewStore(database), renderer: renderer, assets: assets}
}

func validActor(a Actor) error {
	if !a.UserID.Valid {
		return errors.New("authenticated actor is required")
	}
	if a.Kind != "human" && a.Kind != "bot" {
		return errors.New("actor kind must be human or bot")
	}
	return nil
}

func validateSize(s string) bool { return s == "yt" || s == "long" || s == "short" }

func fromDBThumbnail(row *db.StitchThumbnail) Thumbnail {
	if row == nil {
		return Thumbnail{}
	}
	out := Thumbnail{ID: row.ID, ProjectID: row.ProjectID, Name: row.Name, Size: row.SizePreset, Spec: row.Spec, Rev: int(row.Rev), Status: row.Status, AssetID: row.AssetID, Author: Actor{ActorID: row.AuthorID, Kind: row.AuthorKind, Name: row.AuthorName}, LastEditorKind: row.LastEditorKind, UpdatedAt: row.UpdatedAt.Time}
	if row.Width != nil {
		out.Width = int(*row.Width)
	}
	if row.Height != nil {
		out.Height = int(*row.Height)
	}
	if row.Bytes != nil {
		out.Bytes = int(*row.Bytes)
	}
	if row.Error != nil {
		out.Error = *row.Error
	}
	out.LastEditor = out.Author
	out.LastEditor.Kind = row.LastEditorKind
	return out
}

func (s *Service) lastEditor(ctx context.Context, t *Thumbnail, owner pgtype.UUID) {
	t.LastEditor = Actor{UserID: owner, ActorID: t.Author.ActorID, Kind: t.LastEditorKind, Name: t.Author.Name}
	if row, err := s.db.Queries(ctx).GetThumbnailLastEditor(ctx, t.ID); err == nil {
		t.LastEditor = Actor{UserID: owner, ActorID: row.AuthorID, Kind: row.AuthorKind, Name: row.AuthorName}
	}
}

func presetDimensions(size string) (int, int) {
	switch size {
	case "long":
		return 1920, 1080
	case "short":
		return 1080, 1920
	default:
		return 1280, 720
	}
}

// defaultThumbnailLayout keeps an explicit layout. A short preset with no
// layout is the 9:16 stack; landscape presets stay on the two-shot split.
func defaultThumbnailLayout(size, layout string) string {
	if strings.TrimSpace(layout) != "" {
		return layout
	}
	if size == "short" {
		return "stack916"
	}
	return "split"
}

func defaultSpec(size, layout, style string) json.RawMessage {
	w, h := presetDimensions(size)
	layout = defaultThumbnailLayout(size, layout)
	return json.RawMessage(fmt.Sprintf(`{"size":[%d,%d],"layout":%q,"style":%q,"layers":[]}`, w, h, layout, style))
}

func finitePositive(v any) (float64, bool) {
	n, ok := v.(float64)
	if !ok || n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

// promoteLayerFontSize copies a text layer's font_size onto size. The poster
// model persists text size as size, so a font_size-only layer disappears on
// the next spec round-trip and reads back as the default.
func promoteLayerFontSize(layer map[string]any) bool {
	if layer == nil || layer["type"] != "text" {
		return false
	}
	if _, ok := finitePositive(layer["size"]); ok {
		return false
	}
	n, ok := finitePositive(layer["font_size"])
	if !ok {
		return false
	}
	layer["size"] = n
	return true
}

func promoteTextLayerFontSizes(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		return raw
	}
	layers, ok := spec["layers"].([]any)
	if !ok {
		return raw
	}
	changed := false
	for _, item := range layers {
		layer, ok := item.(map[string]any)
		if ok && promoteLayerFontSize(layer) {
			changed = true
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(spec)
	if err != nil {
		return raw
	}
	return out
}

// applyThumbnailSpec is the spec update used when a thumbnail is stored.
// It applies the size preset, the default layout, and text-layer font size.
func applyThumbnailSpec(size, layout, style string, raw json.RawMessage) (json.RawMessage, poster.Spec, error) {
	raw = promoteTextLayerFontSizes(raw)
	var spec poster.Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, poster.Spec{}, fmt.Errorf("invalid thumbnail spec: %w", err)
	}
	wantW, wantH := presetDimensions(size)
	var declared map[string]json.RawMessage
	_ = json.Unmarshal(raw, &declared)
	if _, hasSize := declared["size"]; hasSize && (len(spec.Size) != 2 || spec.Size[0] != wantW || spec.Size[1] != wantH) {
		return nil, poster.Spec{}, errors.New("spec dimensions do not match size preset")
	}
	spec.Size = []int{wantW, wantH}
	if strings.TrimSpace(layout) != "" {
		spec.Layout = layout
	}
	if spec.Layout == "" {
		spec.Layout = defaultThumbnailLayout(size, "")
	}
	if style != "" && spec.Style == "" {
		spec.Style = style
	}
	out, err := json.Marshal(spec)
	if err != nil {
		return nil, poster.Spec{}, err
	}
	return out, spec, nil
}

func decodeStoredSpec(raw []byte) (poster.Spec, error) {
	var spec poster.Spec
	if err := json.Unmarshal(promoteTextLayerFontSizes(raw), &spec); err != nil {
		return poster.Spec{}, err
	}
	return spec, nil
}

// Create persists a draft thumbnail after verifying project edit access.
func (s *Service) Create(ctx context.Context, actor Actor, project pgtype.UUID, in CreateInput) (Thumbnail, error) {
	if err := validActor(actor); err != nil {
		return Thumbnail{}, err
	}
	if !validateSize(in.Size) {
		return Thumbnail{}, errors.New("size must be yt, long, or short")
	}
	owner, err := s.projects.ResolveOwner(ctx, actor.UserID, project)
	if err != nil {
		return Thumbnail{}, ErrNotFound
	}
	raw := in.Spec
	if len(raw) == 0 {
		snap, e := s.projects.ReadSnapshot(ctx, actor.UserID, project)
		if e != nil {
			return Thumbnail{}, ErrNotFound
		}
		video := ""
		for _, segment := range snap.Document.Segments {
			if segment.VideoID != "" {
				video = segment.VideoID
				break
			}
		}
		if video == "" {
			return Thumbnail{}, errors.New("project has no accessible source video")
		}
		w, h := presetDimensions(in.Size)
		layout := defaultThumbnailLayout(in.Size, in.Layout)
		built, e := poster.BuiltinLayout(layout, []int{w, h}, in.Style, video, 0, 0, nil)
		if e != nil {
			return Thumbnail{}, e
		}
		raw, err = json.Marshal(built)
		if err != nil {
			return Thumbnail{}, err
		}
	}
	raw, spec, err := applyThumbnailSpec(in.Size, in.Layout, in.Style, raw)
	if err != nil {
		return Thumbnail{}, err
	}
	var check any
	if err = json.Unmarshal(raw, &check); err != nil {
		return Thumbnail{}, fmt.Errorf("invalid thumbnail spec: %w", err)
	}
	if len(raw) > 1<<20 {
		return Thumbnail{}, errors.New("thumbnail spec exceeds 1 MiB")
	}
	if err = validateSpecJSON(raw, in.Size); err != nil {
		return Thumbnail{}, err
	}
	if err = s.validateProjectSources(ctx, actor.UserID, project, raw); err != nil {
		return Thumbnail{}, err
	}
	if err = s.ResolveProjectPlacements(ctx, actor.UserID, project, &spec); err != nil {
		return Thumbnail{}, err
	}
	raw, err = json.Marshal(spec)
	if err != nil {
		return Thumbnail{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Thumbnail{}, err
	}
	defer tx.Rollback(ctx)
	if err = markThumbBot(ctx, tx, actor.Kind); err != nil {
		return Thumbnail{}, err
	}
	q := s.db.Queries(ctx).WithTx(tx)
	created, err := q.CreateStitchThumbnail(ctx, &db.CreateStitchThumbnailParams{ProjectID: project, Name: strings.TrimSpace(in.Name), SizePreset: in.Size, Spec: []byte(raw), AuthorKind: actor.Kind, AuthorID: actor.id(), AuthorName: actor.Name})
	if err != nil {
		return Thumbnail{}, err
	}
	t := fromDBThumbnail(created)
	t.Author.UserID = owner
	t.LastEditor = t.Author
	if err = q.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: t.ID, Rev: 1, AuthorKind: actor.Kind, AuthorID: actor.id(), AuthorName: actor.Name, Action: "create", Summary: "Created thumbnail", SpecBefore: []byte(`{}`), SpecAfter: []byte(raw)}); err != nil {
		return Thumbnail{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Thumbnail{}, err
	}
	return t, nil
}

// Get returns a thumbnail only to a project owner or editor.
func (s *Service) Get(ctx context.Context, actor Actor, id pgtype.UUID) (Thumbnail, error) {
	return s.loadAuthorized(ctx, actor, id)
}

// RenderHistory returns immutable renders, including older assets from prior revisions.
func (s *Service) RenderHistory(ctx context.Context, actor Actor, id pgtype.UUID) ([]RenderRecord, error) {
	if _, err := s.loadAuthorized(ctx, actor, id); err != nil {
		return nil, err
	}
	rows, err := s.db.Queries(ctx).ListThumbnailRenders(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]RenderRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, RenderRecord{ID: r.ID, Revision: int(r.Rev), AssetID: r.AssetID, CreatedAt: r.CreatedAt.Time, Quality: int(r.Quality), Width: int(r.Width), Height: int(r.Height), Bytes: int(r.Bytes)})
	}
	return out, nil
}

// ForEditor returns the requested project thumbnail, or the most recently updated one.
// The editor only needs the row's current revision and last editor kind.
func (s *Service) ForEditor(ctx context.Context, actor Actor, project, preferred pgtype.UUID) (*Thumbnail, error) {
	if err := validActor(actor); err != nil {
		return nil, err
	}
	if _, err := s.projects.ResolveOwner(ctx, actor.UserID, project); err != nil {
		return nil, ErrNotFound
	}
	row, err := s.db.Queries(ctx).GetStitchThumbnailForEditor(ctx, &db.GetStitchThumbnailForEditorParams{
		ProjectID: project, PreferredID: preferred,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t := fromDBThumbnail(row)
	return &t, nil
}

// List returns thumbnails belonging to a project the actor may edit.
func (s *Service) List(ctx context.Context, actor Actor, project pgtype.UUID, status string) ([]Thumbnail, error) {
	if err := validActor(actor); err != nil {
		return nil, err
	}
	owner, err := s.projects.ResolveOwner(ctx, actor.UserID, project)
	if err != nil {
		return nil, ErrNotFound
	}
	var statusPtr *string
	if status != "" {
		statusPtr = &status
	}
	rows, err := s.db.Queries(ctx).ListStitchThumbnails(ctx, &db.ListStitchThumbnailsParams{ProjectID: project, Status: statusPtr})
	if err != nil {
		return nil, err
	}
	var out []Thumbnail
	for _, row := range rows {
		t := fromDBThumbnail(row)
		t.Author.UserID = owner
		s.lastEditor(ctx, &t, owner)
		out = append(out, t)
	}
	return out, nil
}

type rowScanner interface{ Scan(...any) error }

func scanThumbnail(row rowScanner) (Thumbnail, error) {
	var t Thumbnail
	err := row.Scan(&t.ID, &t.ProjectID, &t.Name, &t.Size, &t.Spec, &t.Rev, &t.Status, &t.AssetID, &t.Width, &t.Height, &t.Bytes, &t.Error, &t.Author.Kind, &t.Author.UserID, &t.Author.Name, &t.LastEditorKind, &t.UpdatedAt)
	return t, err
}

func (s *Service) loadAuthorized(ctx context.Context, actor Actor, id pgtype.UUID) (Thumbnail, error) {
	if err := validActor(actor); err != nil {
		return Thumbnail{}, err
	}
	row, err := s.db.Queries(ctx).GetStitchThumbnail(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Thumbnail{}, ErrNotFound
	}
	if err != nil {
		return Thumbnail{}, err
	}
	t := fromDBThumbnail(row)
	owner, accessErr := s.projects.ResolveOwner(ctx, actor.UserID, t.ProjectID)
	if accessErr != nil {
		return Thumbnail{}, ErrNotFound
	}
	t.Author.UserID = owner
	s.lastEditor(ctx, &t, owner)
	return t, nil
}

// Mutate applies a JSON layer edit and records a revisioned history event.
// The mutator receives a fresh decoded object while the row is locked.
func (s *Service) Mutate(ctx context.Context, actor Actor, id pgtype.UUID, expectedRev *int, action, summary string, mutate func(map[string]any) error) (Thumbnail, error) {
	if err := validActor(actor); err != nil {
		return Thumbnail{}, err
	}
	t, err := s.loadAuthorized(ctx, actor, id)
	if err != nil {
		return Thumbnail{}, err
	}
	owner, err := s.projects.ResolveOwner(ctx, actor.UserID, t.ProjectID)
	if err != nil {
		return Thumbnail{}, ErrNotFound
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Thumbnail{}, err
	}
	defer tx.Rollback(ctx)
	if err = markThumbBot(ctx, tx, actor.Kind); err != nil {
		return Thumbnail{}, err
	}
	q := s.db.Queries(ctx).WithTx(tx)
	locked, err := q.GetStitchThumbnailForUpdate(ctx, id)
	if err != nil {
		return Thumbnail{}, ErrNotFound
	}
	if locked.ProjectID != t.ProjectID {
		return Thumbnail{}, ErrNotFound
	}
	currentRaw, rev, lastKind := locked.Spec, int(locked.Rev), locked.LastEditorKind
	if actor.Kind == "bot" && lastKind == "human" {
		return Thumbnail{}, fmt.Errorf("%w: %w", ErrHumanWork, &ConflictError{CurrentRev: rev, LastEditor: t.LastEditor})
	}
	var spec map[string]any
	if err = json.Unmarshal(currentRaw, &spec); err != nil {
		return Thumbnail{}, err
	}
	if err = mutateSpecIfCurrent(rev, expectedRev, t.LastEditor, spec, mutate); err != nil {
		return Thumbnail{}, err
	}
	updated, err := json.Marshal(spec)
	if err != nil {
		return Thumbnail{}, err
	}
	if err = validateSpecJSON(updated, t.Size); err != nil {
		return Thumbnail{}, err
	}
	if err = s.validateProjectSources(ctx, actor.UserID, t.ProjectID, updated); err != nil {
		return Thumbnail{}, err
	}
	if nudged, changed, nudgeErr := s.tryNudge(ctx, updated); nudgeErr == nil && changed {
		if err = validateSpecJSON(nudged, t.Size); err == nil {
			updated = nudged
			if !strings.Contains(strings.ToLower(summary), "safe zone") {
				summary += " · safe zone"
			}
		}
	}
	projectThumb, err := q.GetProjectThumbnailForUpdate(ctx, &db.GetProjectThumbnailForUpdateParams{ID: t.ProjectID, OwnerID: owner})
	if err != nil {
		return Thumbnail{}, err
	}
	beforeReview := stitch.ReviewStatus(ctx, q, owner, t.ProjectID)
	if err = q.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: id, Rev: int32(rev + 1), AuthorKind: actor.Kind, AuthorID: actor.id(), AuthorName: actor.Name, Action: action, Summary: summary, SpecBefore: currentRaw, SpecAfter: updated, ProjectThumbnailBefore: projectThumb, ProjectThumbnailAfter: projectThumb}); err != nil {
		return Thumbnail{}, err
	}
	_, err = q.UpdateStitchThumbnail(ctx, &db.UpdateStitchThumbnailParams{Spec: updated, AuthorKind: actor.Kind, ID: id, Rev: int32(rev)})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Thumbnail{}, &ConflictError{CurrentRev: rev, LastEditor: t.LastEditor}
		}
		return Thumbnail{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Thumbnail{}, err
	}
	stitch.NoteReviewDrift(ctx, s.db.Queries(ctx), t.ProjectID, owner, beforeReview)
	return s.loadAuthorized(ctx, actor, id)
}

func validateSpecJSON(raw []byte, size string) error {
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if size != "" {
		want := map[string][]int{"yt": {1280, 720}, "long": {1920, 1080}, "short": {1080, 1920}}[size]
		if dims, ok := v["size"].([]any); ok && len(dims) == 2 {
			if int(number(dims[0])) != want[0] || int(number(dims[1])) != want[1] {
				return errors.New("spec dimensions do not match size preset")
			}
		}
	}
	if layers, ok := v["layers"].([]any); ok {
		frames := 0
		for _, item := range layers {
			if layer, ok := item.(map[string]any); ok {
				if layer["type"] == "frame" {
					frames++
				}
				if layer["type"] == "bgblur" {
					return errors.New("blur is not allowed")
				}
			}
		}
		if frames > 3 {
			return errors.New("a thumbnail can contain at most three frame layers")
		}
	}
	if _, err := poster.ParseSpec(raw); err != nil {
		return err
	}
	return nil
}

func (s *Service) validateProjectSources(ctx context.Context, viewer, project pgtype.UUID, raw []byte) error {
	snap, err := s.projects.ReadSnapshot(ctx, viewer, project)
	if err != nil {
		return ErrNotFound
	}
	_ = snap
	var spec poster.Spec
	if err = json.Unmarshal(raw, &spec); err != nil {
		return err
	}
	videoSet := map[string]bool{}
	if spec.Video != "" {
		videoSet[spec.Video] = true
	}
	for _, layer := range spec.Layers {
		if layer.Type == "frame" && layer.Video != "" {
			videoSet[layer.Video] = true
		}
	}
	tenant := db.OSSTenant()
	if rawTenant, scoped := plugin.TenantScope(ctx); scoped {
		tenant = db.ParseTenant(rawTenant)
		if !tenant.Valid {
			return errors.New("valid workspace scope is required")
		}
	}
	q := s.db.Queries(ctx)
	var scopedTenant string
	if rawTenant, scoped := plugin.TenantScope(ctx); scoped {
		scopedTenant = rawTenant
	}
	guard := plugin.Guards()
	guardActor := &plugin.Actor{UserID: viewer.String(), TenantID: scopedTenant}
	for video := range videoSet {
		var id pgtype.UUID
		if err = id.Scan(video); err != nil {
			return fmt.Errorf("invalid frame source video id %q", video)
		}
		if _, err = q.GetTenantVideoByID(ctx, &db.GetTenantVideoByIDParams{ID: id, TenantID: tenant}); err != nil {
			return errors.New("frame source video is not accessible in this workspace")
		}
		if guard != nil && !guard.Allow(ctx, guardActor, plugin.ActionVideoRead, video) {
			return errors.New("frame source video is not accessible in this workspace")
		}
	}
	return nil
}

// ValidateDraft authorizes the project and every referenced source without writing data.
func (s *Service) ValidateDraft(ctx context.Context, a Actor, project pgtype.UUID, raw []byte) error {
	if err := validActor(a); err != nil {
		return err
	}
	if _, err := s.projects.ResolveOwner(ctx, a.UserID, project); err != nil {
		return ErrNotFound
	}
	return s.validateProjectSources(ctx, a.UserID, project, raw)
}
func number(v any) float64 { n, _ := v.(float64); return n }

// mutateSpecIfCurrent applies a spec edit only when the caller holds the current revision.
// A stale revision returns ErrConflict and leaves the spec unchanged.
func mutateSpecIfCurrent(current int, expected *int, editor Actor, spec map[string]any, mutate func(map[string]any) error) error {
	if expected != nil && *expected != current {
		return &ConflictError{CurrentRev: current, LastEditor: editor}
	}
	if mutate == nil {
		return nil
	}
	return mutate(spec)
}

// Render renders the current revision, stores its JPEG, and attaches the asset only if the spec stayed current.
func (s *Service) Render(ctx context.Context, a Actor, id pgtype.UUID, expected *int, force bool) (Thumbnail, RenderArtifact, error) {
	if s.renderer == nil || s.assets == nil {
		return Thumbnail{}, RenderArtifact{}, errors.New("thumbnail renderer and asset storage are required")
	}
	t, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	if expected != nil && *expected != t.Rev {
		return Thumbnail{}, RenderArtifact{}, &ConflictError{CurrentRev: t.Rev, LastEditor: t.LastEditor}
	}
	if a.Kind == "bot" && t.LastEditorKind == "human" {
		return Thumbnail{}, RenderArtifact{}, &ConflictError{CurrentRev: t.Rev, LastEditor: t.LastEditor}
	}
	if a.Kind == "bot" || a.Kind == "agent" {
		if hold := rejectCoverSpec(t.Spec, true); hold != nil {
			return Thumbnail{}, RenderArtifact{}, hold
		}
		examined, examErr := s.coverAlreadyExamined(ctx, t.ProjectID, t.Rev, t.Spec)
		if examErr != nil {
			return Thumbnail{}, RenderArtifact{}, examErr
		}
		if examined {
			return Thumbnail{}, RenderArtifact{}, &CoverHold{State: "unchanged", AllowedAction: "stop", Message: "This cover was already examined. Stop."}
		}
	}
	if IsEditorStub(t.Spec) {
		return Thumbnail{}, RenderArtifact{}, &EditorStubError{CurrentRev: t.Rev}
	}
	if err := s.validateProjectSources(ctx, a.UserID, t.ProjectID, t.Spec); err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	if next, changed, nudgeErr := s.tryNudge(ctx, t.Spec); nudgeErr == nil && changed {
		rev := t.Rev
		t, err = s.Mutate(ctx, a, id, &rev, "nudge_safe_zone", "Nudged into the Shorts safe zone", replaceSpec(next))
		if err != nil {
			return Thumbnail{}, RenderArtifact{}, err
		}
	}
	artifact, err := s.renderer.Render(ctx, t.ProjectID, t.Spec, force)
	if err != nil {
		s.markRenderError(ctx, a, t, err)
		return Thumbnail{}, RenderArtifact{}, err
	}
	if len(artifact.JPEG) == 0 || len(artifact.JPEG) >= 2_000_000 {
		err = errors.New("rendered JPEG must be under 2,000,000 bytes")
		s.markRenderError(ctx, a, t, err)
		return Thumbnail{}, RenderArtifact{}, err
	}
	if len(artifact.JPEG) < 3 || !bytes.Equal(artifact.JPEG[:3], []byte{0xff, 0xd8, 0xff}) {
		return Thumbnail{}, RenderArtifact{}, errors.New("renderer output is not a JPEG")
	}
	owner, err := s.projects.ResolveOwner(ctx, a.UserID, t.ProjectID)
	if err != nil {
		return Thumbnail{}, RenderArtifact{}, ErrNotFound
	}
	asset, err := s.assets.AddThumbnailAsset(ctx, owner, t.ProjectID, artifact.JPEG)
	if err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	attached := false
	defer func() {
		if !attached {
			s.discardUnreferencedAsset(context.WithoutCancel(ctx), asset)
		}
	}()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	defer tx.Rollback(ctx)
	if err = markThumbBot(ctx, tx, a.Kind); err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	q := s.db.Queries(ctx).WithTx(tx)
	locked, err := q.GetStitchThumbnailForUpdate(ctx, id)
	if err != nil {
		return Thumbnail{}, RenderArtifact{}, ErrNotFound
	}
	if int(locked.Rev) != t.Rev {
		return Thumbnail{}, RenderArtifact{}, &ConflictError{CurrentRev: int(locked.Rev), LastEditor: t.LastEditor}
	}
	if a.Kind == "bot" && locked.LastEditorKind == "human" {
		return Thumbnail{}, RenderArtifact{}, &ConflictError{CurrentRev: int(locked.Rev), LastEditor: t.LastEditor}
	}
	width, height, n := int32(artifact.Width), int32(artifact.Height), int32(len(artifact.JPEG))
	rows, err := q.MarkThumbnailRendered(ctx, &db.MarkThumbnailRenderedParams{AssetID: asset, Width: &width, Height: &height, Bytes: &n, AuthorKind: a.Kind, ID: id, Rev: int32(t.Rev)})
	if err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	if rows != 1 {
		return Thumbnail{}, RenderArtifact{}, &ConflictError{CurrentRev: int(locked.Rev)}
	}
	if err = q.RecordThumbnailRender(ctx, &db.RecordThumbnailRenderParams{ThumbnailID: id, Rev: int32(t.Rev), AssetID: asset, Quality: int32(artifact.Quality), Width: width, Height: height, Bytes: n}); err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	if err = q.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: id, Rev: int32(t.Rev), AuthorKind: a.Kind, AuthorID: a.id(), AuthorName: a.Name, Action: "render", Summary: "Rendered thumbnail", SpecBefore: t.Spec, SpecAfter: t.Spec}); err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	if a.Kind == "bot" || a.Kind == "agent" {
		if err = recordCoverSweep(ctx, tx, t.ProjectID, t.Rev, t.Spec, id); err != nil {
			return Thumbnail{}, RenderArtifact{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return Thumbnail{}, RenderArtifact{}, err
	}
	attached = true
	t, err = s.loadAuthorized(ctx, a, id)
	return t, artifact, err
}

// discardUnreferencedAsset removes a JPEG written before the revision lock failed.
// A hash that another thumbnail already owns is left in place.
func (s *Service) discardUnreferencedAsset(ctx context.Context, asset pgtype.UUID) {
	if s == nil || s.db == nil || s.db.Pool == nil || !asset.Valid {
		return
	}
	path, err := s.db.Queries(ctx).DeleteUnreferencedStitchAsset(ctx, asset)
	if err != nil || strings.TrimSpace(path) == "" {
		return
	}
	_ = os.Remove(path)
}

func (s *Service) markRenderError(ctx context.Context, a Actor, t Thumbnail, cause error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if markThumbBot(ctx, tx, a.Kind) != nil {
		return
	}
	q := s.db.Queries(ctx).WithTx(tx)
	locked, err := q.GetStitchThumbnailForUpdate(ctx, t.ID)
	if err != nil || int(locked.Rev) != t.Rev || (a.Kind == "bot" && locked.LastEditorKind == "human") {
		return
	}
	errText := cause.Error()
	rows, err := q.MarkThumbnailError(ctx, &db.MarkThumbnailErrorParams{Error: &errText, AuthorKind: a.Kind, ID: t.ID, Rev: int32(t.Rev)})
	if err != nil || rows != 1 {
		return
	}
	if err = q.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: t.ID, Rev: int32(t.Rev), AuthorKind: a.Kind, AuthorID: a.id(), AuthorName: a.Name, Action: "render_error", Summary: cause.Error(), SpecBefore: t.Spec, SpecAfter: t.Spec}); err != nil {
		return
	}
	_ = tx.Commit(ctx)
}

// LayerInput is a JSON-compatible layer description used when adding a layer.
type LayerInput map[string]any

// AddLayer appends a layer, rejecting unsupported layer types and a fourth frame.
func (s *Service) AddLayer(ctx context.Context, a Actor, id pgtype.UUID, rev *int, layer LayerInput) (Thumbnail, int, error) {
	index := -1
	t, err := s.Mutate(ctx, a, id, rev, "add_layer", "Added "+fmt.Sprint(layer["type"])+" layer", func(spec map[string]any) error {
		kind, _ := layer["type"].(string)
		if kind == "svg" {
			return errors.New("svg stickers use add_thumbnail_sticker")
		}
		if kind != "frame" && kind != "text" && kind != "bar" && kind != "plate" && kind != "clipart" {
			return fmt.Errorf("unsupported thumbnail layer type %q", kind)
		}
		layers, _ := spec["layers"].([]any)
		if layers == nil {
			layers = []any{}
		}
		if kind == "frame" {
			n := 0
			for _, v := range layers {
				if m, ok := v.(map[string]any); ok && m["type"] == "frame" {
					n++
				}
			}
			if n >= 3 {
				return errors.New("a thumbnail can contain at most three frame layers")
			}
		}
		copied := map[string]any(layer)
		if kind == "plate" || kind == "clipart" {
			versionID, _ := copied["library_version_id"].(string)
			if strings.TrimSpace(versionID) == "" {
				return errors.New("library_version_id is required")
			}
			copied["provenance"] = "generated"
		}
		if kind == "frame" {
			provenance, _ := copied["provenance"].(string)
			if strings.EqualFold(provenance, "generated") {
				return errors.New("frames are photographs")
			}
			if strings.TrimSpace(provenance) == "" {
				copied["provenance"] = "photo"
			}
		}
		promoteLayerFontSize(copied)
		layers = append(layers, copied)
		spec["layers"] = layers
		index = len(layers) - 1
		return nil
	})
	return t, index, err
}

// SetText changes the words and fitted text dimensions for a text layer.
func (s *Service) SetText(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, words any, size, maxw *float64, colorKey ...string) (Thumbnail, error) {
	return s.editLayer(ctx, a, id, rev, index, "set_text", "Edited thumbnail text", func(l map[string]any) error {
		if l["type"] != "text" {
			return errors.New("layer is not text")
		}
		l["words"] = words
		if len(colorKey) > 0 && strings.TrimSpace(colorKey[0]) != "" {
			encoded, err := json.Marshal(words)
			if err != nil {
				return err
			}
			var parsed []poster.Word
			if err = json.Unmarshal(encoded, &parsed); err != nil || len(parsed) == 0 {
				return errors.New("text words are invalid")
			}
			key := strings.TrimSpace(colorKey[0])
			for i := range parsed {
				parsed[i][1] = &key
			}
			l["words"] = parsed
		}
		if size != nil {
			l["size"] = *size
		}
		promoteLayerFontSize(l)
		if maxw != nil {
			l["maxw"] = *maxw
		}
		return nil
	})
}

// SetTextColor changes a text layer's persisted palette key.
func (s *Service) SetTextColor(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, colorKey string) (Thumbnail, error) {
	if strings.TrimSpace(colorKey) == "" || len(colorKey) > 80 {
		return Thumbnail{}, errors.New("color key is required")
	}
	return s.editLayer(ctx, a, id, rev, index, "set_text_color", "Changed text color", func(layer map[string]any) error {
		if layer["type"] != "text" {
			return errors.New("layer is not text")
		}
		wordsRaw, ok := layer["words"]
		if !ok {
			return errors.New("text layer has no words to color")
		}
		encoded, err := json.Marshal(wordsRaw)
		if err != nil {
			return err
		}
		var words []poster.Word
		if err = json.Unmarshal(encoded, &words); err != nil || len(words) == 0 {
			return errors.New("text layer has no valid words to color")
		}
		key := strings.TrimSpace(colorKey)
		for i := range words {
			words[i][1] = &key
		}
		layer["words"] = words
		return nil
	})
}

// SetFrame changes the selected video and time for a frame layer.
func (s *Service) SetFrame(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, video string, t float64) (Thumbnail, error) {
	if strings.TrimSpace(video) == "" || t < 0 || math.IsNaN(t) || math.IsInf(t, 0) {
		return Thumbnail{}, errors.New("video and nonnegative finite t are required")
	}
	return s.editLayer(ctx, a, id, rev, index, "set_frame", "Changed source frame", func(l map[string]any) error {
		if l["type"] != "frame" {
			return errors.New("layer is not a frame")
		}
		l["video"] = video
		l["t"] = t
		return nil
	})
}

// ReorderLayer moves a layer to another index without changing its content.
func (s *Service) ReorderLayer(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index, to int) (Thumbnail, error) {
	return s.Mutate(ctx, a, id, rev, "reorder_layer", "Reordered thumbnail layers", func(spec map[string]any) error {
		ls, err := layersOf(spec)
		if err != nil {
			return err
		}
		if index < 0 || index >= len(ls) || to < 0 || to >= len(ls) {
			return errors.New("layer index out of range")
		}
		if layerMapLocked(ls[index]) {
			return errors.New("layer is locked")
		}
		v := ls[index]
		ls = append(ls[:index], ls[index+1:]...)
		ls = append(ls, nil)
		copy(ls[to+1:], ls[to:])
		ls[to] = v
		spec["layers"] = ls
		return nil
	})
}

// DeleteLayer removes a layer by index.
func (s *Service) DeleteLayer(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int) (Thumbnail, error) {
	return s.Mutate(ctx, a, id, rev, "delete_layer", "Deleted thumbnail layer", func(spec map[string]any) error {
		ls, err := layersOf(spec)
		if err != nil {
			return err
		}
		if index < 0 || index >= len(ls) {
			return errors.New("layer index out of range")
		}
		if layerMapLocked(ls[index]) {
			return errors.New("layer is locked")
		}
		spec["layers"] = append(ls[:index], ls[index+1:]...)
		return nil
	})
}

func (s *Service) editLayer(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, action, summary string, edit func(map[string]any) error) (Thumbnail, error) {
	return s.Mutate(ctx, a, id, rev, action, summary, func(spec map[string]any) error {
		ls, err := layersOf(spec)
		if err != nil {
			return err
		}
		if index < 0 || index >= len(ls) {
			return errors.New("layer index out of range")
		}
		layer, ok := ls[index].(map[string]any)
		if !ok {
			return errors.New("invalid layer")
		}
		return edit(layer)
	})
}
func layerMapLocked(v any) bool {
	layer, ok := v.(map[string]any)
	if !ok {
		return false
	}
	locked, _ := layer["locked"].(bool)
	return locked
}

func layersOf(spec map[string]any) ([]any, error) {
	ls, ok := spec["layers"].([]any)
	if !ok {
		return nil, errors.New("thumbnail spec has no layers array")
	}
	return ls, nil
}

// SetStyle changes a thumbnail's named style or override object.
func (s *Service) SetStyle(ctx context.Context, a Actor, id pgtype.UUID, rev *int, style string, override map[string]any) (Thumbnail, error) {
	if style != "" {
		current, err := s.loadAuthorized(ctx, a, id)
		if err != nil {
			return Thumbnail{}, err
		}
		base, err := s.ResolveProjectStyle(ctx, current.ProjectID, style)
		if err != nil {
			return Thumbnail{}, err
		}
		if override != nil {
			b, e := json.Marshal(override)
			if e != nil {
				return Thumbnail{}, e
			}
			var patch poster.Style
			if e = json.Unmarshal(b, &patch); e != nil {
				return Thumbnail{}, e
			}
			base = poster.MergeStyles(base, patch)
		}
		if err = poster.ValidateStyle(base); err != nil {
			return Thumbnail{}, err
		}
	}
	return s.Mutate(ctx, a, id, rev, "set_style", "Changed thumbnail style", func(spec map[string]any) error {
		if style != "" {
			spec["style"] = style
		}
		if override != nil {
			spec["override"] = override
		}
		return nil
	})
}

// SaveStyle stores a named owner-scoped style preset for reuse by thumbnails.
func (s *Service) SaveStyle(ctx context.Context, a Actor, project pgtype.UUID, key, inherits string, body json.RawMessage) (string, error) {
	if err := validActor(a); err != nil {
		return "", err
	}
	owner := a.UserID
	if project.Valid {
		var err error
		owner, err = s.projects.ResolveOwner(ctx, a.UserID, project)
		if err != nil {
			return "", ErrNotFound
		}
	}
	return s.saveStyleOwner(ctx, owner, key, inherits, body)
}

// SaveStyleForActor saves an owner-scoped style when no project is supplied.
func (s *Service) SaveStyleForActor(ctx context.Context, a Actor, key, inherits string, body json.RawMessage) (string, error) {
	if err := validActor(a); err != nil {
		return "", err
	}
	return s.saveStyleOwner(ctx, a.UserID, key, inherits, body)
}

func (s *Service) saveStyleOwner(ctx context.Context, owner pgtype.UUID, key, inherits string, body json.RawMessage) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 100 {
		return "", errors.New("style key is required and must be under 100 characters")
	}
	style, err := poster.ParseStyle(body)
	if err != nil {
		return "", fmt.Errorf("invalid style: %w", err)
	}
	if inherits == "" {
		inherits = style.Inherits
	}
	if inherits == key {
		return "", errors.New("thumbnail style cannot inherit itself")
	}
	if inherits != "" {
		rows, e := s.db.Queries(ctx).ListThumbStyles(ctx, owner)
		if e != nil {
			return "", e
		}
		parents := map[string]string{key: inherits}
		for _, row := range rows {
			if row.Key != key && row.Inherits != nil {
				parents[row.Key] = strings.TrimSpace(*row.Inherits)
			}
		}
		seen := map[string]bool{key: true}
		for parent := inherits; parent != ""; parent = parents[parent] {
			if seen[parent] {
				return "", fmt.Errorf("thumbnail style inheritance cycle at %q", parent)
			}
			seen[parent] = true
			if _, custom := parents[parent]; !custom {
				break
			}
		}
	}
	if inherits != "" {
		parentStyle, resolveErr := s.ResolveStyle(ctx, owner, inherits)
		if resolveErr != nil {
			return "", fmt.Errorf("invalid style inheritance: %w", resolveErr)
		}
		if err = poster.ValidateStyle(poster.MergeStyles(parentStyle, style)); err != nil {
			return "", fmt.Errorf("invalid resolved style: %w", err)
		}
	} else {
		base, ok := poster.BuiltinStyle("default")
		if !ok {
			return "", errors.New("default built-in style is unavailable")
		}
		if err = poster.ValidateStyle(poster.MergeStyles(base, style)); err != nil {
			return "", fmt.Errorf("invalid resolved style: %w", err)
		}
	}
	var parent *string
	if strings.TrimSpace(inherits) != "" {
		v := strings.TrimSpace(inherits)
		parent = &v
	}
	err = s.db.Queries(ctx).UpsertThumbStyle(ctx, &db.UpsertThumbStyleParams{OwnerID: owner, Key: key, Inherits: parent, Body: []byte(body)})
	return key, err
}

// StylePreset is a persisted owner-scoped thumbnail style.
type StylePreset struct {
	Key       string          `json:"key"`
	Inherits  string          `json:"inherits,omitempty"`
	Body      json.RawMessage `json:"body"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// ListStyles returns named thumbnail styles visible to the acting project owner.
func (s *Service) ListStyles(ctx context.Context, a Actor, project pgtype.UUID) ([]StylePreset, error) {
	if err := validActor(a); err != nil {
		return nil, err
	}
	owner, err := s.projects.ResolveOwner(ctx, a.UserID, project)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := s.db.Queries(ctx).ListThumbStyles(ctx, owner)
	if err != nil {
		return nil, err
	}
	byKey := map[string]StylePreset{}
	for _, key := range []string{"default", "kino", "kino.jer", "lemonparty"} {
		if style, ok := poster.BuiltinStyle(key); ok {
			raw, _ := json.Marshal(style)
			byKey[key] = StylePreset{Key: key, Body: raw}
		}
	}
	for _, row := range rows {
		p := StylePreset{Key: row.Key, Body: row.Body, UpdatedAt: row.UpdatedAt.Time}
		if row.Inherits != nil {
			p.Inherits = *row.Inherits
		}
		byKey[p.Key] = p
	}
	out := make([]StylePreset, 0, len(byKey))
	for _, preset := range byKey {
		out = append(out, preset)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// ResolveStyle merges the persisted inheritance chain from parent to child.
func (s *Service) ResolveStyle(ctx context.Context, owner pgtype.UUID, key string) (poster.Style, error) {
	if !owner.Valid {
		return poster.Style{}, errors.New("style owner is required")
	}
	chain := []poster.Style{}
	seen := map[string]bool{}
	var base poster.Style
	for key != "" {
		if seen[key] {
			return poster.Style{}, fmt.Errorf("thumbnail style inheritance cycle at %q", key)
		}
		seen[key] = true
		row, err := s.db.Queries(ctx).GetThumbStyle(ctx, &db.GetThumbStyleParams{OwnerID: owner, Key: key})
		if err != nil && errors.Is(err, pgx.ErrNoRows) {
			if builtin, ok := poster.BuiltinStyle(key); ok {
				base = builtin
				break
			}
			return poster.Style{}, fmt.Errorf("unknown thumbnail style %q", key)
		}
		if err != nil {
			return poster.Style{}, err
		}
		var style poster.Style
		if err = json.Unmarshal(row.Body, &style); err != nil {
			return poster.Style{}, err
		}
		chain = append(chain, style)
		if row.Inherits == nil || strings.TrimSpace(*row.Inherits) == "" {
			if builtin, ok := poster.BuiltinStyle("default"); ok {
				base = builtin
			}
			break
		}
		key = strings.TrimSpace(*row.Inherits)
	}
	merged := base
	for i := len(chain) - 1; i >= 0; i-- {
		merged = poster.MergeStyles(merged, chain[i])
	}
	if err := poster.ValidateStyle(merged); err != nil {
		return poster.Style{}, fmt.Errorf("invalid resolved style: %w", err)
	}
	return merged, nil
}

// ResolveProjectStyle loads a preset using the owner scope of the project.
func (s *Service) ResolveProjectStyle(ctx context.Context, project pgtype.UUID, key string) (poster.Style, error) {
	owner, err := s.db.Queries(ctx).StitchProjectCreatedBy(ctx, project)
	if err != nil {
		return poster.Style{}, ErrNotFound
	}
	style, err := s.ResolveStyle(ctx, owner, key)
	if err != nil {
		return poster.Style{}, err
	}
	legacy, err := poster.LoadProjectStyle(ctx, s.db, project.String(), owner.String())
	if err != nil {
		return poster.Style{}, err
	}
	if _, builtin := poster.BuiltinStyle(key); builtin {
		style = poster.MergeStyles(style, legacy)
	} else {
		style = poster.MergeStyles(legacy, style)
	}
	if err = poster.ValidateStyle(style); err != nil {
		return poster.Style{}, err
	}
	return style, nil
}

// ResolveSpecStyle combines legacy show/person/project styles with the named thumbnail style.
func (s *Service) ResolveSpecStyle(ctx context.Context, project pgtype.UUID, spec poster.Spec) (poster.Style, error) {
	owner, err := s.db.Queries(ctx).StitchProjectCreatedBy(ctx, project)
	if err != nil {
		return poster.Style{}, ErrNotFound
	}
	projectStyle, err := poster.LoadProjectStyle(ctx, s.db, project.String(), owner.String())
	if err != nil {
		return poster.Style{}, err
	}
	var showStyle, personStyle poster.Style
	for _, layer := range spec.Layers {
		if layer.Type != "frame" {
			continue
		}
		video := layer.Video
		if video == "" {
			video = spec.Video
		}
		if video == "" {
			continue
		}
		vf, e := poster.LoadVideoFile(ctx, s.db, video)
		if e == nil && vf.ShowID != "" {
			showStyle, e = poster.LoadShowStyle(ctx, s.db, vf.ShowID)
			if e != nil {
				return poster.Style{}, e
			}
		}
		personStyle, e = poster.FramePersonStyle(ctx, s.db, video, layer.T)
		if e != nil {
			return poster.Style{}, e
		}
		break
	}
	legacy := poster.ResolveStyles(showStyle, personStyle, projectStyle)
	key := strings.TrimSpace(spec.Style)
	if key == "" {
		key = "default"
	}
	selected, err := s.ResolveStyle(ctx, owner, key)
	if err != nil {
		return poster.Style{}, err
	}
	selected = poster.MergeStyles(legacy, selected)
	if err = poster.ValidateStyle(selected); err != nil {
		return poster.Style{}, err
	}
	return selected, nil
}

// FittedTextSize returns the font size the renderer will paint for one text layer.
func (s *Service) FittedTextSize(ctx context.Context, actor Actor, id pgtype.UUID, index int) (float64, error) {
	t, err := s.Get(ctx, actor, id)
	if err != nil {
		return 0, err
	}
	var spec poster.Spec
	if err := json.Unmarshal(t.Spec, &spec); err != nil {
		return 0, err
	}
	if index < 0 || index >= len(spec.Layers) || spec.Layers[index].Type != "text" {
		return 0, errors.New("layer is not text")
	}
	layer := spec.Layers[index]
	words := make([]string, 0, len(layer.Words))
	for _, word := range layer.Words {
		if len(word) > 0 && word[0] != nil {
			words = append(words, *word[0])
		}
	}
	style, err := s.ResolveSpecStyle(ctx, t.ProjectID, spec)
	if err != nil {
		return 0, err
	}
	style = poster.MergeStyles(style, spec.Override)
	style = poster.MergeStyles(style, layer.Effect)
	size := layer.Size
	if size <= 0 {
		size = 150
	}
	style.FontSize = &size
	return poster.FitTextSize(words, style, layer.MaxW), nil
}

// ResolveProjectPlacements resolves semantic anchors to persisted output-space numbers.
func (s *Service) ResolveProjectPlacements(ctx context.Context, viewer, project pgtype.UUID, spec *poster.Spec) error {
	if spec == nil {
		return errors.New("thumbnail spec is required")
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if err = s.validateProjectSources(ctx, viewer, project, raw); err != nil {
		return err
	}
	width, height := spec.Size[0], spec.Size[1]
	g := poster.GeometryForLayout(spec.Layout, float64(width), float64(height))
	g.FaceBoxes = map[int]poster.Box{}
	g.Layers = make([]poster.Box, len(spec.Layers))
	for i, l := range spec.Layers {
		if len(l.Box) == 4 {
			g.Layers[i] = poster.Box{X: l.Box[0], Y: l.Box[1], W: l.Box[2], H: l.Box[3]}
		}
	}
	for i := range spec.Layers {
		l := &spec.Layers[i]
		if l.Place == nil {
			continue
		}
		size := poster.Box{}
		if len(l.Box) == 4 {
			size = poster.Box{X: l.Box[0], Y: l.Box[1], W: l.Box[2], H: l.Box[3]}
		}
		if l.Place.Anchor == "face_box" || l.Place.Anchor == "host_box" {
			g.HostBox = poster.GeometryForLayout(spec.Layout, float64(width), float64(height)).HostBox
			if l.Place.Anchor == "face_box" {
				of := 0
				if strings.HasPrefix(l.Place.Of, "layer:") {
					_, _ = fmt.Sscanf(strings.TrimPrefix(l.Place.Of, "layer:"), "%d", &of)
				}
				if of < 0 || of >= len(spec.Layers) || spec.Layers[of].Type != "frame" {
					return errors.New("face_box requires a frame layer in place.of")
				}
				provider, ok := s.renderer.(PosterRenderer)
				if !ok || provider.faceProvider() == nil {
					return errors.New("face box is unavailable for this source")
				}
				src := spec.Layers[of]
				vid := src.Video
				if vid == "" {
					vid = spec.Video
				}
				faces, e := provider.faceProvider().Faces(ctx, vid, src.T)
				if e != nil {
					return e
				}
				if len(faces) == 0 {
					return errors.New("face box is unavailable for this frame")
				}
				if provider.Frames == nil {
					return errors.New("face frame provider is unavailable")
				}
				frame, e := provider.Frames.Grab(ctx, vid, src.T, 1920)
				if e != nil {
					return e
				}
				mapped, ok := poster.ResolveFaceBox(src, faces[0], frame)
				if !ok {
					return errors.New("face is outside the visible frame crop")
				}
				g.FaceBoxes[of] = mapped
			}
		}
		box, err := poster.ResolveAnchor(*l.Place, size, g)
		if err != nil {
			return err
		}
		l.Box = []float64{box.X, box.Y, box.W, box.H}
		g.Layers[i] = box
		if l.Type == "text" {
			l.XY = []float64{box.X + box.W/2, box.Y}
			l.Anchor = "center"
		}
	}
	return poster.ValidateSpec(*spec)
}

// MoveInput uses output-pixel geometry or one semantic placement.
type MoveInput struct {
	Box   []float64         `json:"box,omitempty"`
	XY    []float64         `json:"xy,omitempty"`
	Delta []float64         `json:"delta,omitempty"`
	Place *poster.Placement `json:"place,omitempty"`
	Snap  bool              `json:"snap,omitempty"`
}

// CropInput describes crop coordinates, focus, pan, or zoom.
type CropInput struct {
	Crop      []float64 `json:"crop,omitempty"`
	CropFocus any       `json:"crop_focus,omitempty"`
	Pan       []float64 `json:"pan,omitempty"`
	Zoom      float64   `json:"zoom,omitempty"`
}

// MoveLayer updates a layer's output geometry, resolving anchors and snapping numeric coordinates.
func (s *Service) MoveLayer(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, in MoveInput) (Thumbnail, error) {
	current, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return Thumbnail{}, err
	}
	var faceGuides []poster.Box
	if in.Snap {
		if err := s.validateProjectSources(ctx, a.UserID, current.ProjectID, current.Spec); err != nil {
			return Thumbnail{}, err
		}
		faceGuides = s.snapFaceGuides(ctx, current.Spec)
	}
	var snapTo []string
	t, err := s.Mutate(ctx, a, id, rev, "move_layer", "Moved thumbnail layer", func(raw map[string]any) error {
		b, _ := json.Marshal(raw)
		spec, e := poster.ParseSpec(promoteTextLayerFontSizes(b))
		if e != nil {
			return e
		}
		if index < 0 || index >= len(spec.Layers) {
			return errors.New("layer index out of range")
		}
		layer := &spec.Layers[index]
		if in.Place != nil {
			layer.Place = in.Place
			if len(in.Box) == 4 {
				layer.Box = append([]float64(nil), in.Box...)
			}
		} else if len(in.Box) == 4 {
			layer.Place = nil
			layer.Box = append([]float64(nil), in.Box...)
		} else if len(in.XY) == 2 {
			layer.Place = nil
			layer.XY = append([]float64(nil), in.XY...)
		} else if len(in.Delta) == 2 || len(in.Delta) == 4 {
			layer.Place = nil
			if layer.Type == "text" && len(layer.XY) == 2 {
				layer.XY[0] += in.Delta[0]
				layer.XY[1] += in.Delta[1]
			} else if len(layer.Box) == 4 {
				layer.Box[0] += in.Delta[0]
				layer.Box[1] += in.Delta[1]
				if len(in.Delta) == 4 {
					layer.Box[2] += in.Delta[2]
					layer.Box[3] += in.Delta[3]
				}
			} else {
				return errors.New("layer has no movable geometry")
			}
		} else {
			return errors.New("box, xy, place, or delta is required")
		}
		if in.Place != nil {
			original := append([]poster.Layer(nil), spec.Layers...)
			if e = s.ResolveProjectPlacements(ctx, a.UserID, current.ProjectID, &spec); e != nil {
				return e
			}
			for i := range spec.Layers {
				if i != index {
					spec.Layers[i] = original[i]
				}
			}
		}
		if in.Snap {
			snapTo = snapLayer(&spec, index, faceGuides...)
		}
		out, e := json.Marshal(spec)
		if e != nil {
			return e
		}
		var updated map[string]any
		if e = json.Unmarshal(out, &updated); e != nil {
			return e
		}
		for k := range raw {
			delete(raw, k)
		}
		for k, v := range updated {
			raw[k] = v
		}
		return nil
	})
	t.SnappedTo = snapTo
	return t, err
}

func snapLayer(spec *poster.Spec, index int, faceBoxes ...poster.Box) []string {
	if spec == nil || index < 0 || index >= len(spec.Layers) || len(spec.Size) != 2 {
		return nil
	}
	l := &spec.Layers[index]
	w, h := float64(spec.Size[0]), float64(spec.Size[1])
	textXY := l.Type == "text" && len(l.XY) == 2
	var x, y, bw, bh float64
	if textXY {
		x, y = l.XY[0], l.XY[1]
		bw, bh = 0, 0
	} else if len(l.Box) == 4 {
		x, y, bw, bh = l.Box[0], l.Box[1], l.Box[2], l.Box[3]
	} else {
		return nil
	}
	threshold := 8.0
	snapped := []string{}
	type guide struct {
		name string
		v    float64
	}
	xs := []guide{{"canvas left", 0}, {"canvas centre", w / 2}, {"canvas right", w}}
	ys := []guide{{"canvas top", 0}, {"canvas centre", h / 2}, {"canvas bottom", h}}
	g := poster.GeometryForLayout(spec.Layout, w, h)
	xs = append(xs,
		guide{"left panel edge", g.LeftPanel.W}, guide{"left panel centre", g.LeftPanel.X + g.LeftPanel.W/2},
		guide{"right panel edge", g.RightPanel.X}, guide{"right panel centre", g.RightPanel.X + g.RightPanel.W/2},
	)
	ys = append(ys,
		guide{"top panel edge", g.TopPanel.H}, guide{"top panel centre", g.TopPanel.Y + g.TopPanel.H/2},
		guide{"bottom panel edge", g.BottomPanel.Y}, guide{"bottom panel centre", g.BottomPanel.Y + g.BottomPanel.H/2},
	)
	if g.SafeZone.W > 0 && g.SafeZone.H > 0 && g.SafeZone.X+g.SafeZone.W <= w && g.SafeZone.Y+g.SafeZone.H <= h {
		xs = append(xs, guide{"safe zone left", g.SafeZone.X}, guide{"safe zone centre", g.SafeZone.X + g.SafeZone.W/2}, guide{"safe zone right", g.SafeZone.X + g.SafeZone.W})
		ys = append(ys, guide{"safe zone top", g.SafeZone.Y}, guide{"safe zone centre", g.SafeZone.Y + g.SafeZone.H/2}, guide{"safe zone bottom", g.SafeZone.Y + g.SafeZone.H})
	}
	for i, other := range spec.Layers {
		if i == index || len(other.Box) != 4 {
			continue
		}
		ox, oy, ow, oh := other.Box[0], other.Box[1], other.Box[2], other.Box[3]
		xs = append(xs, guide{fmt.Sprintf("layer %d left", i), ox}, guide{fmt.Sprintf("layer %d centre", i), ox + ow/2}, guide{fmt.Sprintf("layer %d right", i), ox + ow})
		ys = append(ys, guide{fmt.Sprintf("layer %d top", i), oy}, guide{fmt.Sprintf("layer %d centre", i), oy + oh/2}, guide{fmt.Sprintf("layer %d bottom", i), oy + oh})
	}
	for i, face := range faceBoxes {
		xs = append(xs, guide{fmt.Sprintf("face %d left", i+1), face.X}, guide{fmt.Sprintf("face %d centre", i+1), face.X + face.W/2}, guide{fmt.Sprintf("face %d right", i+1), face.X + face.W})
		ys = append(ys, guide{fmt.Sprintf("face %d top", i+1), face.Y}, guide{fmt.Sprintf("face %d centre", i+1), face.Y + face.H/2}, guide{fmt.Sprintf("face %d bottom", i+1), face.Y + face.H})
	}
	bestX, bestY := threshold+1.0, threshold+1.0
	shiftX, shiftY := 0.0, 0.0
	for _, v := range xs {
		edges := []float64{x, x + bw/2, x + bw}
		if textXY {
			edges = []float64{x}
		}
		for _, edge := range edges {
			d := math.Abs(v.v - edge)
			if d < bestX && d <= threshold {
				bestX = d
				shiftX = v.v - edge
				snapped = []string{v.name}
			}
		}
	}
	for _, v := range ys {
		edges := []float64{y, y + bh/2, y + bh}
		if textXY {
			edges = []float64{y}
		}
		for _, edge := range edges {
			d := math.Abs(v.v - edge)
			if d < bestY && d <= threshold {
				bestY = d
				shiftY = v.v - edge
				snapped = append(snapped, v.name)
			}
		}
	}
	x += shiftX
	y += shiftY
	if textXY {
		l.XY[0], l.XY[1] = x, y
	} else {
		l.Box[0], l.Box[1] = x, y
	}
	return snapped
}

func (s *Service) snapFaceGuides(ctx context.Context, raw json.RawMessage) []poster.Box {
	var spec poster.Spec
	if json.Unmarshal(raw, &spec) != nil {
		return nil
	}
	var renderer PosterRenderer
	switch configured := s.renderer.(type) {
	case PosterRenderer:
		renderer = configured
	case *PosterRenderer:
		if configured != nil {
			renderer = *configured
		}
	}
	if renderer.Faces == nil || renderer.Frames == nil {
		return nil
	}
	boxes := make([]poster.Box, 0)
	for _, layer := range spec.Layers {
		if layer.Type != "frame" {
			continue
		}
		video := layer.Video
		if video == "" {
			video = spec.Video
		}
		if video == "" {
			continue
		}
		faces, err := renderer.Faces.Faces(ctx, video, layer.T)
		if err != nil || len(faces) == 0 {
			continue
		}
		frame, err := renderer.Frames.Grab(ctx, video, layer.T, 1920)
		if err != nil {
			continue
		}
		largest := faces[0]
		for _, face := range faces[1:] {
			if face.W*face.H > largest.W*largest.H {
				largest = face
			}
		}
		if box, ok := poster.ResolveFaceBox(layer, largest, frame); ok {
			boxes = append(boxes, box)
		}
	}
	return boxes
}

// CropLayer changes crop numbers or applies focus/zoom/pan to a real source frame.
func (s *Service) CropLayer(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, in CropInput) (Thumbnail, error) {
	current, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return Thumbnail{}, err
	}
	return s.Mutate(ctx, a, id, rev, "crop_layer", "Adjusted frame crop", func(raw map[string]any) error {
		specBytes, _ := json.Marshal(raw)
		spec, e := poster.ParseSpec(promoteTextLayerFontSizes(specBytes))
		if e != nil {
			return e
		}
		if index < 0 || index >= len(spec.Layers) || spec.Layers[index].Type != "frame" {
			return errors.New("crop can only be applied to a frame layer")
		}
		if len(in.Crop) != 0 && len(in.Crop) != 4 {
			return errors.New("crop must contain x0, y0, x1, y1")
		}
		if len(in.Crop) == 0 && in.CropFocus == nil && len(in.Pan) == 0 && in.Zoom == 0 {
			return errors.New("crop, focus, pan, or zoom is required")
		}
		if len(in.Pan) != 0 && len(in.Pan) != 2 {
			return errors.New("pan must contain x and y")
		}
		if in.Zoom < 0 || math.IsNaN(in.Zoom) || math.IsInf(in.Zoom, 0) {
			return errors.New("zoom must be finite and nonnegative")
		}
		l := &spec.Layers[index]
		if len(in.Crop) == 4 {
			l.Crop = append([]float64(nil), in.Crop...)
		} else {
			renderer, ok := s.renderer.(PosterRenderer)
			if !ok || renderer.Frames == nil {
				return errors.New("frame source is unavailable")
			}
			video := l.Video
			if video == "" {
				video = spec.Video
			}
			img, e := renderer.Frames.Grab(ctx, video, l.T, 1920)
			if e != nil {
				return e
			}
			_ = img
			x0, y0, x1, y1 := 0.0, 0.0, 1920.0, 1080.0
			if len(l.Crop) == 4 {
				x0, y0, x1, y1 = l.Crop[0], l.Crop[1], l.Crop[2], l.Crop[3]
			}
			cx, cy := (x0+x1)/2, (y0+y1)/2
			focusSet := false
			if in.CropFocus != nil {
				switch focus := in.CropFocus.(type) {
				case string:
					if focus == "center" {
						cx, cy = 960, 540
						focusSet = true
					} else if focus == "face" {
						provider := renderer.faceProvider()
						if provider == nil {
							return errors.New("face crop is unavailable")
						}
						faces, e := provider.Faces(ctx, video, l.T)
						if e != nil {
							return e
						}
						if len(faces) == 0 {
							return errors.New("face crop is unavailable")
						}
						f := faces[0]
						cx, cy = f.X+f.W/2, f.Y+f.H/2
						focusSet = true
					} else {
						return errors.New("unsupported crop focus")
					}
				case []float64:
					if len(focus) != 2 {
						return errors.New("crop focus must contain x and y")
					}
					cx, cy = focus[0]*1920, focus[1]*1080
					focusSet = true
				case []any:
					if len(focus) != 2 {
						return errors.New("crop focus must contain x and y")
					}
					x, okX := focus[0].(float64)
					y, okY := focus[1].(float64)
					if !okX || !okY || math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) || x < 0 || x > 1 || y < 0 || y > 1 {
						return errors.New("crop focus must contain normalized x and y")
					}
					cx, cy = x*1920, y*1080
					focusSet = true
				default:
					return errors.New("crop focus must be center, face, or normalized x/y")
				}
			}
			if in.Zoom > 0 || focusSet {
				zoom := in.Zoom
				if zoom <= 0 {
					zoom = 1
				}
				factor := 1 / zoom
				if factor < .1 {
					factor = .1
				}
				if factor > 10 {
					factor = 10
				}
				halfW, halfH := (x1-x0)*factor/2, (y1-y0)*factor/2
				x0, x1 = cx-halfW, cx+halfW
				y0, y1 = cy-halfH, cy+halfH
			}
			if len(in.Pan) == 2 {
				x0 += in.Pan[0]
				x1 += in.Pan[0]
				y0 += in.Pan[1]
				y1 += in.Pan[1]
			}
			w, h := 1920.0, 1080.0
			cropW, cropH := math.Min(x1-x0, w), math.Min(y1-y0, h)
			x0 = math.Max(0, math.Min(w-cropW, x0))
			y0 = math.Max(0, math.Min(h-cropH, y0))
			x1, y1 = x0+cropW, y0+cropH
			if x1 <= x0 || y1 <= y0 {
				return errors.New("crop is outside source frame")
			}
			l.Crop = []float64{x0, y0, x1, y1}
		}
		l.CropFocus = in.CropFocus
		out, e := json.Marshal(spec)
		if e != nil {
			return e
		}
		var updated map[string]any
		if e = json.Unmarshal(out, &updated); e != nil {
			return e
		}
		for k := range raw {
			delete(raw, k)
		}
		for k, v := range updated {
			raw[k] = v
		}
		return s.validateProjectSources(ctx, a.UserID, current.ProjectID, out)
	})
}

// SetLayout changes the panel geometry and re-resolves every stored semantic placement.
func (s *Service) SetLayout(ctx context.Context, a Actor, id pgtype.UUID, rev *int, layout string) (Thumbnail, error) {
	if layout != "split" && layout != "subject_big" && layout != "stack916" {
		return Thumbnail{}, errors.New("layout must be split, subject_big, or stack916")
	}
	current, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return Thumbnail{}, err
	}
	return s.Mutate(ctx, a, id, rev, "set_layout", "Changed thumbnail layout", func(raw map[string]any) error {
		b, _ := json.Marshal(raw)
		spec, e := decodeStoredSpec(b)
		if e != nil {
			return e
		}
		if spec.Layout == layout {
			return nil
		}
		video, subjectT, hostT := spec.Video, 0.0, 0.0
		oldFrames := []poster.Layer{}
		oldTexts := []poster.Layer{}
		for _, l := range spec.Layers {
			if l.Type == "frame" {
				if video == "" {
					video = l.Video
				}
				oldFrames = append(oldFrames, l)
			}
			if l.Type == "text" {
				oldTexts = append(oldTexts, l)
			}
		}
		lines := make([][]poster.Word, len(oldTexts))
		for i, l := range oldTexts {
			lines[i] = l.Words
		}
		if len(oldFrames) > 0 {
			subjectT = oldFrames[0].T
		}
		if len(oldFrames) > 1 {
			hostT = oldFrames[1].T
		}
		base, e := poster.BuiltinLayout(layout, spec.Size, spec.Style, video, subjectT, hostT, lines)
		if e != nil {
			return e
		}
		base.Quality = spec.Quality
		base.Override = spec.Override
		base.Video = spec.Video
		base.Style = spec.Style
		fi, ti := 0, 0
		for i := range base.Layers {
			if base.Layers[i].Type == "frame" && fi < len(oldFrames) {
				old := oldFrames[fi]
				base.Layers[i].Video, base.Layers[i].T, base.Layers[i].Crop, base.Layers[i].Fit, base.Layers[i].CropFocus = old.Video, old.T, old.Crop, old.Fit, old.CropFocus
				fi++
			}
			if base.Layers[i].Type == "text" && ti < len(oldTexts) {
				old := oldTexts[ti]
				base.Layers[i].Words, base.Layers[i].Color, base.Layers[i].Size = old.Words, old.Color, old.Size
				ti++
			}
		}
		spec = base
		if e := s.ResolveProjectPlacements(ctx, a.UserID, current.ProjectID, &spec); e != nil {
			return e
		}
		out, e := json.Marshal(spec)
		if e != nil {
			return e
		}
		var updated map[string]any
		if e = json.Unmarshal(out, &updated); e != nil {
			return e
		}
		for k := range raw {
			delete(raw, k)
		}
		for k, v := range updated {
			raw[k] = v
		}
		return nil
	})
}

// ImportSpec explicitly imports a spec and repairs missing frame sources only from caller mappings.
func (s *Service) ImportSpec(ctx context.Context, a Actor, project pgtype.UUID, in CreateInput, byTimestamp map[float64]string) (Thumbnail, error) {
	if len(in.Spec) == 0 {
		return Thumbnail{}, errors.New("import spec is required")
	}
	if in.ConvertLegacy {
		spec, err := poster.ConvertLegacySpec(in.Spec, byTimestamp)
		if err != nil {
			return Thumbnail{}, err
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			return Thumbnail{}, err
		}
		in.Spec = raw
	} else if err := validateSpecJSON(in.Spec, in.Size); err != nil {
		return Thumbnail{}, err
	}
	return s.Create(ctx, a, project, in)
}

// ImportSpecSources explicitly maps legacy source aliases before creating the thumbnail.
func (s *Service) ImportSpecSources(ctx context.Context, a Actor, project pgtype.UUID, in CreateInput, sources map[string]string) (Thumbnail, error) {
	if len(in.Spec) == 0 {
		return Thumbnail{}, errors.New("import spec is required")
	}
	var spec poster.Spec
	var err error
	if in.ConvertLegacy {
		byTimestamp := map[float64]string{}
		for alias, video := range sources {
			if t, e := strconv.ParseFloat(strings.TrimSpace(alias), 64); e == nil {
				byTimestamp[t] = video
			}
		}
		spec, err = poster.ConvertLegacySpec(in.Spec, byTimestamp)
	} else {
		spec, err = poster.ParseSpec(in.Spec)
	}
	if err != nil {
		return Thumbnail{}, err
	}
	if len(sources) != 0 {
		spec, err = poster.RepairSpecSourceAliases(spec, sources)
		if err != nil {
			return Thumbnail{}, err
		}
	} else {
		// Canonical specs already carrying their source IDs need no alias map.
		// Still reject unresolved frame layers rather than guessing a video.
		for _, layer := range spec.Layers {
			if layer.Type == "frame" && layer.Video == "" && spec.Video == "" {
				return Thumbnail{}, errors.New("source mapping is required for frame layers without a video ID")
			}
		}
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return Thumbnail{}, err
	}
	in.Spec = raw
	return s.Create(ctx, a, project, in)
}

// HistoryItem is one immutable edit entry.
type HistoryItem struct {
	Rev             int       `json:"rev"`
	At              time.Time `json:"at"`
	Author          Actor     `json:"author"`
	Action, Summary string
}

// History returns recent thumbnail edits, newest first.
func (s *Service) History(ctx context.Context, a Actor, id pgtype.UUID, limit int) ([]HistoryItem, error) {
	if _, err := s.loadAuthorized(ctx, a, id); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 100 {
		limit = 50
	}
	rows, err := s.db.Queries(ctx).ListThumbnailHistory(ctx, &db.ListThumbnailHistoryParams{ThumbnailID: id, RowLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := []HistoryItem{}
	for _, row := range rows {
		h := HistoryItem{Rev: int(row.Rev), At: row.At.Time, Author: Actor{ActorID: row.AuthorID, Kind: row.AuthorKind, Name: row.AuthorName}, Action: row.Action, Summary: row.Summary}
		out = append(out, h)
	}
	return out, nil
}

func (s *Service) historyRestore(ctx context.Context, a Actor, id pgtype.UUID, expected int, redo bool) (Thumbnail, error) {
	if err := validActor(a); err != nil {
		return Thumbnail{}, err
	}
	current, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return Thumbnail{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Thumbnail{}, err
	}
	defer tx.Rollback(ctx)
	if err = markThumbBot(ctx, tx, a.Kind); err != nil {
		return Thumbnail{}, err
	}
	q := s.db.Queries(ctx).WithTx(tx)
	locked, err := q.GetStitchThumbnailForUpdate(ctx, id)
	if err != nil {
		return Thumbnail{}, ErrNotFound
	}
	currSpec, rev, lastKind := locked.Spec, int(locked.Rev), locked.LastEditorKind
	if rev != expected {
		return Thumbnail{}, &ConflictError{CurrentRev: rev}
	}
	if a.Kind == "bot" && lastKind == "human" {
		return Thumbnail{}, &ConflictError{CurrentRev: rev, LastEditor: current.LastEditor}
	}
	history, err := q.ListThumbnailHistory(ctx, &db.ListThumbnailHistoryParams{ThumbnailID: id, RowLimit: 10000})
	if err != nil {
		return Thumbnail{}, err
	}
	chron := make([]*db.ThumbHistory, len(history))
	for i := range history {
		chron[len(history)-1-i] = history[i]
	}
	active := map[int32]bool{}
	entries := map[int32]*db.ThumbHistory{}
	undoRows := map[int32]*db.ThumbHistory{}
	redone := map[int32]bool{}
	var lastMeaningful int32
	for _, h := range chron {
		switch h.Action {
		case "undo":
			if h.UndoOfRev != nil {
				active[*h.UndoOfRev] = false
				undoRows[h.Rev] = h
			}
		case "redo":
			if h.RedoOfRev != nil {
				redone[*h.RedoOfRev] = true
				if u := undoRows[*h.RedoOfRev]; u != nil && u.UndoOfRev != nil {
					active[*u.UndoOfRev] = true
				}
			}
		case "create", "render", "render_error":
		default:
			entries[h.Rev] = h
			active[h.Rev] = true
			lastMeaningful = h.Rev
		}
	}
	var target *db.ThumbHistory
	var undoPointer, redoPointer *int32
	targetRev := int32(0)
	if !redo {
		for i := len(chron) - 1; i >= 0; i-- {
			h := chron[i]
			if entries[h.Rev] != nil && active[h.Rev] {
				target = h
				targetRev = h.Rev
				break
			}
		}
		undoPointer = &targetRev
	} else {
		for i := len(chron) - 1; i >= 0; i-- {
			h := chron[i]
			if h.Action == "undo" && !redone[h.Rev] && h.UndoOfRev != nil && h.Rev > lastMeaningful {
				target = entries[*h.UndoOfRev]
				targetRev = h.Rev
				redoPointer = &targetRev
				break
			}
		}
	}
	if target == nil {
		return Thumbnail{}, ErrConflict
	}
	projectBefore, err := q.GetProjectThumbnailForUpdate(ctx, &db.GetProjectThumbnailForUpdateParams{ID: current.ProjectID, OwnerID: current.Author.UserID})
	if err != nil {
		return Thumbnail{}, err
	}
	beforeReview := stitch.ReviewStatus(ctx, q, current.Author.UserID, current.ProjectID)
	newSpec := target.SpecBefore
	newProject := projectBefore
	if redo {
		newSpec = target.SpecAfter
	}
	selection := target.Action == "set_project_thumbnail"
	if selection {
		if redo {
			newProject = target.ProjectThumbnailAfter
		} else {
			newProject = target.ProjectThumbnailBefore
		}
	}
	change := map[bool]string{false: "undo", true: "redo"}[redo]
	if err = q.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: id, Rev: int32(rev + 1), AuthorKind: a.Kind, AuthorID: a.id(), AuthorName: a.Name, Action: change, Summary: map[bool]string{false: "Undid thumbnail edit", true: "Redid thumbnail edit"}[redo], SpecBefore: currSpec, SpecAfter: newSpec, ProjectThumbnailBefore: projectBefore, ProjectThumbnailAfter: newProject, UndoOfRev: undoPointer, RedoOfRev: redoPointer}); err != nil {
		return Thumbnail{}, err
	}
	if selection {
		if _, err = q.SetProjectThumbnail(ctx, &db.SetProjectThumbnailParams{ThumbnailID: newProject, ID: current.ProjectID, OwnerID: current.Author.UserID}); err != nil {
			return Thumbnail{}, err
		}
		if _, err = q.RecordThumbnailProjectSelection(ctx, &db.RecordThumbnailProjectSelectionParams{AuthorKind: a.Kind, ID: id, Rev: int32(rev)}); err != nil {
			return Thumbnail{}, err
		}
	} else {
		if _, err = q.UpdateStitchThumbnail(ctx, &db.UpdateStitchThumbnailParams{Spec: newSpec, AuthorKind: a.Kind, ID: id, Rev: int32(rev)}); err != nil {
			return Thumbnail{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return Thumbnail{}, err
	}
	stitch.NoteReviewDrift(ctx, s.db.Queries(ctx), current.ProjectID, current.Author.UserID, beforeReview)
	return s.loadAuthorized(ctx, a, id)
}

// Undo restores the prior spec as a new revision, preserving an undo trail.
func (s *Service) Undo(ctx context.Context, a Actor, id pgtype.UUID, rev int) (Thumbnail, error) {
	return s.historyRestore(ctx, a, id, rev, false)
}

// Redo reapplies the spec captured by the most recent undo entry.
func (s *Service) Redo(ctx context.Context, a Actor, id pgtype.UUID, rev int) (Thumbnail, error) {
	return s.historyRestore(ctx, a, id, rev, true)
}

// SetProjectThumbnail selects a rendered thumbnail belonging to the project.
func (s *Service) SetProjectThumbnail(ctx context.Context, a Actor, project, thumb pgtype.UUID, expectedRev ...int) (pgtype.UUID, error) {
	if err := validActor(a); err != nil {
		return pgtype.UUID{}, err
	}
	owner, err := s.projects.ResolveOwner(ctx, a.UserID, project)
	if err != nil {
		return pgtype.UUID{}, ErrNotFound
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return pgtype.UUID{}, err
	}
	defer tx.Rollback(ctx)
	if err = markThumbBot(ctx, tx, a.Kind); err != nil {
		return pgtype.UUID{}, err
	}
	q := s.db.Queries(ctx).WithTx(tx)
	selected, err := q.GetStitchThumbnailForUpdate(ctx, thumb)
	if err != nil || selected.ProjectID != project {
		return pgtype.UUID{}, ErrNotFound
	}
	if len(expectedRev) > 0 && int(selected.Rev) != expectedRev[0] {
		return pgtype.UUID{}, &ConflictError{CurrentRev: int(selected.Rev)}
	}
	before, err := q.GetProjectThumbnailForUpdate(ctx, &db.GetProjectThumbnailForUpdateParams{ID: project, OwnerID: owner})
	if err != nil {
		return pgtype.UUID{}, ErrNotFound
	}
	if selected.Status != "rendered" {
		return pgtype.UUID{}, errors.New("thumbnail must be rendered before selection")
	}
	beforeReview := stitch.ReviewStatus(ctx, q, owner, project)
	if _, err = q.SetProjectThumbnail(ctx, &db.SetProjectThumbnailParams{ThumbnailID: thumb, ID: project, OwnerID: owner}); err != nil {
		return pgtype.UUID{}, err
	}
	if err = q.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: thumb, Rev: selected.Rev + 1, AuthorKind: a.Kind, AuthorID: a.id(), AuthorName: a.Name, Action: "set_project_thumbnail", Summary: "Set project thumbnail", SpecBefore: selected.Spec, SpecAfter: selected.Spec, ProjectThumbnailBefore: before, ProjectThumbnailAfter: thumb}); err != nil {
		return pgtype.UUID{}, err
	}
	if _, err = q.RecordThumbnailProjectSelection(ctx, &db.RecordThumbnailProjectSelectionParams{AuthorKind: a.Kind, ID: thumb, Rev: selected.Rev}); err != nil {
		return pgtype.UUID{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return pgtype.UUID{}, err
	}
	stitch.NoteReviewDrift(ctx, s.db.Queries(ctx), project, owner, beforeReview)
	return thumb, nil
}
