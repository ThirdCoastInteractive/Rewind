package people

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrColorTaken is returned when another person already owns the swatch.
var ErrColorTaken = errors.New("person color is already taken")

// ColorSwatch is a named, available color offered in the person picker.
type ColorSwatch struct {
	Family string
	Color  string
}

// ValidPersonColor reports whether s is a lowercase #rrggbb swatch.
func ValidPersonColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// AvailableSwatches returns one unclaimed palette color per hue family.
func AvailableSwatches(ctx context.Context, pool *pgxpool.Pool) ([]ColorSwatch, error) {
	if pool == nil {
		return nil, ErrDatabaseUnavailable
	}
	rows, err := sqlcQueries(pool).ListAvailablePersonSwatches(ctx)
	if err != nil {
		return nil, err
	}
	swatches := make([]ColorSwatch, 0, len(rows))
	for _, row := range rows {
		swatches = append(swatches, ColorSwatch{Family: row.Family, Color: row.Color})
	}
	return swatches, nil
}

// ReadPersonColor returns the saved hex swatch for a visible person.
func ReadPersonColor(ctx context.Context, pool *pgxpool.Pool, personID string) (string, error) {
	if pool == nil {
		return "", ErrDatabaseUnavailable
	}
	id, err := uuid.Parse(personID)
	if err != nil {
		return "", fmt.Errorf("parse person id: %w", err)
	}
	return sqlcQueries(pool).ReadPersonSwatch(ctx, pgtype.UUID{Bytes: id, Valid: true})
}

// SavePersonColor sets one person's swatch.
// An empty color is a no-op. An invalid color is an error.
// ErrColorTaken is returned when another person already owns the swatch.
func SavePersonColor(ctx context.Context, pool *pgxpool.Pool, personID, color string) error {
	if color == "" {
		return nil
	}
	if !ValidPersonColor(color) {
		return fmt.Errorf("invalid person color %q", color)
	}
	if pool == nil {
		return ErrDatabaseUnavailable
	}
	id, err := uuid.Parse(personID)
	if err != nil {
		return fmt.Errorf("parse person id: %w", err)
	}
	tag, err := sqlcQueries(pool).ColorSavePersonColorArgs(ctx, color, id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrColorTaken
		}
		return err
	}
	if tag == 0 {
		return errors.New("person not found")
	}
	return nil
}
