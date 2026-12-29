//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestThumbnailSeedAllowsMissingArchiveBindings(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	creator := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	channel := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	params := db.SeedShowThemeParams{
		Key: "comedy", Name: "Comedy", ShowCreatorID: creator, ChannelID: channel,
		Body: []byte(`{"key":"comedy","name":"Comedy","accent":"#FFD400","fill":"#FFFFFF","outline":"#111111","fonts":["Anton"],"show_creator_id":"` + creator.String() + `","channel_id":"` + channel.String() + `"}`),
	}
	q := dbc.Queries(ctx)
	check := func(wantCreator pgtype.UUID, wantCreatorID string) {
		t.Helper()
		row, err := q.SeedShowTheme(ctx, &params)
		if err != nil {
			t.Fatal(err)
		}
		body, err := thumbtmpl.ParseTheme(row.Body)
		if err != nil {
			t.Fatal(err)
		}
		if row.ShowCreatorID != wantCreator || row.ChannelID.Valid || body.ShowCreatorID != wantCreatorID || body.ChannelID != "" {
			t.Fatalf("unexpected theme bindings: row=%+v, body=%+v", row, body)
		}
	}
	check(pgtype.UUID{}, "")
	if _, err := dbc.Exec(ctx, "INSERT INTO creators(id, name) VALUES($1, 'Seed fixture')", creator); err != nil {
		t.Fatal(err)
	}
	check(creator, creator.String())
}
