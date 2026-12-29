package clip_api

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func queueMulticamJob(ctx context.Context, dbc *db.DatabaseConnection, params *db.CreateStitchJobParams, opt censor.Options) (pgtype.UUID, error) {
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return pgtype.UUID{}, err
	}
	defer tx.Rollback(ctx)
	id, err := insertMulticamJob(ctx, tx, params, opt)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return pgtype.UUID{}, fmt.Errorf("commit multicam export: %w", err)
	}
	return id, nil
}

func insertMulticamJob(ctx context.Context, tx pgx.Tx, params *db.CreateStitchJobParams, opt censor.Options) (pgtype.UUID, error) {
	id, err := db.New(tx).CreateStitchJob(ctx, params)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if opt.Enabled {
		body, err := json.Marshal(stitch.RenderOptions{Censor: &opt})
		if err != nil {
			return pgtype.UUID{}, err
		}
		if err := sqlcQueries(tx).MulticamQueueInsertMulticamJobArgs(ctx, id, body); err != nil {
			return pgtype.UUID{}, fmt.Errorf("store multicam censor options: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, "SELECT pg_notify('stitch_jobs', $1)", id.String()); err != nil {
		return pgtype.UUID{}, err
	}
	return id, nil
}
