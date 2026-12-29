package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/imagegen"
	"thirdcoast.systems/rewind/internal/library"
)

// handleImageGen paints a plate or a keyed clipart PNG into the library.
// Photographs are not an input. There is no measured VRAM budget yet: the GPU
// lock is the admission, and an out-of-memory sidecar response waits without
// a made-up megabyte figure. A cancelled or stale lease does not publish.
func handleImageGen(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, ollama *mlcore.Ollama) error {
	if dbc == nil || job == nil {
		return errors.New("image generation job is missing")
	}
	q := dbc.Queries(ctx)
	if err := imageGenYield(ctx, q, job, ollama); err != nil {
		return err
	}
	req, err := imagegen.RequestFromCheckpoint(job.Checkpoint)
	if err != nil {
		return err
	}
	raw, err := imagegen.Generate(ctx, req, func(step, steps int) {
		_ = imageGenProgress(ctx, q, job, step, steps, nil)
	})
	if err != nil {
		if errors.Is(err, imagegen.ErrWeights) {
			return fmt.Errorf("%w: %s", mlcore.ErrWaitingModel, imagegen.InstallCommand())
		}
		if errors.Is(err, imagegen.ErrVRAM) {
			return fmt.Errorf("%w: %s", mlcore.ErrWaitingModel, imagegen.ErrVRAM.Error())
		}
		return err
	}
	active, err := q.MLJobLeaseActive(ctx, job.ID, job.LeaseToken)
	if err != nil {
		return err
	}
	if !active {
		return context.Canceled
	}
	store := library.New(dbc, envOr("EXPORTS_DIR", "/exports"))
	version, err := publishImageGen(ctx, store, req, raw)
	if err != nil {
		return err
	}
	extra := map[string]any{"library_version_id": version.ID.String(), "library_asset_id": version.AssetID.String()}
	if imagegen.UsingFixture() {
		extra["fixture"] = true
	}
	steps := imagegen.StepsFor(req.Mode)
	if err = imageGenProgress(ctx, q, job, steps, steps, extra); err != nil {
		return err
	}
	return nil
}

func imageGenYield(ctx context.Context, q *db.Queries, job *db.MlJob, ollama *mlcore.Ollama) error {
	kind, id, yield, err := gpuJobShouldYield(ctx, q, imagegen.Kind, job.Priority)
	if err != nil {
		return err
	}
	if yield {
		if err = bumpMLJobYields(ctx, q, job); err != nil {
			return err
		}
		return peerYield(kind, id, 5)
	}
	open, err := yieldForOpenCard(ctx, q, ollama)
	if err != nil {
		return err
	}
	if open {
		if err = bumpMLJobYields(ctx, q, job); err != nil {
			return err
		}
		return openCardYield(yieldBackoff(job.Checkpoint))
	}
	// Drop a resident context model before the sidecar loads. Do not call
	// admitModel: that reserves the context budget and invents an image budget.
	if ollama != nil {
		if uerr := ollama.Unload(ctx); uerr != nil {
			return uerr
		}
	}
	return nil
}

func publishImageGen(ctx context.Context, store *library.Store, req imagegen.Request, raw []byte) (library.Version, error) {
	owner := pgtype.UUID{}
	_ = owner.Scan(req.OwnerID)
	title := req.Mode
	if req.Mode == "background" {
		decoded, _, err := library.DecodePNG(raw)
		if err != nil {
			return library.Version{}, err
		}
		_ = decoded
		return store.Save(ctx, library.SaveInput{
			Kind: "plate", Title: title, Owner: owner, PNG: raw, Source: "generate",
			ModelID: imagegen.ModelID, Prompt: req.Prompt, Negative: req.Negative,
			Seed: &req.Seed, License: imagegen.LicenseName,
		})
	}
	decoded, _, err := library.DecodePNG(raw)
	if err != nil {
		return library.Version{}, err
	}
	original, err := store.Save(ctx, library.SaveInput{
		Kind: "plate", Title: title + " original", Owner: owner, PNG: raw, Source: "generate",
		ModelID: imagegen.ModelID, Prompt: req.Prompt, Negative: req.Negative,
		Seed: &req.Seed, License: imagegen.LicenseName,
	})
	if err != nil {
		return library.Version{}, err
	}
	keyed := library.KeyGreen(decoded)
	if library.OpaqueBackground(keyed) {
		return library.Version{}, library.ErrOpaqueBackground
	}
	pngBytes, err := library.EncodePNG(keyed)
	if err != nil {
		return library.Version{}, err
	}
	return store.Save(ctx, library.SaveInput{
		Kind: "clipart", Title: title, Owner: owner, PNG: pngBytes, Source: "generate",
		ModelID: imagegen.ModelID, Prompt: req.Prompt, Negative: req.Negative,
		Seed: &req.Seed, License: imagegen.LicenseName, Original: original.ID,
	})
}

func imageGenProgress(ctx context.Context, q *db.Queries, job *db.MlJob, step, steps int, extra map[string]any) error {
	if q == nil || job == nil {
		return nil
	}
	merged, err := mergeImageGenCheckpoint(job.Checkpoint, step, steps, extra)
	if err != nil {
		return err
	}
	n, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{Checkpoint: merged, ID: job.ID, LeaseToken: job.LeaseToken})
	if err != nil {
		return err
	}
	if n == 0 {
		return context.Canceled
	}
	job.Checkpoint = merged
	return nil
}

func mergeImageGenCheckpoint(raw []byte, step, steps int, extra map[string]any) ([]byte, error) {
	obj := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &obj); err != nil {
			obj = map[string]any{}
		}
	}
	obj["step"] = step
	obj["steps"] = steps
	for k, v := range extra {
		obj[k] = v
	}
	return json.Marshal(obj)
}

// imageGenMayPublish is the lease gate in front of a library insert.
func imageGenMayPublish(active bool, err error) error {
	if err != nil {
		return err
	}
	if !active {
		return context.Canceled
	}
	return nil
}
