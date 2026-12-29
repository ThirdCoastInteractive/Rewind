package vision

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// NameUnassignedFace atomically creates or assigns a name to a current ungrouped face.
// Existing identities require a caller-authorized person ID; name collisions never merge implicitly.
func NameUnassignedFace(ctx context.Context, dbc *db.DatabaseConnection, id, person pgtype.UUID, name string) (pgtype.UUID, error) {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return person, err
	}
	defer tx.Rollback(ctx)
	if _, err = sqlcQueries(tx).FaceNameNameUnassignedFace(ctx); err != nil {
		return person, err
	}
	var current pgtype.UUID
	err = func() error {
		v, err := sqlcQueries(tx).FaceNameNameUnassignedFace2Args(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&current, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return person, err
	}
	f, err := q.GetFaceObservation(ctx, id)
	if err != nil {
		return person, err
	}
	if !person.Valid {
		// Serialize name creation from playback, then recheck after acquiring the lock.
		if _, err = sqlcQueries(tx).FaceNameNameUnassignedFace3Args(ctx, name); err != nil {
			return person, err
		}
		var exists bool
		err = func() error {
			v, err := sqlcQueries(tx).FaceNameNameUnassignedFace4Args(ctx, name)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&exists, v); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			return person, err
		}
		if exists {
			return person, fmt.Errorf("name already exists")
		}
		created, e := q.CreatePerson(ctx, &db.CreatePersonParams{Name: name, RepresentativeID: id})
		if e != nil {
			return person, e
		}
		person = created.ID
	} else if _, err = q.GetActivePerson(ctx, person); err != nil {
		return person, err
	}
	if err = q.CorrectFace(ctx, &db.CorrectFaceParams{ID: id, PersonID: person}); err != nil {
		return person, err
	}
	if err = q.SaveFaceCorrection(ctx, &db.SaveFaceCorrectionParams{VideoID: f.VideoID, AssetFingerprint: f.AssetFingerprint, SampleTs: f.SampleTs, Box: f.Box, PersonID: person}); err != nil {
		return person, err
	}
	tenant, err := videoTenant(ctx, dbc, f.VideoID)
	if err != nil {
		return person, err
	}
	if err = q.RefreshFaceRepresentatives(ctx, &db.RefreshFaceRepresentativesParams{TenantID: tenant, VideoID: f.VideoID}); err != nil {
		return person, err
	}
	if err = q.NotifyVisualChange(ctx); err != nil {
		return person, err
	}
	return person, tx.Commit(ctx)
}
