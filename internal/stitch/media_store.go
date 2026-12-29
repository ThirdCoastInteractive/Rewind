package stitch

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Asset describes an immutable project-owned editor asset.
type Asset struct {
	ID        pgtype.UUID `json:"id"`
	ProjectID pgtype.UUID `json:"project_id"`
	Hash      string      `json:"hash"`
	Path      string      `json:"-"`
	MIME      string      `json:"mime"`
	Width     int         `json:"width"`
	Height    int         `json:"height"`
	Size      int64       `json:"size"`
	Kind      string      `json:"kind"`
}

// AddAsset validates, atomically writes, and records an immutable project asset.
func (s *Store) AddAsset(ctx context.Context, owner, project pgtype.UUID, r io.Reader, _ string, exportsDir string) (Asset, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Asset{}, err
	}
	defer tx.Rollback(ctx)
	a, err := addAssetTx(ctx, tx, owner, project, r, exportsDir)
	if err != nil {
		return Asset{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Asset{}, err
	}
	return a, nil
}

func addAssetTx(ctx context.Context, tx pgx.Tx, owner, project pgtype.UUID, r io.Reader, exportsDir string) (Asset, error) {
	var err error
	var exists pgtype.UUID
	if err = func() error {
		v, err := sqlcQueries(tx).MediaStoreAddAssetArgs(ctx, project, owner)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&exists, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		if err == pgx.ErrNoRows {
			return Asset{}, ErrNotFound
		}
		return Asset{}, err
	}
	b, format, hash, err := ValidateAsset(r)
	if err != nil {
		return Asset{}, err
	}
	mime := "image/" + format
	cfg, _, _ := image.DecodeConfig(bytes.NewReader(b))
	exportsDir, err = filepath.Abs(exportsDir)
	if err != nil {
		return Asset{}, err
	}
	dir := filepath.Join(exportsDir, "stitch-assets", project.String())
	if err = os.MkdirAll(dir, 0755); err != nil {
		return Asset{}, err
	}
	ext := format
	if ext == "jpeg" {
		ext = "jpg"
	}
	path := filepath.Join(dir, hash+"."+ext)
	tmp, err := os.CreateTemp(dir, ".asset-")
	if err != nil {
		return Asset{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_, writeErr := tmp.Write(b)
	closeErr := tmp.Close()
	if writeErr != nil {
		err = writeErr
	} else {
		err = closeErr
	}
	if err != nil {
		return Asset{}, err
	}
	if existing, readErr := os.ReadFile(path); readErr == nil {
		_, _, existingHash, _ := ValidateAsset(bytes.NewReader(existing))
		if existingHash != hash {
			return Asset{}, fmt.Errorf("asset hash collision")
		}
		_ = os.Remove(tmpName)
	} else if !os.IsNotExist(readErr) {
		return Asset{}, readErr
	} else if err = os.Rename(tmpName, path); err != nil {
		return Asset{}, err
	}
	var a Asset
	err = func() error {
		v, err := sqlcQueries(tx).MediaStoreAddAsset2Args(ctx, project, owner, hash, path, mime, cfg.Width, cfg.Height, int64(len(b)))
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&a.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&a.ProjectID, v.ProjectID); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Hash, v.Hash); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Path, v.Path); err != nil {
			return err
		}
		if err = sqlcAssign(&a.MIME, v.Mime); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Width, v.Width); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Height, v.Height); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Size, v.Size); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		if err == pgx.ErrNoRows {
			return Asset{}, ErrNotFound
		}
		return Asset{}, err
	}
	return a, nil
}

// GetAsset returns an asset only when it belongs to the requesting project and owner.
func (s *Store) GetAsset(ctx context.Context, owner, project, id pgtype.UUID) (Asset, error) {
	canonicalOwner, err := s.ResolveOwner(ctx, owner, project)
	if err != nil {
		return Asset{}, ErrNotFound
	}
	var a Asset
	err = func() error {
		v, err := sqlcQueries(s.db).MediaStoreGetAssetArgs(ctx, id, project, canonicalOwner)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&a.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&a.ProjectID, v.ProjectID); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Hash, v.Hash); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Path, v.Path); err != nil {
			return err
		}
		if err = sqlcAssign(&a.MIME, v.Mime); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Width, v.Width); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Height, v.Height); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Size, v.Size); err != nil {
			return err
		}
		if err = sqlcAssign(&a.Kind, v.Column9); err != nil {
			return err
		}
		return nil
	}()
	if err == pgx.ErrNoRows {
		return Asset{}, ErrNotFound
	}
	if err != nil {
		return Asset{}, err
	}
	return a, nil
}
