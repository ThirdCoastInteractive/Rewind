// Package imagegen describes the SDXL-Lightning plate and clipart job.
// Inference never downloads weights. People are not an input.
package imagegen

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	// ModelID is the Hugging Face repo. It is not a style LoRA.
	ModelID = "ByteDance/SDXL-Lightning"
	// Checkpoint is the 4-step full UNet used on an SDXL base.
	Checkpoint = "sdxl_lightning_4step_unet.safetensors"
	// CheckpointSHA is the Git LFS oid published for that UNet.
	CheckpointSHA = "39a90a8a2a25c1372633c1e8eb1a96f85eab937bcb58cfc6ec9baf66242ec23c"
	// LicenseName is the model card license.
	LicenseName = "openrail++"
	// SchedulerName is the Diffusers scheduler from the model card.
	SchedulerName = "EulerDiscreteScheduler"
	// TimestepSpacing is the model card trailing setting.
	TimestepSpacing = "trailing"
	// Steps is the distilled step count for the 4-step UNet.
	Steps = 4
	// Guidance is the model card guidance_scale. Author notes that mention 1 are not used here.
	Guidance = 0
	// PromptVersion identifies this job recipe.
	PromptVersion = "sdxl-lightning-4step-v1"
	// Priority is background work so a fresh transcript is not asked to wait.
	Priority int32 = 200
	// Kind is the ml_jobs kind.
	Kind = plugin.KindImageGen
)

// FixedNegative keeps people and letters out of plates and clipart.
const FixedNegative = "person, people, face, faces, portrait, human, letters, text, words, watermark, logo"

// ClipartSuffix asks for one object on a flat green field. The Go keyer removes that field.
const ClipartSuffix = ", single object centered on a flat chroma-key green background"

// Request is one background or clipart generation. It has no image field.
type Request struct {
	Prompt    string
	Negative  string
	Seed      int64
	Width     int
	Height    int
	Mode      string
	FrameID   string
	Image     []byte
	OwnerID   string
	ProjectID string
}

// ErrPhoto is returned when a generate body includes a photograph or frame id.
var ErrPhoto = errors.New("photographic frames are not sent to image generation")

// ErrWeights is returned when the install stamp is missing.
var ErrWeights = errors.New("image generation weights are not installed")

// InstallCommand is the explicit install. Inference does not run it.
func InstallCommand() string {
	return "python3 -m imagegen.install --accept-license " + LicenseName + " --unet-sha256 " + CheckpointSHA + " --base-sha256 <sha256 from stabilityai/stable-diffusion-xl-base-1.0>"
}

// StampPath is the file the install command writes after the hashes match.
func StampPath() string {
	if p := strings.TrimSpace(os.Getenv("IMAGEGEN_STAMP")); p != "" {
		return p
	}
	return "/models/imagegen/installed.json"
}

// Installed reports whether the operator has run the install command.
func Installed() bool {
	info, err := os.Stat(StampPath())
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// Validate rejects photographs and sizes outside the unbenchmarked cap.
// 1024 is the training square. A 16:9 plate such as 1024x576 is allowed.
// 1344x768 is not a hard-coded default.
func Validate(req Request) error {
	if strings.TrimSpace(req.FrameID) != "" || len(req.Image) > 0 {
		return ErrPhoto
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return errors.New("prompt is required")
	}
	if req.Mode != "background" && req.Mode != "clipart" {
		return errors.New("mode must be background or clipart")
	}
	w, h := req.Width, req.Height
	if w == 0 && h == 0 {
		w, h = 1024, 1024
	}
	if w%64 != 0 || h%64 != 0 || w < 512 || h < 512 || w > 1024 || h > 1024 {
		return errors.New("image size must be multiples of 64 from 512 through 1024")
	}
	return nil
}

// Normalized fills the square default and the fixed negative prompt.
// A second call does not append the clipart suffix or the fixed negative again.
func Normalized(req Request) Request {
	if req.Width == 0 && req.Height == 0 {
		req.Width, req.Height = 1024, 1024
	}
	req.Mode = strings.TrimSpace(req.Mode)
	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Mode == "clipart" && !strings.Contains(req.Prompt, "chroma-key green background") {
		req.Prompt += ClipartSuffix
	}
	req.Negative = composeNegative(req.Negative)
	req.OwnerID = strings.TrimSpace(req.OwnerID)
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	return req
}

func composeNegative(extra string) string {
	extra = strings.TrimSpace(extra)
	if extra == "" || extra == FixedNegative {
		return FixedNegative
	}
	if strings.HasPrefix(extra, FixedNegative+",") {
		return extra
	}
	return FixedNegative + ", " + extra
}

// InputHash identifies one generation. The same hash is the same ml_jobs row.
func InputHash(req Request) string {
	return hashOf(Normalized(req))
}

func hashOf(req Request) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		req.Prompt, req.Negative, strconv.FormatInt(req.Seed, 10),
		strconv.Itoa(req.Width), strconv.Itoa(req.Height), req.Mode,
	}, "\n")))
	return hex.EncodeToString(sum[:])
}

// StepsFor is 4 scheduler steps, plus one matte step for clipart.
func StepsFor(mode string) int {
	if mode == "clipart" {
		return Steps + 1
	}
	return Steps
}

// RequestCheckpoint is the queued request. It is not a progress percent.
func RequestCheckpoint(req Request) ([]byte, error) {
	req = Normalized(req)
	return json.Marshal(map[string]any{
		"prompt": req.Prompt, "negative": req.Negative, "seed": req.Seed,
		"width": req.Width, "height": req.Height, "mode": req.Mode,
		"steps": StepsFor(req.Mode), "step": 0,
		"owner_id": req.OwnerID, "project_id": req.ProjectID,
	})
}

// RequestFromCheckpoint reads the request stored on an image_gen row.
func RequestFromCheckpoint(raw []byte) (Request, error) {
	var body struct {
		Prompt    string `json:"prompt"`
		Negative  string `json:"negative"`
		Seed      int64  `json:"seed"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Mode      string `json:"mode"`
		OwnerID   string `json:"owner_id"`
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return Request{}, errors.New("image generation request is missing")
	}
	req := Request{
		Prompt: body.Prompt, Negative: body.Negative, Seed: body.Seed,
		Width: body.Width, Height: body.Height, Mode: body.Mode,
		OwnerID: body.OwnerID, ProjectID: body.ProjectID,
	}
	if strings.TrimSpace(req.Prompt) == "" || (req.Mode != "background" && req.Mode != "clipart") {
		return Request{}, errors.New("image generation request is missing")
	}
	return req, nil
}

// Enqueue inserts an image_gen job or returns the row that already has this identity.
// A cancelled row is returned as-is until an explicit requeue.
func Enqueue(ctx context.Context, q *db.Queries, video pgtype.UUID, req Request) (*db.MlJob, error) {
	if q == nil {
		return nil, errors.New("image generation queue is unavailable")
	}
	if err := Validate(req); err != nil {
		return nil, err
	}
	req = Normalized(req)
	hash := hashOf(req)
	if err := q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{
		VideoID: video, Kind: Kind, Priority: Priority,
		ModelDigest: CheckpointSHA, PromptVersion: PromptVersion, InputHash: hash,
	}); err != nil {
		return nil, err
	}
	row, err := q.GetImageGenByIdentity(ctx, &db.GetImageGenByIdentityParams{
		ModelDigest: CheckpointSHA, PromptVersion: PromptVersion, InputHash: hash, VideoID: video,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("image generation job was not stored")
		}
		return nil, err
	}
	if len(bytesTrim(row.Checkpoint)) == 0 || string(row.Checkpoint) == "{}" || string(row.Checkpoint) == "null" {
		raw, merr := RequestCheckpoint(req)
		if merr != nil {
			return nil, merr
		}
		if err = q.SetMLJobCheckpointIfEmpty(ctx, &db.SetMLJobCheckpointIfEmptyParams{Checkpoint: raw, ID: row.ID}); err != nil {
			return nil, err
		}
		row.Checkpoint = raw
	}
	return row, nil
}

func bytesTrim(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}

// Readiness is the editor catalog for this model. Installed is the stamp file.
func Readiness() map[string]any {
	return map[string]any{
		"model_id":         ModelID,
		"checkpoint":       Checkpoint,
		"license":          LicenseName,
		"scheduler":        SchedulerName,
		"timestep_spacing": TimestepSpacing,
		"steps":            Steps,
		"guidance_scale":   Guidance,
		"max_side":         1024,
		"installed":        Installed(),
		"install":          InstallCommand(),
	}
}
