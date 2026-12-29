//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/people"
)

func TestAnalysisPersonColorPaletteAssignsDistinctNamedSwatches(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	read := func(id uuid.UUID) string {
		t.Helper()
		color, err := people.ReadPersonColor(ctx, pool, id.String())
		if err != nil {
			t.Fatal(err)
		}
		return color
	}
	first, second, unnamed := uuid.New(), uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO people(id,name) VALUES ($1,'One'),($2,'Two'),($3,'')`, first, second, unnamed); err != nil {
		t.Fatal(err)
	}
	colors := map[string]bool{}
	for _, id := range []uuid.UUID{first, second} {
		color := read(id)
		if !people.ValidPersonColor(color) || colors[color] {
			t.Fatalf("invalid or duplicate automatic swatch %q", color)
		}
		colors[color] = true
	}
	if color := read(unnamed); color != "" {
		t.Fatalf("anonymous face cluster was assigned %q", color)
	}
	if _, err := pool.Exec(ctx, `UPDATE people SET name='Named' WHERE id=$1`, unnamed); err != nil {
		t.Fatal(err)
	}
	if color := read(unnamed); !people.ValidPersonColor(color) || colors[color] {
		t.Fatalf("invalid or duplicate swatch for the named face cluster %q", color)
	}
	swatches, err := people.AvailableSwatches(ctx, pool)
	if err != nil || len(swatches) != 12 {
		t.Fatalf("swatches = %v, error %v", swatches, err)
	}
	for _, swatch := range swatches {
		if swatch.Family == "" || !people.ValidPersonColor(swatch.Color) || colors[swatch.Color] {
			t.Fatalf("unexpected picker swatch %+v", swatch)
		}
	}
	if err := people.SavePersonColor(ctx, pool, first.String(), "#101010"); err != nil {
		t.Fatal(err)
	}
	if color := read(first); color != "#101010" {
		t.Fatalf("custom color = %q", color)
	}
}
