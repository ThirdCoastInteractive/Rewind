package vision

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ReconcileUnnamedFaces consolidates up to eight strongly matching automatic
// groups. Each pair is recomputed after the preceding merge, preventing stale
// proposals from joining a chain of individually similar but incompatible groups.
func ReconcileUnnamedFaces(ctx context.Context, dbc *db.DatabaseConnection, model string, tenant, video pgtype.UUID, apply bool) (int, error) {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SET LOCAL statement_timeout='8s'; SELECT pg_advisory_xact_lock(74823191)`); err != nil {
		return 0, err
	}
	// Serialize with human naming/merging as well as other grouping workers.
	if _, err = sqlcQueries(tx).UnnamedFacesReconcileUnnamedFacesArgs(ctx, video, model, tenant); err == pgx.ErrNoRows {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	merged := 0
	for merged < 8 {
		var source, target pgtype.UUID
		err = func() error {
			v, err := sqlcQueries(tx).UnnamedFacePairArgs(ctx, tenant, model, video)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&source, v.Source); err != nil {
				return err
			}
			if err = sqlcAssign(&target, v.Target); err != nil {
				return err
			}
			return nil
		}()
		if err == pgx.ErrNoRows {
			break
		}
		if err != nil {
			return 0, err
		}
		if !apply {
			return 1, nil
		}
		// The query protects both complete identities from manual corrections,
		// foreign embedding spaces, foreign tenants and non-face evidence.
		if err = sqlcQueries(tx).UnnamedFacesReconcileUnnamedFaces2Args(ctx, source, target, model, tenant); err != nil {
			return 0, err
		}
		// Keep the old ID as a redirect; do not manufacture manual corrections.
		if err = q.MarkPersonMerged(ctx, &db.MarkPersonMergedParams{SourceID: source, TargetID: target}); err != nil {
			return 0, err
		}
		merged++
	}
	if merged > 0 {
		if err = q.RefreshFaceRepresentatives(ctx, &db.RefreshFaceRepresentativesParams{TenantID: tenant, VideoID: video}); err != nil {
			return 0, err
		}
		if err = q.NotifyVisualChange(ctx); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return merged, nil
}
