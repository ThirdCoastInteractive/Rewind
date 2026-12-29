// Package thumbseed upserts bundled thumbnail templates and show themes.
package thumbseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

// Store upserts thumbnail templates and show themes. *db.Queries implements it.
type Store interface {
	UpsertThumbnailTemplate(ctx context.Context, arg *db.UpsertThumbnailTemplateParams) (*db.ThumbnailTemplate, error)
	SeedShowTheme(ctx context.Context, arg *db.SeedShowThemeParams) (*db.ShowTheme, error)
}

var _ Store = (*db.Queries)(nil)

// TemplateParams marshals t for UpsertThumbnailTemplate.
// PreviewPath is empty. A spec that fails thumbtmpl.ParseTemplate is rejected.
func TemplateParams(t thumbtmpl.Template) (db.UpsertThumbnailTemplateParams, error) {
	raw, err := json.Marshal(t)
	if err != nil {
		return db.UpsertThumbnailTemplateParams{}, err
	}
	if _, err := thumbtmpl.ParseTemplate(raw); err != nil {
		return db.UpsertThumbnailTemplateParams{}, err
	}
	return db.UpsertThumbnailTemplateParams{
		Key:         t.Key,
		Name:        t.Name,
		Description: t.Description,
		Tags:        t.Tags,
		Spec:        raw,
		PreviewPath: "",
	}, nil
}

// ThemeParams marshals t for SeedShowTheme.
// An empty show creator or channel id is a null UUID. Any other invalid id is an error.
func ThemeParams(t thumbtmpl.Theme) (db.SeedShowThemeParams, error) {
	raw, err := json.Marshal(t)
	if err != nil {
		return db.SeedShowThemeParams{}, err
	}
	if _, err := thumbtmpl.ParseTheme(raw); err != nil {
		return db.SeedShowThemeParams{}, err
	}
	creator, err := nullableUUID(t.ShowCreatorID)
	if err != nil {
		return db.SeedShowThemeParams{}, fmt.Errorf("show_creator_id: %w", err)
	}
	channel, err := nullableUUID(t.ChannelID)
	if err != nil {
		return db.SeedShowThemeParams{}, fmt.Errorf("channel_id: %w", err)
	}
	return db.SeedShowThemeParams{
		Key:           t.Key,
		Name:          t.Name,
		ShowCreatorID: creator,
		ChannelID:     channel,
		Body:          raw,
	}, nil
}

// Apply upserts every theme, then every template, and stops on the first error.
// A nil store is an error. Apply does not delete rows.
func Apply(ctx context.Context, q Store, templates []thumbtmpl.Template, themes []thumbtmpl.Theme) error {
	if q == nil {
		return errors.New("nil store")
	}
	for _, theme := range themes {
		params, err := ThemeParams(theme)
		if err != nil {
			return fmt.Errorf("theme %s: %w", theme.Key, err)
		}
		if _, err := q.SeedShowTheme(ctx, &params); err != nil {
			return fmt.Errorf("upsert theme %s: %w", theme.Key, err)
		}
	}
	for _, tmpl := range templates {
		params, err := TemplateParams(tmpl)
		if err != nil {
			return fmt.Errorf("template %s: %w", tmpl.Key, err)
		}
		if _, err := q.UpsertThumbnailTemplate(ctx, &params); err != nil {
			return fmt.Errorf("upsert template %s: %w", tmpl.Key, err)
		}
	}
	return nil
}

func nullableUUID(raw string) (pgtype.UUID, error) {
	if raw == "" {
		return pgtype.UUID{}, nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("invalid uuid %q", raw)
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}
