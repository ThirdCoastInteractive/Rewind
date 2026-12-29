// Package stitch provides durable state for the collaborative stitch editor.
package stitch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
)

var (
	// ErrNotFound indicates that a project does not exist for the owner.
	ErrNotFound = errors.New("stitch project not found")
	// ErrConflict indicates that the client's revision is stale.
	ErrConflict = errors.New("stitch project revision conflict")
	// ErrIdempotency indicates reuse of an operation key with different input.
	ErrIdempotency = errors.New("stitch operation key was reused with different input")
	// ErrDisabled is retained for callers that still map the legacy enable
	// conflict; store read/write paths no longer return it as a product flag.
	ErrDisabled = errors.New("stitch editor is disabled")
)

// ConflictError reports the revision observed while rejecting a stale write.
type ConflictError struct{ CurrentRevision int64 }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("stitch revision conflict: current revision %d", e.CurrentRevision)
}
func (e *ConflictError) Unwrap() error { return ErrConflict }

// Snapshot is the durable editor state at one project revision.
type Snapshot struct {
	ID          pgtype.UUID      `json:"id"`
	Revision    int64            `json:"revision"`
	Enabled     bool             `json:"enabled"`
	Document    Document         `json:"document"`
	Description string           `json:"description"`
	Tags        []string         `json:"tags"`
	Chapters    []YouTubeChapter `json:"chapters"`
	Playlist    string           `json:"playlist"`
}

// Result describes a committed editor operation.
type Result struct {
	Snapshot
	ChangedIDs []string    `json:"changed_ids"`
	EditID     pgtype.UUID `json:"edit_id"`
	Summary    string      `json:"summary"`
	// Replayed is true when this operation key was already committed. The
	// document is the earlier result; a second apply did not run.
	Replayed bool `json:"-"`
}

// Event is an immutable entry in the project edit history.
type Event struct {
	ID         pgtype.UUID        `json:"id"`
	Revision   int64              `json:"revision"`
	Actor      Actor              `json:"actor"`
	Summary    string             `json:"summary"`
	Kind       string             `json:"kind"`
	ChangedIDs []string           `json:"changed_ids"`
	Operations []Operation        `json:"operations"`
	CreatedAt  pgtype.Timestamptz `json:"created_at"`
}

// Store persists validated canonical editor documents and their history.
type Store struct{ db *db.DatabaseConnection }

// NewStore returns a store backed by the database connection.
func NewStore(database *db.DatabaseConnection) *Store { return &Store{db: database} }

func uuidText(u pgtype.UUID) string { return u.String() }

// ProjectRevision is the current editor revision for an owner or an editor grant.
func (s *Store) ProjectRevision(ctx context.Context, caller, project pgtype.UUID) (int64, error) {
	owner, err := s.ResolveOwner(ctx, caller, project)
	if err != nil {
		return 0, err
	}
	var rev int64
	err = func() error {
		v, err := sqlcQueries(s.db).StoreProjectRevisionArgs(ctx, project, owner)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&rev, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return rev, err
}

func decodeDocument(raw []byte) (Document, error) {
	var d Document
	if len(raw) == 0 {
		return d, errors.New("empty stitch document")
	}
	return d, json.Unmarshal(raw, &d)
}
func hashRequest(value any) (string, []byte, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", nil, err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), b, nil
}

func (s *Store) snapshot(ctx context.Context, tx pgx.Tx, owner, project pgtype.UUID, lock bool) (Snapshot, []pgtype.UUID, []pgtype.UUID, error) {
	q := `SELECT id, revision, editor_enabled, document, undo_stack, redo_stack, description, tags, youtube_chapters, youtube_playlist FROM stitch_projects WHERE id=$1 AND created_by=$2`
	args := []any{project, owner}
	if lock {
		q += ` FOR UPDATE`
	}
	var id pgtype.UUID
	var rev int64
	var enabled bool
	var raw []byte
	var undo, redo []pgtype.UUID
	var description string
	var tags []string
	var chaptersRaw []byte
	var playlist string
	if err := tx.QueryRow(ctx, q, args...).Scan(&id, &rev, &enabled, &raw, &undo, &redo, &description, &tags, &chaptersRaw, &playlist); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Snapshot{}, nil, nil, ErrNotFound
		}
		return Snapshot{}, nil, nil, err
	}
	_ = enabled // column retained; canonical presence is document, not the flag
	if tags == nil {
		tags = []string{}
	}
	chapters, err := decodeYouTubeChapters(chaptersRaw)
	if err != nil {
		return Snapshot{}, nil, nil, err
	}
	var d Document
	if len(raw) > 0 {
		var decodeErr error
		d, decodeErr = decodeDocument(raw)
		if decodeErr != nil {
			return Snapshot{}, nil, nil, decodeErr
		}
	}
	return Snapshot{ID: id, Revision: rev, Enabled: len(raw) > 0, Document: d, Description: description, Tags: tags, Chapters: chapters, Playlist: playlist}, undo, redo, nil
}

// ReadSnapshot returns the existing canonical project state without enabling or
// migrating legacy projects. It is suitable for previews that must be read-only.
func (s *Store) ReadSnapshot(ctx context.Context, viewer, project pgtype.UUID) (Snapshot, error) {
	owner, err := s.ResolveOwner(ctx, viewer, project)
	if err != nil {
		return Snapshot{}, err
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback(ctx)
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, false)
	if err != nil {
		return Snapshot{}, err
	}
	if !snap.Enabled {
		return Snapshot{}, ErrDisabled
	}
	snap.Document, err = validateSources(ctx, tx, owner, snap.Document)
	if err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// DryRun validates and applies a batch against a read-only snapshot. It never
// creates history, alignment jobs, project state, or notifications.
func (s *Store) DryRun(ctx context.Context, viewer, project pgtype.UUID, expected int64, ops []Operation) (Result, error) {
	if len(ops) == 0 || len(ops) > MaxExpandedOps {
		return Result{}, fmt.Errorf("stitch operation batch must contain 1-%d operations", MaxExpandedOps)
	}
	owner, err := s.ResolveOwner(ctx, viewer, project)
	if err != nil {
		return Result{}, err
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, false)
	if err != nil {
		return Result{}, err
	}
	if !snap.Enabled {
		return Result{}, ErrDisabled
	}
	if snap.Revision != expected {
		return Result{}, &ConflictError{CurrentRevision: snap.Revision}
	}
	snap.Document, err = validateSources(ctx, tx, owner, snap.Document)
	if err != nil {
		return Result{}, err
	}
	ops, err = prepareImportOperations(ctx, tx, owner, snap.Document, ops)
	if err != nil {
		return Result{}, err
	}
	if len(ops) > MaxExpandedOps {
		return Result{}, fmt.Errorf("stitch operation expansion exceeds %d operations", MaxExpandedOps)
	}
	after, changed, err := snap.applyOperations(ops)
	if err != nil {
		return Result{}, err
	}
	for _, op := range ops {
		if op.Type != "request_alignment" {
			continue
		}
		var cap Caption
		for _, c := range after.Captions {
			if c.ID == op.TargetID {
				cap = c
				break
			}
		}
		if cap.ID == "" {
			return Result{}, errors.New("caption missing")
		}
		var status, cachedRaw string
		err = func() error {
			v, err := sqlcQueries(tx).StoreDryRunArgs(ctx, project, cap.AlignmentKey)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&status, v.Status); err != nil {
				return err
			}
			if err = sqlcAssign(&cachedRaw, v.Result); err != nil {
				return err
			}
			return nil
		}()
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return Result{}, err
		}
		if status != "completed" {
			continue
		}
		var cached alignmentResult
		if json.Unmarshal([]byte(cachedRaw), &cached) != nil || cached.State == "" {
			continue
		}
		for i := range after.Captions {
			if after.Captions[i].ID != cap.ID {
				continue
			}
			after.Captions[i].Alignment = cached.State
			if cached.State == "valid" {
				after.Captions[i].Words = nil
				for _, w := range cached.Words {
					if w.Start != nil && w.End != nil && *w.End > *w.Start {
						after.Captions[i].Words = append(after.Captions[i].Words, Word{Text: w.Text, StartUS: cap.StartUS + int64(*w.Start*1e6), EndUS: cap.StartUS + int64(*w.End*1e6)})
					}
				}
			}
		}
	}
	after, err = validateSourcesWithExistingExports(ctx, tx, owner, after, documentExportIDs(snap.Document))
	if err != nil {
		return Result{}, err
	}
	snap.Revision++
	snap.Document = after
	return Result{Snapshot: snap, ChangedIDs: changed}, nil
}

// Get returns the current project snapshot. Rows without a document are
// one-way migrated from legacy segments JSON.
func (s *Store) Get(ctx context.Context, ownerID, projectID pgtype.UUID) (Snapshot, error) {
	ownerID, err := s.ResolveOwner(ctx, ownerID, projectID)
	if err != nil {
		return Snapshot{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	snap, _, _, err := s.snapshot(ctx, tx, ownerID, projectID, false)
	_ = tx.Rollback(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if !snap.Enabled {
		return s.Enable(ctx, ownerID, projectID)
	}
	return snap, nil
}

// Enable one-way imports old segments JSON into a canonical document for
// existing rows. Projects that already have a document are returned as-is.
func (s *Store) Enable(ctx context.Context, ownerID, projectID pgtype.UUID) (Snapshot, error) {
	ownerID, err := s.ResolveOwner(ctx, ownerID, projectID)
	if err != nil {
		return Snapshot{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	var enabled bool
	var revision int64
	var title, format, quality, description string
	var tags []string
	var segments, filters, chaptersRaw []byte
	var playlist string
	err = func() error {
		v, err := sqlcQueries(tx).StoreEnableArgs(ctx, projectID, ownerID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&enabled, v.EditorEnabled); err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v.Document); err != nil {
			return err
		}
		if err = sqlcAssign(&revision, v.Revision); err != nil {
			return err
		}
		if err = sqlcAssign(&title, v.Title); err != nil {
			return err
		}
		if err = sqlcAssign(&format, v.Format); err != nil {
			return err
		}
		if err = sqlcAssign(&quality, v.Quality); err != nil {
			return err
		}
		if err = sqlcAssign(&segments, v.Segments); err != nil {
			return err
		}
		if err = sqlcAssign(&filters, v.GlobalFilters); err != nil {
			return err
		}
		if err = sqlcAssign(&description, v.Description); err != nil {
			return err
		}
		if err = sqlcAssign(&tags, v.Tags); err != nil {
			return err
		}
		if err = sqlcAssign(&chaptersRaw, v.YoutubeChapters); err != nil {
			return err
		}
		if err = sqlcAssign(&playlist, v.YoutubePlaylist); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	if tags == nil {
		tags = []string{}
	}
	chapters, err := decodeYouTubeChapters(chaptersRaw)
	if err != nil {
		return Snapshot{}, err
	}
	if len(raw) != 0 {
		var d Document
		if err := json.Unmarshal(raw, &d); err != nil {
			return Snapshot{}, err
		}
		if !enabled {
			if err = sqlcQueries(tx).StoreEnable2Args(ctx, projectID, ownerID); err != nil {
				return Snapshot{}, err
			}
			if err = tx.Commit(ctx); err != nil {
				return Snapshot{}, err
			}
			return Snapshot{ID: projectID, Revision: revision, Enabled: true, Document: d, Description: description, Tags: tags, Chapters: chapters, Playlist: playlist}, nil
		}
		snap, _, _, snapErr := s.snapshot(ctx, tx, ownerID, projectID, false)
		return snap, snapErr
	}
	originalSegments := append([]byte(nil), segments...)
	segments, err = hydrateLegacySegments(ctx, tx, ownerID, segments)
	if err != nil {
		return Snapshot{}, err
	}
	d, err := FromLegacy(title, format, quality, segments, filters)
	if err != nil {
		return Snapshot{}, err
	}
	var legacyRows []map[string]json.RawMessage
	if json.Unmarshal(segments, &legacyRows) == nil {
		for i := range d.Segments {
			if i < len(legacyRows) {
				d.Segments[i].Legacy, _ = json.Marshal(legacyRows[i])
			}
		}
	}
	d, err = validateSources(ctx, tx, ownerID, d)
	if err != nil {
		return Snapshot{}, err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return Snapshot{}, err
	}
	legacySnapshot, _ := json.Marshal(struct {
		Title    string          `json:"title"`
		Format   string          `json:"format"`
		Quality  string          `json:"quality"`
		Segments json.RawMessage `json:"segments"`
		Filters  json.RawMessage `json:"global_filters"`
	}{title, format, quality, json.RawMessage(originalSegments), filters})
	beforeReview := ReviewStatus(ctx, sqlcQueries(tx), ownerID, projectID)
	if err = sqlcQueries(tx).StoreEnable3Args(ctx, projectID, ownerID, b, legacySnapshot); err != nil {
		return Snapshot{}, err
	}
	if _, err = sqlcQueries(tx).StoreEnable4Args(ctx, uuidText(projectID)); err != nil {
		return Snapshot{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Snapshot{}, err
	}
	NoteReviewDrift(ctx, s.db.Queries(ctx), projectID, ownerID, beforeReview)
	return Snapshot{ID: projectID, Enabled: true, Document: d, Description: description, Tags: tags, Chapters: chapters, Playlist: playlist}, nil
}

func (s *Store) commit(ctx context.Context, owner, project pgtype.UUID, expected int64, key string, actor Actor, summary, kind string, ops []Operation, stamp *snapStamp, ext ...extensionCommit) (Result, error) {
	return s.commitChecked(ctx, owner, project, expected, key, actor, summary, kind, ops, stamp, nil, ext...)
}

func (s *Store) commitChecked(ctx context.Context, owner, project pgtype.UUID, expected int64, key string, actor Actor, summary, kind string, ops []Operation, stamp *snapStamp, alternate *AlternateCut, ext ...extensionCommit) (Result, error) {
	if strings.TrimSpace(key) == "" || strings.TrimSpace(actor.Kind) == "" || strings.TrimSpace(actor.ID) == "" {
		return Result{}, errors.New("stitch operation key and actor are required")
	}
	ops = CanonicalizeOperationAliases(ops)
	if stamp != nil {
		stamp.Ops = CanonicalizeOperationAliases(stamp.Ops)
	}
	if len(ops) > MaxExpandedOps {
		return Result{}, fmt.Errorf("stitch operation batch exceeds %d operations", MaxExpandedOps)
	}
	var hash string
	var err error
	if stamp == nil {
		// Field order and tags are the idempotency contract for existing edits.
		hash, _, err = hashRequest(struct {
			Kind     string      `json:"kind"`
			Expected int64       `json:"expected_revision"`
			Summary  string      `json:"summary"`
			Ops      []Operation `json:"operations"`
		}{kind, expected, summary, ops})
	} else {
		hash, _, err = hashRequest(struct {
			Kind         string      `json:"kind"`
			Expected     int64       `json:"expected_revision"`
			Summary      string      `json:"summary"`
			Ops          []Operation `json:"operations"`
			SnapSilence  bool        `json:"snap_silence"`
			SnapMaxShift float64     `json:"snap_max_shift"`
		}{kind, expected, summary, stamp.Ops, true, stamp.SnapMaxShift})
	}
	if err != nil {
		return Result{}, err
	}
	opJSON, err := json.Marshal(ops)
	if err != nil {
		return Result{}, err
	}
	begin := s.db.Begin
	events := s.db.Queries(ctx)
	if len(ext) > 0 && ext[0].tx != nil {
		begin = ext[0].tx.Begin
		events = db.New(ext[0].tx)
	}
	tx, err := begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	if err = markBot(ctx, tx, actor.Kind); err != nil {
		return Result{}, err
	}
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, true)
	if err != nil {
		return Result{}, err
	}
	beforeReview := ReviewStatus(ctx, sqlcQueries(tx), owner, project)
	if alternate != nil {
		row, err := db.New(tx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: project, UserID: alternate.Viewer})
		if err != nil {
			return Result{}, err
		}
		if !alternate.Current(row) {
			return Result{}, ErrConflict
		}
	}
	var existing pgtype.UUID
	var exHash string
	var exRev int64
	var exRaw []byte
	var exChanged []byte
	var exSummary string
	err = func() error {
		v, err := sqlcQueries(tx).StoreCommitArgs(ctx, project, owner, key)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&existing, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&exHash, v.RequestHash); err != nil {
			return err
		}
		if err = sqlcAssign(&exRev, v.Revision); err != nil {
			return err
		}
		if err = sqlcAssign(&exRaw, v.AfterDocument); err != nil {
			return err
		}
		if err = sqlcAssign(&exChanged, v.ChangedIds); err != nil {
			return err
		}
		if err = sqlcAssign(&exSummary, v.Summary); err != nil {
			return err
		}
		return nil
	}()
	if err == nil {
		if exHash != hash {
			return Result{}, ErrIdempotency
		}
		d, e := decodeDocument(exRaw)
		if e != nil {
			return Result{}, e
		}
		var ids []string
		_ = json.Unmarshal(exChanged, &ids)
		return Result{Snapshot: Snapshot{ID: project, Revision: exRev, Enabled: true, Document: d, Description: snap.Description, Tags: snap.Tags}, ChangedIDs: ids, EditID: existing, Summary: exSummary, Replayed: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Result{}, err
	}
	if !snap.Enabled {
		return Result{}, ErrNotFound
	}
	if snap.Revision != expected {
		return Result{}, &ConflictError{CurrentRevision: snap.Revision}
	}
	// Re-check persisted sources inside the write transaction before any
	// import operation reads transcripts or other source metadata. This keeps
	// MCP/direct store callers subject to the same Live workspace boundary as
	// HTTP handlers, including sources moved after the last edit.
	snap.Document, err = validateSources(ctx, tx, owner, snap.Document)
	if err != nil {
		return Result{}, err
	}
	for _, op := range ops {
		if op.Type == "insert_segment" && op.Segment != nil && len(op.Segment.Legacy) > 0 {
			var raw map[string]json.RawMessage
			if json.Unmarshal(op.Segment.Legacy, &raw) == nil && len(raw["legacy_metadata"]) > 0 {
				return Result{}, fmt.Errorf("legacy_metadata is server-owned and cannot be supplied")
			}
		}
	}
	ops, err = prepareImportOperations(ctx, tx, owner, snap.Document, ops)
	if err != nil {
		return Result{}, err
	}
	if len(ops) > MaxExpandedOps {
		return Result{}, fmt.Errorf("stitch operation expansion exceeds %d operations", MaxExpandedOps)
	}
	before, _ := json.Marshal(snap.Document)
	var afterDoc Document
	var changed []string
	if len(ext) > 0 && ext[0].hash != "" {
		plan, e := PlanExtension(snap, ext[0].ranges)
		if e != nil {
			return Result{}, e
		}
		if plan.Hash != ext[0].hash {
			return Result{}, ErrConflict
		}
		afterDoc, changed = plan.Proposed, plan.changed
		opJSON, err = json.Marshal([]extensionHistory{{Type: "extend_source", Changes: plan.Changes, Before: snap.Chapters, After: plan.Chapters}})
		if err == nil && plan.Moved["chapters"] > 0 {
			err = writeChapters(ctx, sqlcQueries(tx), project, plan.Chapters)
		}
	} else {
		afterDoc, changed, err = snap.applyOperations(ops)
	}
	if err != nil {
		return Result{}, err
	}
	if err = s.checkDiscardedChanges(ctx, tx, owner, snap.Document, afterDoc, ops); err != nil {
		return Result{}, err
	}
	for _, op := range ops {
		if op.Type == "request_alignment" {
			var cap Caption
			for _, c := range afterDoc.Captions {
				if c.ID == op.TargetID {
					cap = c
				}
			}
			if cap.ID == "" {
				return Result{}, errors.New("caption missing")
			}
			var existing, cachedRaw string
			err = func() error {
				v, err := sqlcQueries(tx).StoreCommit2Args(ctx, project, cap.AlignmentKey)
				if err != nil {
					return err
				}
				if v == nil {
					return err
				}
				if err = sqlcAssign(&existing, v.Status); err != nil {
					return err
				}
				if err = sqlcAssign(&cachedRaw, v.Result); err != nil {
					return err
				}
				return nil
			}()
			if errors.Is(err, pgx.ErrNoRows) {
				if err = sqlcQueries(tx).StoreCommit3Args(ctx, project, owner, cap.ID, op.Language, op.ModelVersion, cap.SourceVideoID, cap.SourceStartUS, cap.SourceEndUS, cap.StartUS, cap.EndUS, cap.Text, cap.AlignmentKey); err != nil {
					return Result{}, err
				}
				if _, err = tx.Exec(ctx, `SELECT pg_notify('stitch_alignment_jobs_changed',$1)`, uuidText(project)); err != nil {
					return Result{}, err
				}
			} else if err != nil {
				return Result{}, err
			} else if existing == "error" {
				// A new revisioned request explicitly retries a failed immutable job.
				// Active and completed jobs retain their existing deduplication behavior.
				if err = sqlcQueries(tx).StoreCommit5Args(ctx, project, cap.AlignmentKey); err != nil {
					return Result{}, err
				}
				if _, err = tx.Exec(ctx, `SELECT pg_notify('stitch_alignment_jobs_changed',$1)`, uuidText(project)); err != nil {
					return Result{}, err
				}
			} else if existing == "completed" {
				var cached alignmentResult
				if json.Unmarshal([]byte(cachedRaw), &cached) == nil && cached.State != "" {
					for i := range afterDoc.Captions {
						if afterDoc.Captions[i].ID != cap.ID {
							continue
						}
						if len(cached.SourceWords) > 0 {
							aligned, alignErr := captionFromSourceWords(afterDoc, afterDoc.Captions[i], cached.SourceWords)
							if alignErr != nil {
								return Result{}, alignErr
							}
							afterDoc.Captions[i] = aligned
							continue
						}
						afterDoc.Captions[i].Alignment = cached.State
						if cached.State == "valid" {
							afterDoc.Captions[i].Words = nil
							for _, w := range cached.Words {
								if w.Start != nil && w.End != nil && *w.End > *w.Start {
									afterDoc.Captions[i].Words = append(afterDoc.Captions[i].Words, Word{Text: w.Text, StartUS: cap.StartUS + int64(*w.Start*1e6), EndUS: cap.StartUS + int64(*w.End*1e6)})
								}
							}
						}
					}
				}
			}
		}
	}
	afterDoc, err = validateSourcesWithExistingExports(ctx, tx, owner, afterDoc, documentExportIDs(snap.Document))
	if err != nil {
		return Result{}, err
	}
	after, _ := json.Marshal(afterDoc)
	changedJSON, _ := json.Marshal(changed)
	var id pgtype.UUID
	err = func() error {
		v, err := sqlcQueries(tx).StoreCommit7Args(ctx, project, owner, key, hash, snap.Revision+1, actor.Kind, actor.ID, actor.Name, summary, kind, before, after, changedJSON, opJSON)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&id, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return Result{}, err
	}
	err = sqlcQueries(tx).StoreCommit8Args(ctx, project, owner, after, snap.Revision+1, id, afterDoc.Title)
	if err != nil {
		return Result{}, err
	}
	_, err = sqlcQueries(tx).StoreCommit9Args(ctx, uuidText(project))
	if err != nil {
		return Result{}, err
	}
	if err = checkSameWork(ctx, tx, project, snap.Document, afterDoc, actor, alternate); err != nil {
		return Result{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	noteProjectChange(ctx, events, project, false)
	NoteReviewDrift(ctx, events, project, owner, beforeReview)
	return Result{Snapshot: Snapshot{ID: project, Revision: snap.Revision + 1, Enabled: true, Document: afterDoc, Description: snap.Description, Tags: snap.Tags}, ChangedIDs: changed, EditID: id, Summary: summary}, nil
}

func (s *Store) checkDiscardedChanges(ctx context.Context, tx pgx.Tx, owner pgtype.UUID, before, after Document, ops []Operation) error {
	// Normalize both snapshots before comparing them. Legacy clip-only segments
	// otherwise look changed during unrelated edits because only the proposed
	// snapshot has source provenance filled in. Lock clip rows in UUID order so
	// concurrent project edits cannot deadlock on clips listed in reverse order.
	var err error
	resolved, err := resolveDiscardClipSegments(ctx, tx, before, after)
	if err != nil {
		return err
	}
	before, after = resolved[0], resolved[1]
	prior := make(map[string]Segment, len(before.Segments))
	priorIndex := make(map[string]int, len(before.Segments))
	for i, seg := range before.Segments {
		prior[seg.ID] = seg
		priorIndex[seg.ID] = i
	}
	changed := make([]Segment, 0)
	sources := make([]uuid.UUID, 0)
	layoutTargets := make(map[string]bool)
	arrangeTargets := make(map[string]bool)
	for _, op := range ops {
		if op.Type == "set_segment_layout" {
			layoutTargets[op.TargetID] = true
		}
		if op.Type == "move_segment" || op.Type == "move_item" || op.Type == "reorder_segments" {
			arrangeTargets[op.TargetID] = true
			if op.Type == "reorder_segments" && op.BeforeID != "" {
				arrangeTargets[op.BeforeID] = true
			}
		}
	}
	afterIndex := make(map[string]int, len(after.Segments))
	for i, seg := range after.Segments {
		afterIndex[seg.ID] = i
	}
	for _, seg := range after.Segments {
		old, exists := prior[seg.ID]
		arranged := arrangeTargets[seg.ID] && (old.StartUS != seg.StartUS || priorIndex[seg.ID] != afterIndex[seg.ID])
		rangeChanged := !exists || old.Type != seg.Type || old.VideoID != seg.VideoID || old.ClipID != seg.ClipID || old.ExportJobID != seg.ExportJobID || old.SourceInUS != seg.SourceInUS || old.DurationUS != seg.DurationUS || arranged
		layoutChanged := !exists || !sameLayout(old.Layout, seg.Layout) || layoutTargets[seg.ID]
		if !rangeChanged && !layoutChanged {
			continue
		}
		if seg.ExportJobID != "" {
			return fmt.Errorf("discard guard cannot resolve nested export source for segment %q", seg.ID)
		}
		if seg.VideoID == "" {
			if seg.Type == "title" || seg.Type == "gap" {
				continue
			}
			return fmt.Errorf("discard guard cannot resolve source provenance for segment %q", seg.ID)
		}
		if seg.DurationUS <= 0 {
			return fmt.Errorf("discard guard cannot resolve source range for segment %q", seg.ID)
		}
		id, err := parseUUID(seg.VideoID)
		if err != nil {
			return fmt.Errorf("segment %q: invalid source video id", seg.ID)
		}
		sources = append(sources, uuid.UUID(id.Bytes))
		changed = append(changed, seg)
	}
	if len(changed) == 0 {
		return nil
	}
	svc := discard.New(s.db.Pool)
	if err := svc.LockSources(ctx, tx, sources); err != nil {
		return err
	}
	for _, seg := range changed {
		old, exists := prior[seg.ID]
		arranged := arrangeTargets[seg.ID] && (old.StartUS != seg.StartUS || priorIndex[seg.ID] != afterIndex[seg.ID])
		rangeChanged := !exists || old.Type != seg.Type || old.VideoID != seg.VideoID || old.ClipID != seg.ClipID || old.ExportJobID != seg.ExportJobID || old.SourceInUS != seg.SourceInUS || old.DurationUS != seg.DurationUS || arranged
		layoutChanged := !exists || !sameLayout(old.Layout, seg.Layout) || layoutTargets[seg.ID]
		id, err := parseUUID(seg.VideoID)
		if err != nil {
			return err
		}
		source := uuid.UUID(id.Bytes)
		if rangeChanged {
			if err := svc.CheckAllowed(ctx, tx, uuidText(owner), source, "segment", seg.SourceInUS, seg.SourceInUS+seg.DurationUS, ""); err != nil {
				return err
			}
		}
		if layoutChanged && seg.Layout != nil {
			b, err := json.Marshal(seg.Layout)
			if err != nil {
				return err
			}
			layoutID := discard.CanonicalLayoutIdentity(b)
			if err := svc.CheckAllowed(ctx, tx, uuidText(owner), source, "layout", 0, 0, layoutID); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveDiscardClipSegments(ctx context.Context, tx pgx.Tx, docs ...Document) ([]Document, error) {
	clipIDs := make(map[uuid.UUID]struct{})
	for _, doc := range docs {
		for _, seg := range doc.Segments {
			if seg.VideoID == "" && seg.ClipID != "" && seg.Type != "title" && seg.Type != "gap" {
				id, err := uuid.Parse(seg.ClipID)
				if err != nil {
					return nil, fmt.Errorf("segment %q has invalid clip id", seg.ID)
				}
				clipIDs[id] = struct{}{}
			}
		}
	}
	ordered := make([]uuid.UUID, 0, len(clipIDs))
	for id := range clipIDs {
		ordered = append(ordered, id)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].String() < ordered[j].String() })
	clips := make(map[uuid.UUID]*db.Clip, len(ordered))
	for _, id := range ordered {
		key := pgtype.UUID{Bytes: id, Valid: true}
		var locked pgtype.UUID
		if err := func() error {
			v, err := sqlcQueries(tx).StoreResolveDiscardClipSegmentsArgs(ctx, key)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&locked, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, fmt.Errorf("resolve clip source for %s: %w", id, err)
		}
		clip, err := db.New(tx).GetClip(ctx, key)
		if err != nil {
			return nil, err
		}
		clips[id] = clip
	}
	resolved := make([]Document, len(docs))
	for docIndex, doc := range docs {
		doc.Segments = append([]Segment(nil), doc.Segments...)
		for i := range doc.Segments {
			seg := &doc.Segments[i]
			if seg.VideoID != "" || seg.ClipID == "" || seg.Type == "title" || seg.Type == "gap" {
				continue
			}
			id, _ := uuid.Parse(seg.ClipID)
			clip := clips[id]
			seg.VideoID = clip.VideoID.String()
			if seg.SourceInUS == 0 {
				seg.SourceInUS = SourceTimeUS(clip.StartTs)
			}
			if seg.DurationUS <= 0 {
				seg.DurationUS = SourceTimeUS(clip.Duration)
			}
		}
		resolved[docIndex] = doc
	}
	return resolved, nil
}

func sameLayout(a, b *TeaserLayout) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(x) == string(y)
}

// Commit applies a bounded operation batch atomically at the expected revision.
func (s *Store) Commit(ctx context.Context, ownerID, projectID pgtype.UUID, expectedRevision int64, key string, actor Actor, summary string, ops []Operation) (Result, error) {
	ownerID, err := s.ResolveOwner(ctx, ownerID, projectID)
	if err != nil {
		return Result{}, err
	}
	return s.commit(ctx, ownerID, projectID, expectedRevision, key, actor, summary, "edit", ops, nil)
}

// snapStamp hashes a snap_silence request separately from a plain edit so a
// retry of the same key returns the first result. Ops are the caller's
// original operations. The applied batch may already contain snapped times.
type snapStamp struct {
	Ops          []Operation
	SnapMaxShift float64
}

// CommitApplied stores applied and replays when the same key, revision,
// summary, original operations, and snap shift are sent again.
func (s *Store) CommitApplied(ctx context.Context, ownerID, projectID pgtype.UUID, expectedRevision int64, key string, actor Actor, summary string, requested, applied []Operation, maxShift float64) (Result, error) {
	ownerID, err := s.ResolveOwner(ctx, ownerID, projectID)
	if err != nil {
		return Result{}, err
	}
	return s.commit(ctx, ownerID, projectID, expectedRevision, key, actor, summary, "edit", applied, &snapStamp{Ops: requested, SnapMaxShift: maxShift})
}

// History returns immutable edit events after a revision, oldest first.
func (s *Store) History(ctx context.Context, ownerID, projectID pgtype.UUID, afterRevision int64, limit int) ([]Event, error) {
	ownerID, err := s.ResolveOwner(ctx, ownerID, projectID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	// ResolveOwner already mapped an editor to created_by. The edit log follows
	// the same row as the document.
	var exists bool
	if err := func() error {
		v, err := sqlcQueries(s.db).StoreHistoryArgs(ctx, projectID, ownerID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&exists, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := sqlcQueries(s.db).StoreHistory2Args(ctx, projectID, afterRevision, limit)
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, sqlcRow := range rows {
		var e Event
		var ids, ops []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&e.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Revision, sqlcRow.Revision); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Actor.Kind, sqlcRow.ActorKind); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Actor.ID, sqlcRow.ActorID); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Actor.Name, sqlcRow.ActorName); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Summary, sqlcRow.Summary); err != nil {
				return err
			}
			if err := sqlcAssign(&e.Kind, sqlcRow.Kind); err != nil {
				return err
			}
			if err := sqlcAssign(&ids, sqlcRow.ChangedIds); err != nil {
				return err
			}
			if err := sqlcAssign(&ops, sqlcRow.Operations); err != nil {
				return err
			}
			if err := sqlcAssign(&e.CreatedAt, sqlcRow.CreatedAt); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(ids, &e.ChangedIDs)
		_ = json.Unmarshal(ops, &e.Operations)
		out = append(out, e)
	}
	return out, err
}

// Undo records a new revision restoring the latest undoable edit's prior snapshot.
func (s *Store) Undo(ctx context.Context, ownerID, projectID pgtype.UUID, expectedRevision int64, key string, actor Actor, summary string) (Result, error) {
	ownerID, err := s.ResolveOwner(ctx, ownerID, projectID)
	if err != nil {
		return Result{}, err
	}
	return s.historyMove(ctx, ownerID, projectID, expectedRevision, key, actor, summary, false)
}

// Redo records a new revision restoring the latest undone edit's after snapshot.
func (s *Store) Redo(ctx context.Context, ownerID, projectID pgtype.UUID, expectedRevision int64, key string, actor Actor, summary string) (Result, error) {
	ownerID, err := s.ResolveOwner(ctx, ownerID, projectID)
	if err != nil {
		return Result{}, err
	}
	return s.historyMove(ctx, ownerID, projectID, expectedRevision, key, actor, summary, true)
}

func (s *Store) historyMove(ctx context.Context, owner, project pgtype.UUID, expected int64, key string, actor Actor, summary string, redo bool) (Result, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	if err = markBot(ctx, tx, actor.Kind); err != nil {
		return Result{}, err
	}
	snap, undo, red, err := s.snapshot(ctx, tx, owner, project, true)
	if err != nil {
		return Result{}, err
	}
	beforeReview := ReviewStatus(ctx, sqlcQueries(tx), owner, project)
	hash, _, _ := hashRequest(struct {
		Kind     string `json:"kind"`
		Expected int64  `json:"expected_revision"`
		Summary  string `json:"summary"`
	}{"redo", expected, summary})
	if !redo {
		hash, _, _ = hashRequest(struct {
			Kind     string `json:"kind"`
			Expected int64  `json:"expected_revision"`
			Summary  string `json:"summary"`
		}{"undo", expected, summary})
	}
	opJSON := []byte("[]")
	var existing pgtype.UUID
	var exHash string
	var exRev int64
	var exRaw, exIDs []byte
	err = func() error {
		v, err := sqlcQueries(tx).StoreHistoryMoveArgs(ctx, project, owner, key)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&existing, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&exHash, v.RequestHash); err != nil {
			return err
		}
		if err = sqlcAssign(&exRev, v.Revision); err != nil {
			return err
		}
		if err = sqlcAssign(&exRaw, v.AfterDocument); err != nil {
			return err
		}
		if err = sqlcAssign(&exIDs, v.ChangedIds); err != nil {
			return err
		}
		return nil
	}()
	if err == nil {
		if exHash != hash {
			return Result{}, ErrIdempotency
		}
		d, e := decodeDocument(exRaw)
		if e != nil {
			return Result{}, e
		}
		var ids []string
		_ = json.Unmarshal(exIDs, &ids)
		return Result{Snapshot: Snapshot{ID: project, Revision: exRev, Enabled: true, Document: d, Description: snap.Description, Tags: snap.Tags}, ChangedIDs: ids, EditID: existing, Summary: summary}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Result{}, err
	}
	if !snap.Enabled {
		return Result{}, ErrNotFound
	}
	if snap.Revision != expected {
		return Result{}, &ConflictError{CurrentRevision: snap.Revision}
	}
	if len(undo) == 0 && !redo {
		return Result{}, fmt.Errorf("no undo history")
	}
	if len(red) == 0 && redo {
		return Result{}, fmt.Errorf("no redo history")
	}
	var target pgtype.UUID
	if redo {
		target = red[len(red)-1]
	} else {
		target = undo[len(undo)-1]
	}
	var before, after, ids []byte
	if err = func() error {
		v, err := sqlcQueries(tx).StoreHistoryMove2Args(ctx, target, project)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&before, v.BeforeDocument); err != nil {
			return err
		}
		if err = sqlcAssign(&after, v.AfterDocument); err != nil {
			return err
		}
		if err = sqlcAssign(&ids, v.ChangedIds); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return Result{}, err
	}
	desired := before
	if redo {
		desired = after
	}
	var d Document
	if d, err = decodeDocument(desired); err != nil {
		return Result{}, err
	}
	// Undo and redo can reintroduce source ranges or layouts that were later
	// discarded. Apply the same guard as an ordinary edit before writing the
	// restored snapshot.
	arrangementOps := make([]Operation, 0)
	priorPositions := make(map[string]int, len(snap.Document.Segments))
	for i, seg := range snap.Document.Segments {
		priorPositions[seg.ID] = i
	}
	for i, seg := range d.Segments {
		for _, prev := range snap.Document.Segments {
			if prev.ID == seg.ID && (prev.StartUS != seg.StartUS || priorPositions[seg.ID] != i) {
				arrangementOps = append(arrangementOps, Operation{Type: "move_segment", TargetID: seg.ID})
				break
			}
		}
	}
	if err = s.checkDiscardedChanges(ctx, tx, owner, snap.Document, d, arrangementOps); err != nil {
		return Result{}, err
	}
	old, _ := json.Marshal(snap.Document)
	rev := snap.Revision + 1
	kind := "undo"
	if redo {
		kind = "redo"
	}
	var id pgtype.UUID
	if err = func() error {
		v, err := sqlcQueries(tx).StoreHistoryMove3Args(ctx, project, owner, key, hash, rev, actor.Kind, actor.ID, actor.Name, summary, kind, old, desired, ids, opJSON)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&id, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return Result{}, err
	}
	if redo {
		red = red[:len(red)-1]
		undo = append(undo, target)
	} else {
		undo = undo[:len(undo)-1]
		red = append(red, target)
	}
	if err = moveChapterHistory(ctx, sqlcQueries(tx), snap, target, redo); err != nil {
		return Result{}, err
	}
	if err = sqlcQueries(tx).StoreHistoryMove4Args(ctx, project, owner, desired, rev, undo, red); err != nil {
		return Result{}, err
	}
	if _, err = sqlcQueries(tx).StoreHistoryMove5Args(ctx, uuidText(project)); err != nil {
		return Result{}, err
	}
	if err = RefuseSameWork(ctx, tx, project, snap.Document, d, actor); err != nil {
		return Result{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	NoteProjectChange(ctx, s.db, project, false)
	NoteReviewDrift(ctx, s.db.Queries(ctx), project, owner, beforeReview)
	var changed []string
	_ = json.Unmarshal(ids, &changed)
	return Result{Snapshot: Snapshot{ID: project, Revision: rev, Enabled: true, Document: d, Description: snap.Description, Tags: snap.Tags}, ChangedIDs: changed, EditID: id, Summary: summary}, nil
}
