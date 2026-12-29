package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// Version is one immutable library PNG.
type Version struct {
	ID       pgtype.UUID
	AssetID  pgtype.UUID
	Kind     string
	Title    string
	Path     string
	MIME     string
	Width    int
	Height   int
	Bytes    int64
	SHA256   string
	HasAlpha bool
	Source   string
	ModelID  string
	Prompt   string
	Seed     *int64
}

// Store is the shared plate and clipart library.
type Store struct {
	DB      *db.DatabaseConnection
	Exports string
}

// New returns a library rooted at the exports directory.
func New(database *db.DatabaseConnection, exports string) *Store {
	return &Store{DB: database, Exports: exports}
}

// ErrNotFound hides library rows the caller cannot read.
var ErrNotFound = errors.New("library asset not found")

// ErrReferenced means a thumbnail still pins this version.
var ErrReferenced = errors.New("library version is referenced")

// SaveInput is one new PNG. The same sha256 returns the existing version.
type SaveInput struct {
	Kind      string
	Title     string
	Tags      []string
	ShowKey   string
	Owner     pgtype.UUID
	PNG       []byte
	Source    string
	ModelID   string
	Prompt    string
	Negative  string
	Seed      *int64
	License   string
	AssetID   pgtype.UUID
	Original  pgtype.UUID
	CreatedBy pgtype.UUID
}

// Save stores one PNG. A repeated hash does not write a second blob.
// A new hash on an existing asset inserts a version and moves the head.
func (s *Store) Save(ctx context.Context, in SaveInput) (Version, error) {
	if s == nil || s.DB == nil {
		return Version{}, errors.New("library is unavailable")
	}
	if in.Kind != "plate" && in.Kind != "clipart" {
		return Version{}, errors.New("library kind must be plate or clipart")
	}
	if err := RejectPathPayload(in.PNG); err != nil {
		return Version{}, err
	}
	img, alpha, err := DecodePNG(in.PNG)
	if err != nil {
		return Version{}, err
	}
	if in.Kind == "clipart" && OpaqueBackground(img) {
		return Version{}, ErrOpaqueBackground
	}
	sum := Hash(in.PNG)
	q := s.DB.Queries(ctx)
	if existing, err := q.GetLibraryVersionByHash(ctx, sum); err == nil && existing != nil {
		return s.versionFrom(ctx, existing)
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Version{}, err
	}
	capBytes, err := s.maxBytes(ctx)
	if err != nil {
		return Version{}, err
	}
	used, err := q.LibraryStoredBytes(ctx)
	if err != nil {
		return Version{}, err
	}
	if used+int64(len(in.PNG)) > capBytes {
		return Version{}, ErrCapExceeded
	}
	path, err := s.writePNG(sum, in.PNG)
	if err != nil {
		return Version{}, err
	}
	assetID := in.AssetID
	if !assetID.Valid {
		row, err := q.InsertLibraryAsset(ctx, &db.InsertLibraryAssetParams{
			Kind: in.Kind, Title: in.Title, Tags: tagsOrEmpty(in.Tags), ShowKey: in.ShowKey, OwnerID: in.Owner,
		})
		if err != nil {
			return Version{}, err
		}
		assetID = row.ID
	}
	next, err := q.NextLibraryVersion(ctx, assetID)
	if err != nil {
		return Version{}, err
	}
	settings, _ := json.Marshal(map[string]any{})
	row, err := q.InsertLibraryVersion(ctx, &db.InsertLibraryVersionParams{
		AssetID: assetID, Version: next, Path: path, Mime: "image/png",
		Width: int32(img.Bounds().Dx()), Height: int32(img.Bounds().Dy()),
		Bytes: int64(len(in.PNG)), Sha256: sum, HasAlpha: alpha, Source: in.Source,
		ModelID: in.ModelID, Prompt: in.Prompt, Negative: in.Negative, Seed: in.Seed,
		Settings: settings, OriginalVersionID: in.Original, License: in.License, CreatedBy: in.CreatedBy,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			again, gerr := q.GetLibraryVersionByHash(ctx, sum)
			if gerr != nil {
				return Version{}, gerr
			}
			return s.versionFrom(ctx, again)
		}
		return Version{}, err
	}
	if err = q.SetLibraryHead(ctx, &db.SetLibraryHeadParams{HeadVersionID: row.ID, ID: assetID}); err != nil {
		return Version{}, err
	}
	return s.versionFrom(ctx, row)
}

// OpenVersion implements poster.LibraryReader for one version id.
func (s *Store) OpenVersion(ctx context.Context, id string) (image.Image, error) {
	var uid pgtype.UUID
	if err := uid.Scan(strings.TrimSpace(id)); err != nil {
		return nil, ErrNotFound
	}
	row, err := s.DB.Queries(ctx).GetLibraryVersion(ctx, uid)
	if err != nil {
		return nil, ErrNotFound
	}
	f, err := os.Open(row.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return png.Decode(f)
}

// OpenMask reads a stored subject-mask PNG.
func (s *Store) OpenMask(_ context.Context, id string) (image.Image, error) {
	path := filepath.Join(s.Exports, "subject-masks", filepath.Base(id)+".png")
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return png.Decode(f)
}

// WriteMask stores one subject mask and returns its id.
func (s *Store) WriteMask(id string, img image.Image) error {
	dir := filepath.Join(s.Exports, "subject-masks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := EncodePNG(img)
	if err != nil {
		return err
	}
	final := filepath.Join(dir, filepath.Base(id)+".png")
	tmp := final + ".tmp"
	if err = os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// Search lists head versions for one owner. Empty owner lists shared rows only
// when the caller passes an invalid owner id, which matches unowned assets.
func (s *Store) Search(ctx context.Context, kind, showKey, query string, owner pgtype.UUID) ([]Version, error) {
	rows, err := s.DB.Queries(ctx).SearchLibraryAssets(ctx, &db.SearchLibraryAssetsParams{
		Kind: kind, ShowKey: showKey, OwnerID: owner, Query: sanitizeQuery(query),
	})
	if err != nil {
		return nil, err
	}
	out := make([]Version, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, Version{
			ID: row.HeadVersionID, AssetID: row.ID, Kind: row.Kind, Title: row.Title,
			Width: int(row.Width), Height: int(row.Height), Bytes: row.Bytes,
			HasAlpha: row.HasAlpha, ModelID: row.ModelID, Seed: row.Seed, SHA256: row.Sha256,
		})
	}
	return out, nil
}

// Visible returns the head version when the caller owns it or the row is shared.
func (s *Store) Visible(ctx context.Context, assetID, owner pgtype.UUID) (Version, error) {
	if s == nil || s.DB == nil {
		return Version{}, errors.New("library is unavailable")
	}
	asset, err := s.DB.Queries(ctx).GetLibraryAsset(ctx, assetID)
	if err != nil || asset == nil {
		return Version{}, ErrNotFound
	}
	if asset.OwnerID.Valid && owner.Valid && asset.OwnerID != owner {
		return Version{}, ErrNotFound
	}
	if !asset.HeadVersionID.Valid {
		return Version{}, ErrNotFound
	}
	row, err := s.DB.Queries(ctx).GetLibraryVersion(ctx, asset.HeadVersionID)
	if err != nil {
		return Version{}, ErrNotFound
	}
	return s.versionFrom(ctx, row)
}

// Archive hides a catalog row. Versions that thumbnails pin stay on disk.
func (s *Store) Archive(ctx context.Context, id pgtype.UUID) error {
	return s.DB.Queries(ctx).ArchiveLibraryAsset(ctx, id)
}

// DeleteVersion removes an unreferenced version. The head of an asset is archived instead.
func (s *Store) DeleteVersion(ctx context.Context, id pgtype.UUID) error {
	q := s.DB.Queries(ctx)
	row, err := q.GetLibraryVersion(ctx, id)
	if err != nil {
		return ErrNotFound
	}
	asset, err := q.GetLibraryAsset(ctx, row.AssetID)
	if err != nil {
		return err
	}
	if asset.HeadVersionID.Valid && asset.HeadVersionID == id {
		return errors.New("archive the library asset before deleting its head version")
	}
	ref, err := q.LibraryVersionReferenced(ctx, id.String())
	if err != nil {
		return err
	}
	if ref {
		return ErrReferenced
	}
	if err = q.DeleteLibraryVersion(ctx, id); err != nil {
		return err
	}
	if strings.TrimSpace(row.Path) != "" {
		_ = os.Remove(row.Path)
	}
	return nil
}

// CreateUpload opens a one-hour byte session. The response has no filesystem path.
func (s *Store) CreateUpload(ctx context.Context, owner pgtype.UUID) (pgtype.UUID, time.Time, int64, error) {
	capBytes, err := s.maxBytes(ctx)
	if err != nil {
		return pgtype.UUID{}, time.Time{}, 0, err
	}
	used, err := s.DB.Queries(ctx).LibraryStoredBytes(ctx)
	if err != nil {
		return pgtype.UUID{}, time.Time{}, 0, err
	}
	remain := capBytes - used
	if remain < 1 {
		return pgtype.UUID{}, time.Time{}, 0, ErrCapExceeded
	}
	exp := time.Now().Add(time.Hour)
	row, err := s.DB.Queries(ctx).InsertLibraryUpload(ctx, &db.InsertLibraryUploadParams{
		OwnerID: owner, ExpiresAt: pgtype.Timestamptz{Time: exp, Valid: true},
	})
	if err != nil {
		return pgtype.UUID{}, time.Time{}, 0, err
	}
	return row.ID, exp, remain, nil
}

// FinalizeUpload decodes, hashes, and stores the PNG.
// An expired id or a second finalize follows FinalizeState.
func (s *Store) FinalizeUpload(ctx context.Context, id pgtype.UUID, raw []byte, kind, title string, owner pgtype.UUID) (Version, error) {
	if err := RejectPathPayload(raw); err != nil {
		return Version{}, err
	}
	q := s.DB.Queries(ctx)
	up, err := q.GetLibraryUpload(ctx, id)
	if err != nil {
		return Version{}, ErrNotFound
	}
	sum := Hash(raw)
	reuse, err := FinalizeState(up.State, up.ExpiresAt.Time, time.Now(), up.Sha256, sum)
	if err != nil {
		if errors.Is(err, ErrUploadExpired) {
			_ = q.ExpireLibraryUpload(ctx, id)
		}
		return Version{}, err
	}
	if reuse && up.VersionID.Valid {
		row, err := q.GetLibraryVersion(ctx, up.VersionID)
		if err != nil {
			return Version{}, err
		}
		return s.versionFrom(ctx, row)
	}
	saved, err := s.Save(ctx, SaveInput{Kind: kind, Title: title, Owner: owner, PNG: raw, Source: "upload"})
	if err != nil {
		return Version{}, err
	}
	if _, err = q.FinishLibraryUpload(ctx, &db.FinishLibraryUploadParams{
		Size: int64(len(raw)), Mime: "image/png", Sha256: sum, VersionID: saved.ID, Path: saved.Path, ID: id,
	}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Version{}, err
	}
	return saved, nil
}

func (s *Store) versionFrom(ctx context.Context, row *db.LibraryAssetVersion) (Version, error) {
	if row == nil {
		return Version{}, ErrNotFound
	}
	asset, err := s.DB.Queries(ctx).GetLibraryAsset(ctx, row.AssetID)
	kind, title := "", ""
	if err == nil && asset != nil {
		kind, title = asset.Kind, asset.Title
	}
	return Version{
		ID: row.ID, AssetID: row.AssetID, Kind: kind, Title: title, Path: row.Path, MIME: row.Mime,
		Width: int(row.Width), Height: int(row.Height), Bytes: row.Bytes, SHA256: row.Sha256,
		HasAlpha: row.HasAlpha, Source: row.Source, ModelID: row.ModelID, Prompt: row.Prompt, Seed: row.Seed,
	}, nil
}

func (s *Store) maxBytes(ctx context.Context) (int64, error) {
	raw, err := s.DB.Queries(ctx).GetRuntimeSetting(ctx, SettingMaxBytes)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrCapUnset
		}
		return 0, err
	}
	n := runtimecfg.LibraryByteLimit(raw)
	if n == 0 {
		return 0, ErrCapUnset
	}
	return n, nil
}

func (s *Store) writePNG(sum string, raw []byte) (string, error) {
	dir := filepath.Join(s.Exports, "library")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	final := filepath.Join(dir, sum+".png")
	if _, err := os.Stat(final); err == nil {
		return final, nil
	}
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return final, nil
}

func tagsOrEmpty(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

func sanitizeQuery(q string) string {
	q = strings.TrimSpace(q)
	q = strings.ReplaceAll(q, "%", "")
	q = strings.ReplaceAll(q, "_", "")
	return q
}

// BoundsOf returns the image size. It exists so callers can log dimensions.
func BoundsOf(img image.Image) (int, int) {
	if img == nil {
		return 0, 0
	}
	b := img.Bounds()
	return b.Dx(), b.Dy()
}

// CapError formats the admin setting name when the cap is missing.
func CapError(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprint(err)
}
