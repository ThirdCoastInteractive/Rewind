package vision

import (
	"context"
	"fmt"
	"log"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// CorrectFace records an assignment or dismissal so a replacement index can restore it.
func CorrectFace(ctx context.Context, dbc *db.DatabaseConnection, id, person pgtype.UUID, dismiss bool) error {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(74823191)"); err != nil {
		return err
	}
	f, err := q.GetFaceObservation(ctx, id)
	if err != nil {
		return err
	}
	if person.Valid {
		if _, err = q.GetActivePerson(ctx, person); err != nil {
			return err
		}
	}
	if err = q.CorrectFace(ctx, &db.CorrectFaceParams{ID: id, PersonID: person, Dismissed: dismiss}); err != nil {
		return err
	}
	if err = q.SaveFaceCorrection(ctx, &db.SaveFaceCorrectionParams{VideoID: f.VideoID, AssetFingerprint: f.AssetFingerprint, SampleTs: f.SampleTs, Box: f.Box, PersonID: person, Dismissed: dismiss}); err != nil {
		return err
	}
	tenant, err := videoTenant(ctx, dbc, f.VideoID)
	if err != nil {
		return err
	}
	if err = q.RefreshFaceRepresentatives(ctx, &db.RefreshFaceRepresentativesParams{TenantID: tenant, VideoID: f.VideoID}); err != nil {
		return err
	}
	if err = q.NotifyVisualChange(ctx); err != nil {
		return fmt.Errorf("notify face correction: %w", err)
	}
	model := ""
	if err = tx.QueryRow(ctx, "SELECT model_id FROM face_index_sets WHERE id=$1", f.SetID).Scan(&model); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if runtimecfg.Env(ctx, "FACE_AUTO_GROUP_ENABLED") == "true" {
		if _, err = ReconcileAutomaticFaces(ctx, dbc, model, tenant, f.VideoID, true); err != nil {
			log.Printf("automatic face reconciliation after correction failed: %v", err)
		}
	}
	return nil
}

// groupFaceBatch checks observations from the completed index only. Matching
// still uses same-model, same-tenant observations across the archive.
func groupFaceBatch(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, model string, tenant, setID pgtype.UUID) (bool, error) {
	const batchLimit = 8
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(74823191)"); err != nil {
		return false, err
	}
	rows, err := q.ListUngroupedFaces(ctx, &db.ListUngroupedFacesParams{SetID: setID, BatchLimit: batchLimit + 1})
	if err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, nil
	}
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return false, err
	}
	more := len(rows) > batchLimit
	if more {
		rows = rows[:batchLimit]
	}
	// At wider limits the planner can switch from HNSW to sorting the entire
	// archive, even with bitmap scans off. Prefer the ordered index for this
	// batch only. Discouraged sorts inflate plan costs, so avoid a JIT compile
	// on each lookup. All three settings revert when this transaction ends.
	if _, err = tx.Exec(ctx, `SELECT set_config('enable_bitmapscan', 'off', true),
		set_config('enable_sort', 'off', true), set_config('jit', 'off', true)`); err != nil {
		return false, err
	}
	for _, face := range rows {
		if err = q.MarkFaceGroupingChecked(ctx, face.ID); err != nil {
			return false, err
		}
		matches, err := groupedFaceCandidates(ctx, q, model, tenant, face.Embedding)
		if err != nil {
			return false, err
		}
		var person pgtype.UUID
		if len(matches) > 1 && *matches[1].Distance-*matches[0].Distance < .05 {
			continue
		}
		if len(matches) > 0 {
			person = matches[0].PersonID
		} else {
			support, err := unassignedFaceSupport(ctx, q, model, tenant, face.Embedding)
			if err != nil {
				return false, err
			}
			if support < 3 {
				continue
			}
			created, err := q.CreatePerson(ctx, &db.CreatePersonParams{Name: "", RepresentativeID: face.ID})
			if err != nil {
				return false, err
			}
			person = created.ID
		}
		if err = q.AssignAutomaticFace(ctx, &db.AssignAutomaticFaceParams{ID: face.ID, PersonID: person}); err != nil {
			return false, err
		}
	}
	return more, tx.Commit(ctx)
}

// One person can fill a short nearest-neighbor list. Widen only then, so a clear
// match stays on the small limit. 4096 covers the largest stored identity.
func groupedFaceCandidates(ctx context.Context, q *db.Queries, model string, tenant pgtype.UUID, embedding string) ([]*db.FacePersonCandidatesRow, error) {
	const maxLimit int32 = 4096
	limit := int32(128)
	var rows []*db.FacePersonCandidatesRow
	for {
		got, err := q.FacePersonCandidates(ctx, &db.FacePersonCandidatesParams{
			ModelID: model, TenantID: tenant, Embedding: embedding, MatchLimit: limit,
		})
		if err != nil {
			return nil, err
		}
		rows = nil
		saturated := false
		for _, row := range got {
			if row == nil {
				continue
			}
			if row.Saturated != nil && *row.Saturated {
				saturated = true
			}
			if row.PersonID.Valid && row.Distance != nil {
				rows = append(rows, row)
			}
		}
		if !saturated || len(rows) >= 2 || limit >= maxLimit {
			return rows, nil
		}
		next := limit * 4
		if next > maxLimit {
			next = maxLimit
		}
		if next == limit {
			return rows, nil
		}
		limit = next
	}
}

// A full window still inside 0.4 is a lower bound. Widen while that bound is
// below the three-moment bar; a lower count must not create a person.
func unassignedFaceSupport(ctx context.Context, q *db.Queries, model string, tenant pgtype.UUID, embedding string) (int32, error) {
	const maxLimit int32 = 2560
	limit := int32(160)
	for {
		row, err := q.FaceSupportCount(ctx, &db.FaceSupportCountParams{
			MatchLimit: limit, ModelID: model, TenantID: tenant, Embedding: embedding,
		})
		if err != nil {
			return 0, err
		}
		if row == nil {
			return 0, nil
		}
		saturated := row.Saturated != nil && *row.Saturated
		if row.Support >= 3 || !saturated || limit >= maxLimit {
			return row.Support, nil
		}
		next := limit * 4
		if next > maxLimit {
			next = maxLimit
		}
		if next == limit {
			return row.Support, nil
		}
		limit = next
	}
}
