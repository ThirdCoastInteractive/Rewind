package stitch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/pkg/censor"
)

// TeaserCreateInput describes the immutable inputs used to create a teaser.
// The operation key is scoped to the owner and makes retries safe.
type TeaserCreateInput struct {
	ClaimIDs     map[string]string
	TokenID      pgtype.UUID
	Owner        pgtype.UUID
	OperationKey string
	Title        string
	Width        int
	Height       int
	Segments     []Segment
	Actor        Actor
}

// TeaserCreateResult is the canonical project snapshot returned by creation.
type TeaserCreateResult struct {
	Snapshot     Snapshot `json:"snapshot"`
	OperationKey string   `json:"operation_key"`
	Created      bool     `json:"created"`
}

// CreateTeaser atomically creates a canonical Stitch project and its initial
// immutable edit. Repeating the same owner and operation key returns the same
// project when the request is unchanged, while a changed request is rejected.
func (s *Store) CreateTeaser(ctx context.Context, in TeaserCreateInput) (TeaserCreateResult, error) {
	key := strings.TrimSpace(in.OperationKey)
	if !in.Owner.Valid {
		return TeaserCreateResult{}, errors.New("owner is required")
	}
	if len(key) < 1 || len(key) > 200 {
		return TeaserCreateResult{}, errors.New("operation_key must be 1-200 characters")
	}
	if in.Width == 0 {
		in.Width = 1080
	}
	if in.Height == 0 {
		in.Height = 1920
	}
	if in.Width <= 0 || in.Height <= 0 || in.Width > 16384 || in.Height > 16384 || in.Width%2 != 0 || in.Height%2 != 0 {
		return TeaserCreateResult{}, errors.New("width and height must be positive even values no larger than 16384")
	}
	if len(in.Segments) == 0 || len(in.Segments) > 100 {
		return TeaserCreateResult{}, errors.New("segments must contain 1-100 items")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Untitled teaser"
	}
	for i := range in.Segments {
		if in.Segments[i].ID == "" {
			in.Segments[i].ID = fmt.Sprintf("teaser-segment-%d", i+1)
		}
		if in.Segments[i].Type == "" {
			in.Segments[i].Type = "video"
		}
		if in.Segments[i].Type != "video" && in.Segments[i].Type != "clip" {
			return TeaserCreateResult{}, fmt.Errorf("segment %q must be video or clip", in.Segments[i].ID)
		}
	}
	d := Document{Version: CurrentVersion, Title: title, FPS: 30, Width: in.Width, Height: in.Height, Segments: in.Segments, Captions: []Caption{}, Overlays: []Overlay{}, TimingLinks: []Group{}, PositionGroups: []Group{}, Settings: Settings{Format: "mp4", Quality: "high", CaptionMode: "burn"}}
	defaultCensor := censor.FromRuntime(ctx)
	d.Settings.Censor = &defaultCensor
	for i := range d.Segments {
		if d.Segments[i].Layout == nil {
			d.Segments[i].Layout = DefaultTeaserLayout()
		}
	}
	if err := Validate(d); err != nil {
		return TeaserCreateResult{}, fmt.Errorf("invalid teaser document: %w", err)
	}
	hash, _, err := hashRequest(struct {
		Title    string    `json:"title"`
		Width    int       `json:"width"`
		Height   int       `json:"height"`
		Segments []Segment `json:"segments"`
	}{title, in.Width, in.Height, in.Segments})
	if err != nil {
		return TeaserCreateResult{}, err
	}
	project := teaserProjectID(in.Owner, key)

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return TeaserCreateResult{}, err
	}
	defer tx.Rollback(ctx)
	if err = markBot(ctx, tx, in.Actor.Kind); err != nil {
		return TeaserCreateResult{}, err
	}
	// The deterministic project ID does not provide a row lock on the first
	// request. Serialize that case so two identical retries cannot both insert.
	if _, err = sqlcQueries(tx).TeaserStoreCreateTeaserArgs(ctx, in.Owner.String()+"|teaser|"+key); err != nil {
		return TeaserCreateResult{}, err
	}
	var existingOwner pgtype.UUID
	var existingDoc []byte
	var existingRevision int64
	err = func() error {
		v, err := sqlcQueries(tx).TeaserStoreCreateTeaser2Args(ctx, project)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&existingOwner, v.CreatedBy); err != nil {
			return err
		}
		if err = sqlcAssign(&existingDoc, v.Document); err != nil {
			return err
		}
		if err = sqlcAssign(&existingRevision, v.Revision); err != nil {
			return err
		}
		return nil
	}()
	if err == nil {
		if existingOwner != in.Owner {
			return TeaserCreateResult{}, ErrNotFound
		}
		var editID pgtype.UUID
		var oldHash string
		var revision int64
		var after []byte
		err = func() error {
			v, err := sqlcQueries(tx).TeaserStoreCreateTeaser3Args(ctx, project, key)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&editID, v.ID); err != nil {
				return err
			}
			if err = sqlcAssign(&oldHash, v.RequestHash); err != nil {
				return err
			}
			if err = sqlcAssign(&revision, v.Revision); err != nil {
				return err
			}
			if err = sqlcAssign(&after, v.AfterDocument); err != nil {
				return err
			}
			return nil
		}()
		if errors.Is(err, pgx.ErrNoRows) {
			return TeaserCreateResult{}, ErrIdempotency
		}
		if err != nil {
			return TeaserCreateResult{}, err
		}
		if oldHash != hash {
			return TeaserCreateResult{}, ErrIdempotency
		}
		var existing Document
		if err := json.Unmarshal(existingDoc, &existing); err != nil {
			return TeaserCreateResult{}, err
		}
		return TeaserCreateResult{Snapshot: Snapshot{ID: project, Revision: existingRevision, Enabled: true, Document: existing}, OperationKey: key}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return TeaserCreateResult{}, err
	}
	if err = validateTeaserSources(ctx, tx, d); err != nil {
		return TeaserCreateResult{}, err
	}
	if err = initializeShowCensor(ctx, sqlcQueries(tx), &d); err != nil {
		return TeaserCreateResult{}, err
	}
	discardSvc := discard.New(s.db.Pool)
	sources := make([]uuid.UUID, 0, len(d.Segments))
	for _, seg := range d.Segments {
		if seg.VideoID == "" {
			continue
		}
		id, parseErr := parseUUID(seg.VideoID)
		if parseErr != nil {
			return TeaserCreateResult{}, parseErr
		}
		sources = append(sources, uuid.UUID(id.Bytes))
	}
	if err = discardSvc.LockSources(ctx, tx, sources); err != nil {
		return TeaserCreateResult{}, err
	}
	for _, seg := range d.Segments {
		if seg.VideoID == "" || seg.DurationUS <= 0 {
			continue
		}
		id, parseErr := parseUUID(seg.VideoID)
		if parseErr != nil {
			return TeaserCreateResult{}, parseErr
		}
		source := uuid.UUID(id.Bytes)
		if in.ClaimIDs != nil {
			if err = CheckClipClaim(ctx, db.New(tx), in.Owner, in.TokenID, id, float64(seg.SourceInUS)/1e6, float64(seg.SourceInUS+seg.DurationUS)/1e6, in.ClaimIDs[seg.ID]); err != nil {
				return TeaserCreateResult{}, err
			}
		}
		if err = discardSvc.CheckAllowed(ctx, tx, in.Owner.String(), source, "segment", seg.SourceInUS, seg.SourceInUS+seg.DurationUS, ""); err != nil {
			return TeaserCreateResult{}, err
		}
		if seg.Layout != nil {
			layoutJSON, marshalErr := json.Marshal(seg.Layout)
			if marshalErr != nil {
				return TeaserCreateResult{}, marshalErr
			}
			layoutID := discard.CanonicalLayoutIdentity(layoutJSON)
			if err = discardSvc.CheckAllowed(ctx, tx, in.Owner.String(), source, "layout", 0, 0, layoutID); err != nil {
				return TeaserCreateResult{}, err
			}
		}
	}
	doc, err := json.Marshal(d)
	if err != nil {
		return TeaserCreateResult{}, err
	}
	initial := Document{Version: CurrentVersion, Title: title, FPS: 30, Width: in.Width, Height: in.Height, Settings: d.Settings}
	before, err := json.Marshal(initial)
	if err != nil {
		return TeaserCreateResult{}, err
	}
	if err = sqlcQueries(tx).TeaserStoreCreateTeaser4Args(ctx, project, in.Owner, title, doc); err != nil {
		return TeaserCreateResult{}, err
	}
	if actorKind(in.Actor) == "agent" {
		name := strings.TrimSpace(in.Actor.Name)
		if name == "" {
			name = "mcp"
		}
		if err = db.New(tx).SetStitchProjectAgent(ctx, &db.SetStitchProjectAgentParams{ID: project, CreatedByAgent: name}); err != nil {
			return TeaserCreateResult{}, err
		}
	}
	var editID pgtype.UUID
	if err = func() error {
		v, err := sqlcQueries(tx).TeaserStoreCreateTeaser5Args(ctx, project, in.Owner, key, hash, actorKind(in.Actor), actorID(in.Actor), in.Actor.Name, "create teaser", before, doc)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&editID, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return TeaserCreateResult{}, err
	}
	if err = sqlcQueries(tx).TeaserStoreCreateTeaser6Args(ctx, project, editID); err != nil {
		return TeaserCreateResult{}, err
	}
	if err = RefuseSameWork(ctx, tx, project, Document{}, d, in.Actor); err != nil {
		return TeaserCreateResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TeaserCreateResult{}, err
	}
	NoteProjectChange(ctx, s.db, project, true)
	return TeaserCreateResult{Snapshot: Snapshot{ID: project, Revision: 1, Enabled: true, Document: d}, OperationKey: key, Created: true}, nil
}

func validateTeaserSources(ctx context.Context, tx pgx.Tx, d Document) error {
	for _, s := range d.Segments {
		if s.VideoID == "" {
			continue
		}
		id, err := parseUUID(s.VideoID)
		if err != nil {
			return fmt.Errorf("segment %q: invalid video id: %w", s.ID, err)
		}
		var duration *float64
		if err := func() error {
			v, err := sqlcQueries(tx).TeaserStoreValidateTeaserSourcesArgs(ctx, id)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&duration, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("segment %q: video %s is unavailable", s.ID, s.VideoID)
			}
			return err
		}
		if duration != nil && *duration > 0 && float64(s.SourceInUS+s.DurationUS)/1e6 > *duration+0.001 {
			return fmt.Errorf("segment %q exceeds source video duration", s.ID)
		}
	}
	return nil
}

func actorKind(a Actor) string {
	if strings.TrimSpace(a.Kind) == "" {
		return "agent"
	}
	return string(a.Kind)
}

func actorID(a Actor) string {
	if strings.TrimSpace(a.ID) == "" {
		return "agent"
	}
	return a.ID
}

func teaserProjectID(owner pgtype.UUID, key string) pgtype.UUID {
	h := sha256.Sum256(append(append([]byte{}, owner.Bytes[:]...), []byte("|teaser|")...))
	h = sha256.Sum256(append(h[:], []byte(key)...))
	var b [16]byte
	copy(b[:], h[:16])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return pgtype.UUID{Bytes: b, Valid: true}
}
