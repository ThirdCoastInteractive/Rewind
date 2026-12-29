package stitch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
)

// AlternateCut is a proposed edit, never an authorization. The digest binds
// confirmation to the exact file inspected, including the conflicting project.
type AlternateCut struct {
	Project     pgtype.UUID `json:"project_id"`
	Revision    int64       `json:"expected_revision"`
	NoteVersion int64       `json:"expected_note_version"`
	Summary     string      `json:"summary"`
	Operations  []Operation `json:"operations"`
	Other       pgtype.UUID `json:"overlap_project_id"`
	OverlapUS   int64       `json:"overlap_us"`
	Viewer      pgtype.UUID `json:"-"`
	Digest      string      `json:"-"`
}

func (a AlternateCut) Current(row *db.GetStitchReviewStateRow) bool {
	return row != nil && row.ID == a.Project && row.Revision == a.Revision && row.ReviewNoteVersion == a.NoteVersion &&
		row.ReviewStatus == ReviewWorking && !row.Archived && !row.Uploaded
}

func alternatePath(id pgtype.UUID) string {
	return filepath.Join(poster.ExportsDir(), ".stitch-proposals", id.String()+".json")
}

const maxProposalBytes = 2 << 20

func decodeAlternate(data []byte, row *db.GetStitchReviewStateRow) (*AlternateCut, error) {
	var a AlternateCut
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF || !a.Current(row) || !a.Project.Valid || !a.Other.Valid || a.Other == a.Project || a.OverlapUS <= 0 ||
		len(a.Operations) == 0 || len(a.Operations) > MaxExpandedOps || strings.TrimSpace(a.Summary) == "" || utf8.RuneCountInString(a.Summary) > 2000 {
		return nil, ErrConflict
	}
	for _, op := range a.Operations {
		switch op.Type {
		case "trim_segment", "remove_segment", "move_segment", "split_segment", "upsert_censor_mark", "upsert_caption", "delete_caption", "upsert_overlay", "delete_overlay":
		case "insert_segment":
			if op.Segment == nil || op.Segment.Type != "video" {
				return nil, ErrConflict
			}
		default:
			return nil, fmt.Errorf("unsupported alternate operation %q", op.Type)
		}
	}
	if err := MarkExplicitCaptionPositions(data, a.Operations); err != nil {
		return nil, err
	}
	a.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	return &a, nil
}

// StageAlternate atomically replaces only the pending proposal. No timeline,
// approval, or review state is changed on this path.
func StageAlternate(row *db.GetStitchReviewStateRow, hit *SameWorkError, summary string, ops []Operation) (*AlternateCut, error) {
	if row == nil || hit == nil || hit.State != "overlap_needs_override" {
		return nil, ErrConflict
	}
	data, err := json.Marshal(AlternateCut{Project: row.ID, Revision: row.Revision, NoteVersion: row.ReviewNoteVersion, Summary: summary, Operations: ops, Other: hit.ProjectID, OverlapUS: hit.OverlapUS})
	if err != nil {
		return nil, err
	}
	if len(data) > maxProposalBytes {
		return nil, ErrConflict
	}
	a, err := decodeAlternate(data, row)
	if err != nil {
		return nil, err
	}
	name := alternatePath(row.ID)
	if err = os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".pending-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err = os.Rename(f.Name(), name); err != nil {
		return nil, err
	}
	return a, nil
}

func ReadAlternate(row *db.GetStitchReviewStateRow) (*AlternateCut, error) {
	if row == nil || !row.ID.Valid || row.ReviewStatus != ReviewWorking || row.Uploaded || row.Archived {
		return nil, ErrConflict
	}
	path := alternatePath(row.ID)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxProposalBytes {
		return nil, ErrConflict
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxProposalBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxProposalBytes {
		return nil, ErrConflict
	}
	return decodeAlternate(data, row)
}

func (a AlternateCut) confirmationSummary(actor Actor, approval string) (string, error) {
	approval = strings.TrimSpace(approval)
	if !a.Viewer.Valid || actor.ID == "" || (actor.Kind != "user" && !botKind(actor.Kind)) {
		return "", ErrConflict
	}
	via := "Confirmed in Stitch"
	if botKind(actor.Kind) {
		if approval == "" || utf8.RuneCountInString(approval) > 500 {
			return "", fmt.Errorf("provide the user's approval for this overlap in 1 to 500 characters")
		}
		via = fmt.Sprintf("Agent relayed approval for account %s: %q", a.Viewer.String(), approval)
	} else if actor.ID != a.Viewer.String() {
		return "", ErrConflict
	}
	return fmt.Sprintf("%s\n%s (overlap %d us with %s, proposal %s).", a.Summary, via, a.OverlapUS, a.Other.String(), a.Digest), nil
}

// ConfirmAlternate keeps the real actor, including the bot transaction flags.
// The locked commit rechecks feedback, revision and actual overlap before saving.
func (s *Store) ConfirmAlternate(ctx context.Context, viewer, project pgtype.UUID, actor Actor, digest, approval string) (Result, error) {
	owner, err := s.ResolveOwner(ctx, viewer, project)
	if err != nil {
		return Result{}, err
	}
	row, err := s.db.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: project, UserID: viewer})
	if err != nil {
		return Result{}, err
	}
	a, err := ReadAlternate(row)
	if err != nil || digest != a.Digest {
		return Result{}, ErrConflict
	}
	a.Viewer = viewer
	summary, err := a.confirmationSummary(actor, approval)
	if err != nil {
		return Result{}, err
	}
	return s.commitChecked(ctx, owner, project, a.Revision, "alternate-"+a.Digest, actor, summary, "edit", a.Operations, nil, a)
}
