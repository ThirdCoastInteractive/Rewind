package feedback

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// stitchOverlayResolver finds an overlay in an authoritative project document
// and attributes it to the edit that first added it.
type stitchOverlayResolver struct {
	db *db.DatabaseConnection
}

func newStitchOverlayResolver(database *db.DatabaseConnection) *stitchOverlayResolver {
	return &stitchOverlayResolver{db: database}
}

func (r *stitchOverlayResolver) ResolveOverlayTarget(ctx context.Context, id pgtype.UUID) (pgtype.UUID, string, pgtype.UUID, error) {
	if r == nil || r.db == nil || !id.Valid {
		return pgtype.UUID{}, "", pgtype.UUID{}, errors.New("invalid overlay target")
	}
	target := id.String()
	project, err := r.db.Queries(ctx).ResolveStitchOverlayTarget(ctx, target)
	if err != nil {
		return pgtype.UUID{}, "", pgtype.UUID{}, errors.New("overlay not found")
	}
	kind, actorID := "unknown", pgtype.UUID{}
	if event, queryErr := r.db.Queries(ctx).GetOverlayCreationActor(ctx, &db.GetOverlayCreationActorParams{ProjectID: project.ProjectID, OverlayID: target}); queryErr == nil {
		kind = event.ActorKind
		if parsed, parseErr := uuid.Parse(event.ActorID); parseErr == nil {
			actorID = pgtype.UUID{Bytes: parsed, Valid: true}
		} else {
			kind = "unknown"
		}
	}
	return project.ProjectID, kind, actorID, nil
}
