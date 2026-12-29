package thumbs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"sort"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/image/draw"
	"thirdcoast.systems/rewind/internal/clipart"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/library"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Inspection is a non-persistent render and its explicit face/safe-zone status.
type Inspection struct {
	Available bool           `json:"available"`
	OK        bool           `json:"ok"`
	Problems  []string       `json:"problems"`
	Preview   RenderArtifact `json:"preview"`
}

// Runtime contains the shared renderer dependencies used by the web editor and MCP.
// Both interfaces are exposed so read-only preview code can share the exact source
// frame and style resolution behavior without invoking the persistent Render method.
type Runtime struct {
	Service  *Service
	Frames   poster.FrameProvider
	Renderer Renderer
	Clipart  *clipart.Store
	previews *previewCache
}

type previewCache struct {
	mu      sync.Mutex
	entries map[string]RenderArtifact
	keys    []string
	pending map[string]*previewRender
}

type previewRender struct {
	done     chan struct{}
	artifact RenderArtifact
	err      error
}

func copyPreview(artifact RenderArtifact) RenderArtifact {
	artifact.JPEG = append([]byte(nil), artifact.JPEG...)
	artifact.Problems = append([]string(nil), artifact.Problems...)
	return artifact
}

func (c *previewCache) render(ctx context.Context, key string, build func() (RenderArtifact, error)) (RenderArtifact, error) {
	c.mu.Lock()
	if cached, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return copyPreview(cached), nil
	}
	if pending := c.pending[key]; pending != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return RenderArtifact{}, ctx.Err()
		case <-pending.done:
			return copyPreview(pending.artifact), pending.err
		}
	}
	if c.pending == nil {
		c.pending = make(map[string]*previewRender)
	}
	pending := &previewRender{done: make(chan struct{})}
	c.pending[key] = pending
	c.mu.Unlock()

	pending.artifact, pending.err = build()
	c.mu.Lock()
	if pending.err == nil {
		if len(c.keys) >= 64 {
			delete(c.entries, c.keys[0])
			c.keys = c.keys[1:]
		}
		c.entries[key] = pending.artifact
		c.keys = append(c.keys, key)
	}
	delete(c.pending, key)
	close(pending.done)
	c.mu.Unlock()
	return copyPreview(pending.artifact), pending.err
}

// NewRuntime builds one authorized frame provider, style resolver, renderer, and
// thumbnail service for the web process. Callers should pass Runtime.Service to
// both browser and MCP adapters.
func NewRuntime(database *db.DatabaseConnection, exportsDir string) Runtime {
	provider := authorizedFrames{db: database}
	drawings := clipart.NewStore(database, exportsDir, nil)
	plates := library.New(database, exportsDir)
	var service *Service
	renderer := PosterRenderer{
		Frames:  provider,
		Faces:   provider,
		SVGs:    drawings,
		Library: libraryReader{Store: plates},
		Masks:   maskReader{Store: plates},
		ResolveStyle: func(ctx context.Context, project pgtype.UUID, key string) (poster.Style, error) {
			if service == nil {
				return poster.Style{}, errors.New("thumbnail runtime is not initialized")
			}
			return service.ResolveProjectStyle(ctx, project, key)
		},
		ResolveSpecStyle: func(ctx context.Context, project pgtype.UUID, spec poster.Spec) (poster.Style, error) {
			if service == nil {
				return poster.Style{}, errors.New("thumbnail runtime is not initialized")
			}
			return service.ResolveSpecStyle(ctx, project, spec)
		},
	}
	service = NewService(database, renderer, StitchAssetWriter{Store: stitch.NewStore(database), ExportsDir: exportsDir})
	service.UseStickerLibrary(drawings)
	service.UseLibrary(plates)
	service.UseSubjectCapturer(vision.SubjectMaskProvider{Client: vision.FromEnv(), Source: provider})
	return Runtime{Service: service, Frames: provider, Renderer: renderer, Clipart: drawings, previews: &previewCache{entries: make(map[string]RenderArtifact)}}
}

// NewRuntimeService is a convenience for adapters that do not need preview access.
func NewRuntimeService(database *db.DatabaseConnection, exportsDir string) *Service {
	return NewRuntime(database, exportsDir).Service
}

// Preview renders the currently authorized thumbnail without persisting an
// asset or revision. It deliberately validates every referenced source through
// the same project and tenant checks used by Create and Render.
func (r Runtime) Preview(ctx context.Context, actor Actor, id pgtype.UUID, force bool) (RenderArtifact, error) {
	t, err := r.Service.Get(ctx, actor, id)
	if err != nil {
		return RenderArtifact{}, err
	}
	if err = r.Service.validateProjectSources(ctx, actor.UserID, t.ProjectID, t.Spec); err != nil {
		return RenderArtifact{}, err
	}
	var spec poster.Spec
	if err = json.Unmarshal(t.Spec, &spec); err != nil {
		return RenderArtifact{}, err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return RenderArtifact{}, err
	}
	return r.Renderer.Render(ctx, t.ProjectID, raw, force)
}

// Inspect validates one authorized thumbnail through the shared renderer and
// reports unavailable face analysis separately from a verified safe result.
func (r Runtime) Inspect(ctx context.Context, actor Actor, id pgtype.UUID) (Inspection, error) {
	preview, err := r.Preview(ctx, actor, id, true)
	if err != nil {
		return Inspection{Available: !strings.Contains(strings.ToLower(err.Error()), "face detection unavailable"), Problems: []string{err.Error()}}, err
	}
	available := true
	for _, problem := range preview.Problems {
		if strings.Contains(strings.ToLower(problem), "face detection unavailable") {
			available = false
		}
	}
	return Inspection{Available: available, OK: available && len(preview.Problems) == 0, Problems: preview.Problems, Preview: preview}, nil
}

// RenderDraft authorizes and renders an unpersisted spec through the same
// provider and style resolver used by durable renders.
func (r Runtime) RenderDraft(ctx context.Context, actor Actor, projectID pgtype.UUID, raw []byte, force bool) (RenderArtifact, error) {
	if err := r.Service.ValidateDraft(ctx, actor, projectID, raw); err != nil {
		return RenderArtifact{}, err
	}
	return r.Renderer.Render(ctx, projectID, raw, force)
}

// ResolveFrameAsset returns a source asset only when the authenticated actor
// can read the project and the video is an actual source in its document.
// MCP frame suggestions use this instead of an unscoped video-id lookup.
func (r Runtime) ResolveFrameAsset(ctx context.Context, actor Actor, projectID pgtype.UUID, videoID string) (frames.Asset, error) {
	snapshot, err := stitch.NewStore(r.Service.db).ReadSnapshot(ctx, actor.UserID, projectID)
	if err != nil {
		return frames.Asset{}, errors.New("project is unavailable")
	}
	found := false
	for _, segment := range snapshot.Document.Segments {
		if segment.VideoID == videoID {
			found = true
			break
		}
	}
	if !found {
		return frames.Asset{}, errors.New("video is not a source in this project")
	}
	return resolveVideoFrameAsset(ctx, r.Service.db, videoID)
}

// SuggestProjectFrames uses the approved loudness/reaction scorer over only
// source videos represented in an authorized Stitch document.
func (r Runtime) SuggestProjectFrames(ctx context.Context, actor Actor, projectID pgtype.UUID, limit int) ([]Suggestion, error) {
	snapshot, err := stitch.NewStore(r.Service.db).ReadSnapshot(ctx, actor.UserID, projectID)
	if err != nil {
		return nil, errors.New("project is unavailable")
	}
	request := SuggestionRequest{Limit: limit}
	for _, segment := range snapshot.Document.Segments {
		if (segment.Type != "video" && segment.Type != "clip") || segment.VideoID == "" {
			continue
		}
		request.Segments = append(request.Segments, ProjectSegment{VideoID: segment.VideoID, ProjectStartUS: segment.StartUS, SourceInUS: segment.SourceInUS, DurationUS: segment.DurationUS})
	}
	faces := poster.FaceProvider(nil)
	if renderer, ok := r.Renderer.(PosterRenderer); ok {
		faces = renderer.Faces
	}
	return SuggestFrames(ctx, request, authorizedSuggestionAssets{runtime: r, actor: actor, project: projectID}, faces)
}

type authorizedSuggestionAssets struct {
	runtime Runtime
	actor   Actor
	project pgtype.UUID
}

func (s authorizedSuggestionAssets) Asset(ctx context.Context, videoID string) (frames.Asset, error) {
	return s.runtime.ResolveFrameAsset(ctx, s.actor, s.project, videoID)
}

// PreviewVariant renders a server-side, low-resolution preview for one target
// size. It scales a copy of the stored geometry and never writes back to the
// thumbnail. Cache keys include the revision, spec, resolved style, target,
// output width, and local source-file fingerprint.
func (r Runtime) PreviewVariant(ctx context.Context, actor Actor, id pgtype.UUID, target string, width, expectedRevision int) (RenderArtifact, error) {
	if width < 1 || width > 640 {
		return RenderArtifact{}, errors.New("preview width must be 1..640")
	}
	t, err := r.Service.Get(ctx, actor, id)
	if err != nil {
		return RenderArtifact{}, err
	}
	if expectedRevision > 0 && expectedRevision != t.Rev {
		return RenderArtifact{}, &ConflictError{CurrentRev: t.Rev, LastEditor: t.LastEditor}
	}
	if err = r.Service.validateProjectSources(ctx, actor.UserID, t.ProjectID, t.Spec); err != nil {
		return RenderArtifact{}, err
	}
	var spec poster.Spec
	if err = json.Unmarshal(t.Spec, &spec); err != nil {
		return RenderArtifact{}, err
	}
	var targetW, targetH int
	switch target {
	case "yt":
		targetW, targetH = 1280, 720
	case "long":
		targetW, targetH = 1920, 1080
	case "short":
		targetW, targetH = 1080, 1920
	default:
		return RenderArtifact{}, errors.New("size must be yt, long, or short")
	}
	if targetH < 1 {
		targetH = 1
	}
	if len(spec.Size) != 2 || spec.Size[0] < 1 || spec.Size[1] < 1 {
		return RenderArtifact{}, errors.New("thumbnail spec has invalid dimensions")
	}
	style, err := r.Service.ResolveSpecStyle(ctx, t.ProjectID, spec)
	if err != nil {
		return RenderArtifact{}, err
	}
	styleRaw, err := json.Marshal(style)
	if err != nil {
		return RenderArtifact{}, err
	}
	ids := make(map[string]struct{})
	if spec.Video != "" {
		ids[spec.Video] = struct{}{}
	}
	for _, layer := range spec.Layers {
		if layer.Type == "frame" {
			video := layer.Video
			if video == "" {
				video = spec.Video
			}
			if video != "" {
				ids[video] = struct{}{}
			}
		}
	}
	videoIDs := make([]string, 0, len(ids))
	for video := range ids {
		videoIDs = append(videoIDs, video)
	}
	sort.Strings(videoIDs)
	fingerprints := make([]string, 0, len(videoIDs))
	for _, video := range videoIDs {
		asset, e := resolveVideoFrameAsset(ctx, r.Service.db, video)
		if e != nil {
			return RenderArtifact{}, e
		}
		fingerprint := frames.Fingerprint(asset)
		if fingerprint == "" {
			return RenderArtifact{}, errors.New("thumbnail source fingerprint unavailable")
		}
		fingerprints = append(fingerprints, video+":"+fingerprint)
	}
	tenantScope, _ := plugin.TenantScope(ctx)
	keyData, err := json.Marshal(struct {
		Actor, Project, Tenant, Spec, Style, Fingerprints string
		Revision, Width                                   int
		Target                                            string
	}{actor.UserID.String(), t.ProjectID.String(), tenantScope, string(t.Spec), string(styleRaw), fmt.Sprint(fingerprints), t.Rev, width, target})
	if err != nil {
		return RenderArtifact{}, err
	}
	digest := sha256.Sum256(keyData)
	key := hex.EncodeToString(digest[:])
	if r.previews == nil {
		r.previews = &previewCache{entries: make(map[string]RenderArtifact)}
	}
	return r.previews.render(ctx, key, func() (RenderArtifact, error) {
		return r.renderPreviewVariant(ctx, t.ProjectID, spec, style, targetW, targetH, width)
	})
}

func (r Runtime) renderPreviewVariant(ctx context.Context, project pgtype.UUID, spec poster.Spec, style poster.Style, targetW, targetH, width int) (RenderArtifact, error) {
	originalW, originalH := spec.Size[0], spec.Size[1]
	sx, sy := float64(targetW)/float64(originalW), float64(targetH)/float64(originalH)
	fontScale := sx
	if sy < fontScale {
		fontScale = sy
	}
	for i := range spec.Layers {
		layer := &spec.Layers[i]
		if len(layer.Box) == 4 {
			layer.Box[0] *= sx
			layer.Box[1] *= sy
			layer.Box[2] *= sx
			layer.Box[3] *= sy
		}
		if len(layer.XY) == 2 {
			layer.XY[0] *= sx
			layer.XY[1] *= sy
		}
		layer.Size *= fontScale
		layer.MaxW *= sx
		layer.BorderW *= fontScale
	}
	spec.Size = []int{targetW, targetH}
	spec.ResolvedStyle = &style
	if renderer, ok := r.Renderer.(PosterRenderer); ok {
		return renderer.renderPreview(ctx, spec, width)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return RenderArtifact{}, err
	}
	artifact, err := r.Renderer.Render(ctx, project, raw, true)
	if err != nil {
		return RenderArtifact{}, err
	}
	// Custom renderers return an encoded canonical image.
	previewW := width
	previewH := targetH * previewW / targetW
	if previewH < 1 {
		previewH = 1
	}
	if previewW != targetW || previewH != targetH {
		decoded, decodeErr := jpeg.Decode(bytes.NewReader(artifact.JPEG))
		if decodeErr != nil {
			return RenderArtifact{}, fmt.Errorf("decode canonical thumbnail preview: %w", decodeErr)
		}
		scaled := image.NewRGBA(image.Rect(0, 0, previewW, previewH))
		draw.CatmullRom.Scale(scaled, scaled.Bounds(), decoded, decoded.Bounds(), draw.Over, nil)
		var encoded bytes.Buffer
		if encodeErr := jpeg.Encode(&encoded, scaled, &jpeg.Options{Quality: 82}); encodeErr != nil {
			return RenderArtifact{}, fmt.Errorf("encode scaled thumbnail preview: %w", encodeErr)
		}
		artifact.JPEG = encoded.Bytes()
		artifact.Width, artifact.Height = previewW, previewH
		artifact.Quality = 82
	}
	return artifact, nil
}

type authorizedFrames struct {
	db *db.DatabaseConnection
}

var _ poster.SubjectMaskProvider = authorizedFrames{}

// SubjectFrame uses the same source and exact timestamp as the poster renderer.
func (p authorizedFrames) SubjectFrame(ctx context.Context, videoID string, at float64) ([]byte, error) {
	return p.jpegAt(ctx, videoID, at, 1920)
}

func (p authorizedFrames) Grab(ctx context.Context, videoID string, at float64, width int) (image.Image, error) {
	raw, err := p.jpegAt(ctx, videoID, at, width)
	if err != nil {
		return nil, err
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	return img, err
}

// Faces reads the stored face index. It does not call a detector.
func (p authorizedFrames) Faces(ctx context.Context, videoID string, at float64) ([]poster.Face, error) {
	rows, err := poster.LoadFacesNear(ctx, p.db, videoID, at)
	if err != nil {
		return nil, err
	}
	return poster.ReferenceFaces(rows), nil
}

// SubjectMask reports that no person mask is stored. It does not call a segmenter.
func (p authorizedFrames) SubjectMask(context.Context, string, float64) (image.Image, error) {
	return nil, errors.New("no stored subject mask")
}

func (p authorizedFrames) jpegAt(ctx context.Context, videoID string, at float64, width int) ([]byte, error) {
	asset, err := resolveVideoFrameAsset(ctx, p.db, videoID)
	if err != nil {
		return nil, err
	}
	fs, err := frames.Default.Get(ctx, asset, []float64{at}, "detail", width)
	if err != nil {
		return nil, err
	}
	if len(fs) == 0 || fs[0].Error != "" {
		if len(fs) > 0 {
			return nil, errors.New(fs[0].Error)
		}
		return nil, errors.New("source frame is unavailable")
	}
	return fs[0].JPEG, nil
}

func resolveVideoFrameAsset(ctx context.Context, database *db.DatabaseConnection, videoID string) (frames.Asset, error) {
	var id pgtype.UUID
	if err := id.Scan(videoID); err != nil {
		return frames.Asset{}, errors.New("invalid source video id")
	}
	tenant := db.OSSTenant()
	if rawTenant, scoped := plugin.TenantScope(ctx); scoped {
		tenant = db.ParseTenant(rawTenant)
		if !tenant.Valid {
			return frames.Asset{}, errors.New("valid workspace scope is required")
		}
	}
	v, err := database.Queries(ctx).GetTenantVideoByID(ctx, &db.GetTenantVideoByIDParams{ID: id, TenantID: tenant})
	if err != nil || v == nil {
		return frames.Asset{}, errors.New("source video is unavailable")
	}
	path := ""
	if v.VideoPath != nil {
		path = *v.VideoPath
	}
	duration := 0.0
	if v.DurationSeconds != nil {
		duration = float64(*v.DurationSeconds)
	}
	return frames.Resolve(videoID, path, duration)
}
