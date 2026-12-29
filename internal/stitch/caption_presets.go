package stitch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type captionPresetQueryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// ValidateCaptionPresetShow rejects archived creators, upload identities,
// personal creators, and creators that are not established show records.
func ValidateCaptionPresetShow(ctx context.Context, q captionPresetQueryer, id pgtype.UUID) (bool, error) {
	var valid bool
	err := func() error {
		v, err := sqlcQueries(q).CaptionPresetsValidateCaptionPresetShowArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&valid, v); err != nil {
			return err
		}
		return nil
	}()
	return valid, err
}

// ResolveCaptionPreset looks up a caller-owned preset, preferring an exact show
// match and then a global preset. A scoped name shared by multiple shows must
// be disambiguated with showCreatorID.
func ResolveCaptionPreset(ctx context.Context, q captionPresetQueryer, owner pgtype.UUID, name, showCreatorID string) (CaptionStyle, error) {
	rows, err := sqlcQueries(q).CaptionPresetsResolveCaptionPresetArgs(ctx, owner)
	if err != nil {
		return CaptionStyle{}, err
	}
	want := CaptionPresetKey(name)
	var global, onlyScoped, exact *CaptionStyle
	var scopedCount int
	var requested string
	if strings.TrimSpace(showCreatorID) != "" {
		id, e := uuid.Parse(strings.TrimSpace(showCreatorID))
		if e != nil {
			return CaptionStyle{}, fmt.Errorf("invalid show_creator_id")
		}
		requested = id.String()
	}
	for _, sqlcRow := range rows {
		var got string
		var scope *string
		var raw []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&got, sqlcRow.Name); err != nil {
				return err
			}
			if err := sqlcAssign(&scope, sqlcRow.ShowCreatorID); err != nil {
				return err
			}
			if err := sqlcAssign(&raw, sqlcRow.Style); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return CaptionStyle{}, err
		}
		if CaptionPresetKey(got) != want {
			continue
		}
		var style CaptionStyle
		if err := json.Unmarshal(raw, &style); err != nil {
			return CaptionStyle{}, err
		}
		if scope == nil {
			global = &style
			continue
		}
		scopedCount++
		onlyScoped = &style
		if requested != "" && strings.EqualFold(*scope, requested) {
			exact = &style
		}
	}
	if err != nil {
		return CaptionStyle{}, err
	}
	if requested != "" {
		if exact != nil {
			return *exact, nil
		}
		if global != nil {
			return *global, nil
		}
		return CaptionStyle{}, fmt.Errorf("caption preset %q not found for show", name)
	}
	if global != nil {
		return *global, nil
	}
	if scopedCount == 1 {
		return *onlyScoped, nil
	}
	if scopedCount > 1 {
		return CaptionStyle{}, fmt.Errorf("caption preset %q matches multiple shows; provide show_creator_id", name)
	}
	return CaptionStyle{}, fmt.Errorf("caption preset %q not found", name)
}

// CaptionPresetKey matches names case-insensitively and treats hyphens and
// whitespace as equivalent separators.
func CaptionPresetKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimSpace(s), "-", " ")), " "))
}
