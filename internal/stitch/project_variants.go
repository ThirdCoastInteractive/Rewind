package stitch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	// VariantA is the live project title and thumbnail.
	VariantA = "A"
	VariantB = "B"
	VariantC = "C"
)

// VariantFields is one alternate title and thumbnail.
// Empty strings are stored so a partial write cannot drop a key.
type VariantFields struct {
	Title            string `json:"title"`
	ThumbnailAssetID string `json:"thumbnail_asset_id"`
}

// ProjectVariants is the stitch_projects.variants document.
// Shape: {"A":{"title":"","thumbnail_asset_id":""},"B":{...},"C":{...}}
type ProjectVariants struct {
	A VariantFields `json:"A"`
	B VariantFields `json:"B"`
	C VariantFields `json:"C"`
}

// NormalizeVariant accepts A, B, or C. An empty value is A.
func NormalizeVariant(variant string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(variant)) {
	case "", VariantA:
		return VariantA, nil
	case VariantB:
		return VariantB, nil
	case VariantC:
		return VariantC, nil
	default:
		return "", errors.New("variant must be A, B, or C")
	}
}

// ParseProjectVariants reads a variants document. Empty, null, and {} are valid.
func ParseProjectVariants(doc []byte) (ProjectVariants, error) {
	trimmed := strings.TrimSpace(string(doc))
	if trimmed == "" || trimmed == "null" {
		return ProjectVariants{}, nil
	}
	var parsed ProjectVariants
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return ProjectVariants{}, err
	}
	return parsed, nil
}

// ApplyProjectVariant merges one slot into the document.
// A nil title keeps the slot title. A nil thumbnail keeps thumbnail_asset_id.
// Other slots are copied through unchanged. variant "" edits A.
func ApplyProjectVariant(doc []byte, variant string, title, thumbnail *string) ([]byte, ProjectVariants, error) {
	name, err := NormalizeVariant(variant)
	if err != nil {
		return nil, ProjectVariants{}, err
	}
	parsed, err := ParseProjectVariants(doc)
	if err != nil {
		return nil, ProjectVariants{}, err
	}
	slot := parsed.slot(name)
	if title != nil {
		slot.Title = *title
	}
	if thumbnail != nil {
		slot.ThumbnailAssetID = *thumbnail
	}
	parsed.set(name, slot)
	out, err := json.Marshal(parsed)
	if err != nil {
		return nil, ProjectVariants{}, err
	}
	return out, parsed, nil
}

// VariantThumbnailAsset parses one slot's thumbnail_asset_id.
// An empty or non-UUID value returns false.
func VariantThumbnailAsset(doc []byte, variant string) (pgtype.UUID, bool) {
	name, err := NormalizeVariant(variant)
	if err != nil {
		return pgtype.UUID{}, false
	}
	parsed, err := ParseProjectVariants(doc)
	if err != nil {
		return pgtype.UUID{}, false
	}
	raw := strings.TrimSpace(parsed.slot(name).ThumbnailAssetID)
	if raw == "" {
		return pgtype.UUID{}, false
	}
	var id pgtype.UUID
	if err = id.Scan(raw); err != nil || !id.Valid {
		return pgtype.UUID{}, false
	}
	return id, true
}

// CoverPin is variant A's asset when that asset belongs to the project's selected thumbnail.
// A pin for a different document is ignored so an undo can fall back to the live asset.
func (s *Store) CoverPin(ctx context.Context, project pgtype.UUID) (pgtype.UUID, bool) {
	if s == nil || s.db == nil || !project.Valid {
		return pgtype.UUID{}, false
	}
	row, err := sqlcQueries(s.db).ProjectVariantsMcpAttachProjectVariants(ctx, project)
	if err != nil || row == nil || !row.ThumbnailID.Valid {
		return pgtype.UUID{}, false
	}
	return coverPinForThumbnail(ctx, s.db, row.Variants, row.ThumbnailID)
}

// CoverPinForThumbnail is variant A's asset when thumbnail is the selected document
// and the asset is one of that document's renders.
func (s *Store) CoverPinForThumbnail(ctx context.Context, project, thumbnail pgtype.UUID) (pgtype.UUID, bool) {
	if s == nil || s.db == nil || !project.Valid || !thumbnail.Valid {
		return pgtype.UUID{}, false
	}
	row, err := sqlcQueries(s.db).ProjectVariantsMcpAttachProjectVariants(ctx, project)
	if err != nil || row == nil || row.ThumbnailID != thumbnail {
		return pgtype.UUID{}, false
	}
	return coverPinForThumbnail(ctx, s.db, row.Variants, thumbnail)
}

func coverPinForThumbnail(ctx context.Context, q any, doc []byte, thumbnail pgtype.UUID) (pgtype.UUID, bool) {
	pin, ok := VariantThumbnailAsset(doc, VariantA)
	if !ok {
		return pgtype.UUID{}, false
	}
	owns, err := sqlcQueries(q).ThumbnailRenderOwnsAsset(ctx, &db.ThumbnailRenderOwnsAssetParams{
		ThumbnailID: thumbnail,
		AssetID:     pin,
	})
	if err != nil || owns == nil || !*owns {
		return pgtype.UUID{}, false
	}
	return pin, true
}

// OverlayVariantA fills empty A fields from the live title and thumbnail.
// B and C are not changed. A non-empty A field is left as stored.
func OverlayVariantA(v ProjectVariants, liveTitle, liveThumbnail string) ProjectVariants {
	if strings.TrimSpace(v.A.Title) == "" {
		v.A.Title = liveTitle
	}
	if strings.TrimSpace(v.A.ThumbnailAssetID) == "" {
		v.A.ThumbnailAssetID = liveThumbnail
	}
	return v
}

func (p ProjectVariants) slot(name string) VariantFields {
	switch name {
	case VariantB:
		return p.B
	case VariantC:
		return p.C
	default:
		return p.A
	}
}

func (p *ProjectVariants) set(name string, slot VariantFields) {
	switch name {
	case VariantB:
		p.B = slot
	case VariantC:
		p.C = slot
	default:
		p.A = slot
	}
}

// SaveProjectVariant merges one slot into stitch_projects.variants.
// It does not write the live title or thumbnail_id columns. Callers that edit
// A update those columns themselves, then call this with the same values.
func (s *Store) SaveProjectVariant(ctx context.Context, viewer, project pgtype.UUID, variant string, title, thumbnail *string) (ProjectVariants, error) {
	if _, err := NormalizeVariant(variant); err != nil {
		return ProjectVariants{}, err
	}
	if s == nil || s.db == nil {
		return ProjectVariants{}, ErrNotFound
	}
	owner, err := s.ResolveOwner(ctx, viewer, project)
	if err != nil {
		return ProjectVariants{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ProjectVariants{}, err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	err = func() error {
		v, err := sqlcQueries(tx).ProjectVariantsSaveProjectVariantArgs(ctx, project, owner)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ProjectVariants{}, ErrNotFound
		}
		return ProjectVariants{}, err
	}
	merged, parsed, err := ApplyProjectVariant(raw, variant, title, thumbnail)
	if err != nil {
		return ProjectVariants{}, err
	}
	if err = sqlcQueries(tx).ProjectVariantsSaveProjectVariant2Args(ctx, project, owner, string(merged)); err != nil {
		return ProjectVariants{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProjectVariants{}, err
	}
	return parsed, nil
}
