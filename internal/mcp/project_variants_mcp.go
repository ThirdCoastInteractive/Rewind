package mcp

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// AttachProjectVariants adds variants to a stitch project payload.
// A is overlaid from the live title and thumbnail when that side of A is empty.
func AttachProjectVariants(ctx context.Context, dbc *db.DatabaseConnection, projectID pgtype.UUID, payload map[string]any) {
	if payload == nil {
		return
	}
	raw := []byte(`{}`)
	liveTitle := payloadString(payload, "title")
	if liveTitle == "" {
		if doc, ok := payload["document"].(map[string]any); ok {
			liveTitle = payloadString(doc, "title")
		}
	}
	liveThumb := ""
	if dbc != nil && dbc.Pool != nil && projectID.Valid {
		var title string
		var thumb pgtype.UUID
		var doc []byte
		err := func() error {
			v, err := sqlcQueries(dbc).ProjectVariantsMcpAttachProjectVariantsArgs(ctx, projectID)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&doc, v.Variants); err != nil {
				return err
			}
			if err = sqlcAssign(&title, v.Title); err != nil {
				return err
			}
			if err = sqlcAssign(&thumb, v.ThumbnailID); err != nil {
				return err
			}
			return nil
		}()
		if err == nil {
			if len(doc) > 0 {
				raw = doc
			}
			if strings.TrimSpace(title) != "" {
				liveTitle = title
			}
			liveThumb = projectThumbnailAssetID(ctx, dbc, thumb)
		}
	}
	parsed, err := stitch.ParseProjectVariants(raw)
	if err != nil {
		parsed = stitch.ProjectVariants{}
	}
	payload["variants"] = stitch.OverlayVariantA(parsed, liveTitle, liveThumb)
}

func payloadString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// projectThumbnailAssetID is the rendered asset for a stitch thumbnail row.
// The live column stores the thumbnail row id; the variant field stores the asset.
func projectThumbnailAssetID(ctx context.Context, dbc *db.DatabaseConnection, thumbnail pgtype.UUID) string {
	if dbc == nil || dbc.Pool == nil || !thumbnail.Valid {
		return ""
	}
	row, err := dbc.Queries(ctx).GetStitchThumbnail(ctx, thumbnail)
	if err != nil {
		return uuidString(thumbnail)
	}
	if row.AssetID.Valid {
		return uuidString(row.AssetID)
	}
	return uuidString(row.ID)
}
