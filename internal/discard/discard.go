// Package discard stores rejected creative items and guards later edits against them.
package discard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

type AuthorKind string

const (
	Human AuthorKind = "human"
	Bot   AuthorKind = "bot"
)

// Author identifies the person or agent performing a discard action.
type Author struct {
	ID, Name string
	Kind     AuthorKind
}

// Item is the durable record created when a creative item is discarded.
type Item struct {
	Type, ItemIdentity              string
	SourceVideoID                   uuid.UUID
	StartUS, EndUS                  int64
	LayoutIdentity, Reason, OwnerID string
	AuthorID, AuthorName            string
	AuthorKind                      AuthorKind
}

// Record is a discard together with its creation and optional restoration audit.
type Record struct {
	ID uuid.UUID
	Item
	CreatedAt  time.Time
	RestoredAt *time.Time
	RestoredBy *string
}

// Service persists discards and checks proposed edits against active records.
type Service struct{ pool *pgxpool.Pool }

// New returns a discard service backed by the provided pool.
func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// RefusalError explains which active discard blocks a proposed edit.
type RefusalError struct{ Record Record }

func (e *RefusalError) Error() string {
	r := e.Record
	return fmt.Sprintf("discarded %s: %s (by %s, %s, %s)", r.Type, r.Reason, r.AuthorName, r.AuthorKind, r.CreatedAt.Format(time.RFC3339))
}

// LockSource serializes a create or discard operation for one source video within tx.
func (s *Service) LockSource(ctx context.Context, tx pgx.Tx, source uuid.UUID) error {
	return db.New(tx).LockDiscardSource(ctx, source.String())
}

// LockSources locks multiple source videos in UUID order to avoid deadlocks.
func (s *Service) LockSources(ctx context.Context, tx pgx.Tx, sources []uuid.UUID) error {
	ordered := append([]uuid.UUID(nil), sources...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].String() < ordered[j].String() })
	for i, source := range ordered {
		if i > 0 && source == ordered[i-1] {
			continue
		}
		if err := s.LockSource(ctx, tx, source); err != nil {
			return err
		}
	}
	return nil
}

// CheckAllowed rejects a proposed item that overlaps an active discard for its owner.
func (s *Service) CheckAllowed(ctx context.Context, tx pgx.Tx, owner string, source uuid.UUID, itemType string, startUS, endUS int64, layoutID string) error {
	if err := s.LockSource(ctx, tx, source); err != nil {
		return err
	}
	var r Record
	if startUS < 0 || (endUS != startUS && endUS < startUS) {
		return errors.New("discard guard: invalid half-open range")
	}
	_ = itemType
	row, err := db.New(tx).FindActiveDiscard(ctx, &db.FindActiveDiscardParams{OwnerID: owner, SourceVideoID: pgtypeUUID(source), ProposedStartUs: startUS, ProposedEndUs: endUS, LayoutIdentity: layoutID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	r = recordFromFields(row.ID, row.SourceVideoID, row.ItemType, row.ItemIdentity, row.StartUs, row.EndUs, row.LayoutIdentity, row.Reason, row.OwnerID, row.AuthorID, row.AuthorName, row.AuthorKind, row.CreatedAt.Time)
	return &RefusalError{Record: r}
}

// Create records a discard. Call LockSource before this and any accompanying create/check.
func (s *Service) Create(ctx context.Context, tx pgx.Tx, item Item) (uuid.UUID, error) {
	item.Reason = strings.TrimSpace(item.Reason)
	if err := validateItem(item); err != nil {
		return uuid.Nil, err
	}
	if err := s.LockSource(ctx, tx, item.SourceVideoID); err != nil {
		return uuid.Nil, err
	}
	row, err := db.New(tx).InsertDiscard(ctx, &db.InsertDiscardParams{ItemType: item.Type, ItemIdentity: item.ItemIdentity, SourceVideoID: pgtypeUUID(item.SourceVideoID), StartUs: item.StartUS, EndUs: item.EndUS, LayoutIdentity: item.LayoutIdentity, Reason: item.Reason, OwnerID: item.OwnerID, AuthorID: item.AuthorID, AuthorName: item.AuthorName, AuthorKind: string(item.AuthorKind)})
	if err != nil {
		return uuid.Nil, err
	}
	return uuid.UUID(row.ID.Bytes), nil
}

func validateItem(item Item) error {
	if item.SourceVideoID == uuid.Nil {
		return errors.New("discard source video id is required")
	}
	if item.Reason == "" {
		return errors.New("discard reason is required")
	}
	if item.Type != "clip" && item.Type != "segment" && item.Type != "moment" && item.Type != "layout" && item.Type != "project" {
		return fmt.Errorf("unsupported discard item type %q", item.Type)
	}
	if item.OwnerID == "" || item.AuthorID == "" || strings.TrimSpace(item.AuthorName) == "" {
		return errors.New("discard owner and author identity are required")
	}
	if item.AuthorKind != Human && item.AuthorKind != Bot {
		return errors.New("discard author kind must be human or bot")
	}
	if item.StartUS < 0 {
		return errors.New("discard start time must be non-negative")
	}
	if item.Type != "layout" && item.EndUS <= item.StartUS {
		return errors.New("discard range must be a non-empty half-open interval")
	}
	if item.Type == "layout" {
		if item.LayoutIdentity == "" {
			return errors.New("discarded layout identity is required")
		}
		if len(item.LayoutIdentity) != sha256.Size*2 {
			return errors.New("discarded layout identity must be a SHA-256 hex digest")
		}
		if _, err := hex.DecodeString(item.LayoutIdentity); err != nil || strings.ToLower(item.LayoutIdentity) != item.LayoutIdentity {
			return errors.New("discarded layout identity must be lowercase SHA-256 hex")
		}
	}
	return nil
}

// Restore reactivates an item only when a human in the same owner scope requests it.
func (s *Service) Restore(ctx context.Context, tx pgx.Tx, id uuid.UUID, owner string, author Author) error {
	if author.Kind != Human {
		return errors.New("only a human may restore a discard")
	}
	if author.ID == "" {
		return errors.New("restore author identity is required")
	}
	ct, err := db.New(tx).RestoreDiscard(ctx, &db.RestoreDiscardParams{ID: pgtypeUUID(id), OwnerID: owner, RestoredBy: &author.ID})
	if err != nil {
		return err
	}
	if ct == 0 {
		return errors.New("active discard not found for owner")
	}
	return nil
}

// List returns all active and restored discards for a source within an owner scope.
func (s *Service) List(ctx context.Context, owner string, source uuid.UUID) ([]Record, error) {
	rows, err := db.New(s.pool).ListDiscardsForSource(ctx, &db.ListDiscardsForSourceParams{OwnerID: owner, SourceVideoID: pgtypeUUID(source)})
	if err != nil {
		return nil, err
	}
	return recordsFromDB(rows), nil
}

// Get returns a discard audit record when it belongs to the given owner.
func (s *Service) Get(ctx context.Context, owner string, id uuid.UUID) (Record, error) {
	row, err := db.New(s.pool).GetDiscard(ctx, &db.GetDiscardParams{OwnerID: owner, ID: pgtypeUUID(id)})
	if err != nil {
		return Record{}, err
	}
	return recordFromDiscard(row), nil
}

// ListMany returns all discards for a set of source videos in one query.
func (s *Service) ListMany(ctx context.Context, owner string, sources []uuid.UUID) ([]Record, error) {
	ids := make([]pgtype.UUID, len(sources))
	for i, source := range sources {
		ids[i] = pgtypeUUID(source)
	}
	rows, err := db.New(s.pool).ListDiscardsForSources(ctx, &db.ListDiscardsForSourcesParams{OwnerID: owner, SourceVideoIds: ids})
	if err != nil {
		return nil, err
	}
	return recordsFromDB(rows), nil
}

func pgtypeUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte(id), Valid: true} }

func recordFromFields(id, source pgtype.UUID, itemType, itemIdentity string, startUS, endUS int64, layoutID, reason, owner, authorID, authorName, authorKind string, created time.Time) Record {
	return Record{ID: uuid.UUID(id.Bytes), Item: Item{Type: itemType, ItemIdentity: itemIdentity, SourceVideoID: uuid.UUID(source.Bytes), StartUS: startUS, EndUS: endUS, LayoutIdentity: layoutID, Reason: reason, OwnerID: owner, AuthorID: authorID, AuthorName: authorName, AuthorKind: AuthorKind(authorKind)}, CreatedAt: created}
}

func recordsFromDB(rows []*db.Discard) []Record {
	out := make([]Record, 0, len(rows))
	for _, row := range rows {
		out = append(out, recordFromDiscard(row))
	}
	return out
}

func recordFromDiscard(row *db.Discard) Record {
	r := recordFromFields(row.ID, row.SourceVideoID, row.ItemType, row.ItemIdentity, row.StartUs, row.EndUs, row.LayoutIdentity, row.Reason, row.OwnerID, row.AuthorID, row.AuthorName, row.AuthorKind, row.CreatedAt.Time)
	if row.RestoredAt.Valid {
		t := row.RestoredAt.Time
		r.RestoredAt = &t
	}
	r.RestoredBy = row.RestoredBy
	return r
}

// CanonicalLayoutIdentity hashes normalized, typed canonical JSON bytes into a stable layout identity.
// Callers must normalize the layout document and serialize it deterministically before calling.
func CanonicalLayoutIdentity(canonicalJSON []byte) string {
	sum := sha256.Sum256(canonicalJSON)
	return hex.EncodeToString(sum[:])
}
