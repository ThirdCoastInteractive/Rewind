package thumbs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const templateRenderSummary = "template render"

// ProjectLockError returns the lock-query error unchanged.
// A true lock is "project thumbnail is locked" and must not be treated as writable.
// A nil or false lock means the project can take a new draft.
func ProjectLockError(locked *bool, queryErr error) error {
	if queryErr != nil {
		return queryErr
	}
	if locked != nil && *locked {
		return errors.New("project thumbnail is locked")
	}
	return nil
}

// TemplateEditorDocument builds a poster spec the editor can open for a template render.
// 1280x720 uses preset yt, 1080x1920 uses short, and 1920x1080 uses long.
// poster.ParseSpec accepts only those three sizes. Any other pixel size is kept
// on the thumbnail row; the stored spec falls back to 1920x1080 and preset long
// when ParseSpec rejects the real size.
func TemplateEditorDocument(text string, w, h int) (preset string, raw []byte, err error) {
	if w < 1 || h < 1 {
		return "", nil, errors.New("image size is required")
	}
	preset, sw, sh := editorPreset(w, h)
	raw, err = editorSpec(text, sw, sh)
	if err != nil && (sw != 1920 || sh != 1080) {
		preset = "long"
		raw, err = editorSpec(text, 1920, 1080)
	}
	if err != nil {
		return "", nil, err
	}
	return preset, raw, nil
}

func editorPreset(w, h int) (preset string, sw, sh int) {
	switch {
	case w == 1280 && h == 720:
		return "yt", w, h
	case w == 1080 && h == 1920:
		return "short", w, h
	default:
		return "long", w, h
	}
}

// IsEditorStub reports the placeholder document stored beside a template JPEG.
// That document is a full-bleed #111111 bar and one centered text layer.
// Rendering it would replace the JPEG the template render already stored.
func IsEditorStub(raw []byte) bool {
	spec, err := poster.ParseSpec(raw)
	if err != nil || len(spec.Size) != 2 || len(spec.Layers) != 2 {
		return false
	}
	bar, text := spec.Layers[0], spec.Layers[1]
	if bar.Type != "bar" || text.Type != "text" || text.Anchor != "center" || text.Size != 96 {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(bar.Color), "#111111") || len(bar.Box) != 4 || len(text.XY) != 2 {
		return false
	}
	w, h := float64(spec.Size[0]), float64(spec.Size[1])
	return bar.Box[0] == 0 && bar.Box[1] == 0 && bar.Box[2] == w && bar.Box[3] == h && text.XY[0] == w/2 && text.XY[1] == h/2
}

func editorSpec(text string, w, h int) ([]byte, error) {
	spec := poster.Spec{
		Size:    []int{w, h},
		Quality: 90,
		Layers: []poster.Layer{
			{Type: "bar", Box: []float64{0, 0, float64(w), float64(h)}, Color: "#111111"},
			{Type: "text", XY: []float64{float64(w) / 2, float64(h) / 2}, Size: 96, Anchor: "center", Words: editorWords(text)},
		},
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	if _, err = poster.ParseSpec(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func editorWords(text string) []poster.Word {
	text = strings.TrimSpace(text)
	if text == "" {
		text = "thumbnail"
	}
	var words []poster.Word
	for _, field := range strings.Fields(text) {
		runes := []rune(field)
		for len(runes) > 0 && len(words) < 20 {
			n := len(runes)
			if n > 200 {
				n = 200
			}
			words = append(words, posterWord(string(runes[:n])))
			runes = runes[n:]
		}
	}
	if len(words) == 0 {
		return []poster.Word{posterWord("thumbnail")}
	}
	return words
}

func posterWord(text string) poster.Word {
	word := text
	return poster.Word{&word, nil}
}

// SaveTemplateRender stores a rendered template image as a stitch thumbnail draft.
// It does not call Service.Create or Service.Render. selectIt selects the new row
// as the project thumbnail after the asset is attached. A locked project writes nothing.
func (s *Service) SaveTemplateRender(ctx context.Context, actor Actor, project pgtype.UUID, name string, imageBytes []byte, width, height int, note string, selectIt bool) (Thumbnail, error) {
	if len(imageBytes) == 0 {
		return Thumbnail{}, errors.New("image bytes are required")
	}
	if len(imageBytes) > thumbtmpl.MaxUploadBytes {
		return Thumbnail{}, errors.New("image exceeds 2 MiB")
	}
	if width < 1 || height < 1 {
		return Thumbnail{}, errors.New("image size is required")
	}
	if s == nil || s.db == nil || s.db.Pool == nil {
		return Thumbnail{}, ErrNotFound
	}
	if err := validActor(actor); err != nil {
		return Thumbnail{}, err
	}
	owner, err := s.projects.ResolveOwner(ctx, actor.UserID, project)
	if err != nil {
		return Thumbnail{}, ErrNotFound
	}
	locked, err := s.db.Queries(ctx).ThumbnailProjectLocked(ctx, project)
	if err = ProjectLockError(locked, err); err != nil {
		return Thumbnail{}, err
	}
	label := strings.TrimSpace(note)
	if label == "" {
		label = strings.TrimSpace(name)
	}
	preset, raw, err := TemplateEditorDocument(label, width, height)
	if err != nil {
		return Thumbnail{}, err
	}
	fileW, fileH := width, height
	if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(imageBytes)); decErr == nil && cfg.Width > 0 && cfg.Height > 0 {
		fileW, fileH = cfg.Width, cfg.Height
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
	created, err := q.CreateStitchThumbnail(ctx, &db.CreateStitchThumbnailParams{
		ProjectID:  project,
		Name:       strings.TrimSpace(name),
		SizePreset: preset,
		Spec:       raw,
		AuthorKind: actor.Kind,
		AuthorID:   actor.id(),
		AuthorName: actor.Name,
	})
	if err != nil {
		return Thumbnail{}, err
	}
	rev := created.Rev
	if rev == 0 {
		rev = 1
	}
	if err = q.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{
		ThumbnailID: created.ID,
		Rev:         rev,
		AuthorKind:  actor.Kind,
		AuthorID:    actor.id(),
		AuthorName:  actor.Name,
		Action:      "create",
		Summary:     templateRenderSummary,
		SpecBefore:  []byte(`{}`),
		SpecAfter:   raw,
	}); err != nil {
		return Thumbnail{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Thumbnail{}, err
	}
	if s.assets == nil {
		return Thumbnail{}, errors.New("thumbnail asset storage is required")
	}
	asset, err := s.assets.AddThumbnailAsset(ctx, owner, project, imageBytes)
	if err != nil {
		return Thumbnail{}, err
	}
	rtx, err := s.db.Begin(ctx)
	if err != nil {
		return Thumbnail{}, err
	}
	defer rtx.Rollback(ctx)
	if err = markThumbBot(ctx, rtx, actor.Kind); err != nil {
		return Thumbnail{}, err
	}
	rq := s.db.Queries(ctx).WithTx(rtx)
	row, err := rq.GetStitchThumbnailForUpdate(ctx, created.ID)
	if err != nil {
		return Thumbnail{}, ErrNotFound
	}
	width32, height32, n := int32(fileW), int32(fileH), int32(len(imageBytes))
	updated, err := rq.MarkThumbnailRendered(ctx, &db.MarkThumbnailRenderedParams{
		AssetID:    asset,
		Width:      &width32,
		Height:     &height32,
		Bytes:      &n,
		AuthorKind: actor.Kind,
		ID:         created.ID,
		Rev:        row.Rev,
	})
	if err != nil {
		return Thumbnail{}, err
	}
	if updated != 1 {
		return Thumbnail{}, ErrConflict
	}
	if err = rq.RecordThumbnailRender(ctx, &db.RecordThumbnailRenderParams{
		ThumbnailID: created.ID,
		Rev:         row.Rev,
		AssetID:     asset,
		Quality:     90,
		Width:       width32,
		Height:      height32,
		Bytes:       n,
	}); err != nil {
		return Thumbnail{}, err
	}
	if err = rq.AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{
		ThumbnailID: created.ID,
		Rev:         row.Rev,
		AuthorKind:  actor.Kind,
		AuthorID:    actor.id(),
		AuthorName:  actor.Name,
		Action:      "render",
		Summary:     templateRenderSummary,
		SpecBefore:  raw,
		SpecAfter:   raw,
	}); err != nil {
		return Thumbnail{}, err
	}
	if err = rtx.Commit(ctx); err != nil {
		return Thumbnail{}, err
	}
	if selectIt {
		if _, err = s.SetProjectThumbnail(ctx, actor, project, created.ID); err != nil {
			return Thumbnail{}, err
		}
	}
	return s.loadAuthorized(ctx, actor, created.ID)
}

// TemplateVideoContext is the channel and show creator of one archive video.
type TemplateVideoContext struct {
	Channel pgtype.UUID
	Creator pgtype.UUID
}

// TemplateVideoContextFor reads channel_row_id and show_creator_id for videoID.
// A missing video is an error. Callers skip channel rotation when Channel is invalid.
func TemplateVideoContextFor(ctx context.Context, database *db.DatabaseConnection, videoID string) (TemplateVideoContext, error) {
	if database == nil || database.Pool == nil {
		return TemplateVideoContext{}, errors.New("source video is unavailable")
	}
	var id pgtype.UUID
	if err := id.Scan(videoID); err != nil {
		return TemplateVideoContext{}, errors.New("invalid source video id")
	}
	tenant, err := templateFrameTenant(ctx)
	if err != nil {
		return TemplateVideoContext{}, err
	}
	v, err := database.Queries(ctx).GetTenantVideoByID(ctx, &db.GetTenantVideoByIDParams{ID: id, TenantID: tenant})
	if err != nil || v == nil {
		return TemplateVideoContext{}, errors.New("source video is unavailable")
	}
	return TemplateVideoContext{Channel: v.ChannelRowID, Creator: v.ShowCreatorID}, nil
}

// LoadTemplateFrame decodes one archive frame for a template subject slot.
// It reuses resolveVideoFrameAsset and frames.Default.GetVideoFrames.
func LoadTemplateFrame(ctx context.Context, database *db.DatabaseConnection, videoID string, at float64) (image.Image, error) {
	if database == nil || database.Pool == nil {
		return nil, errors.New("source video is unavailable")
	}
	asset, err := resolveVideoFrameAsset(ctx, database, videoID)
	if err != nil {
		return nil, err
	}
	fs, err := frames.Default.GetVideoFrames(ctx, asset, []float64{at}, "detail", 1920)
	if err != nil {
		return nil, err
	}
	if len(fs) == 0 || fs[0].Error != "" || len(fs[0].JPEG) == 0 {
		if len(fs) > 0 && fs[0].Error != "" {
			return nil, errors.New(fs[0].Error)
		}
		return nil, errors.New("source frame is unavailable")
	}
	img, err := jpeg.Decode(bytes.NewReader(fs[0].JPEG))
	if err != nil {
		return nil, err
	}
	return img, nil
}

func templateFrameTenant(ctx context.Context) (pgtype.UUID, error) {
	tenant := db.OSSTenant()
	if raw, scoped := plugin.TenantScope(ctx); scoped {
		tenant = db.ParseTenant(raw)
		if !tenant.Valid {
			return pgtype.UUID{}, errors.New("valid workspace scope is required")
		}
	}
	return tenant, nil
}
