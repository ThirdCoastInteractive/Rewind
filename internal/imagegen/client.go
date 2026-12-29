package imagegen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ErrVRAM is an out-of-memory stop. The text matches the existing wait_reason
// rule and does not invent a megabyte budget.
var ErrVRAM = errors.New("free VRAM is below the image card; wait_reason=vram")

// Generate asks the local sidecar for one PNG. IMAGEGEN_FIXTURE=1 skips HTTP.
// People are not sent. The sidecar does not download weights.
func Generate(ctx context.Context, req Request, onStep func(step, steps int)) ([]byte, error) {
	req = Normalized(req)
	steps := StepsFor(req.Mode)
	if os.Getenv("IMAGEGEN_FIXTURE") == "1" {
		for step := 1; step <= steps; step++ {
			if onStep != nil {
				onStep(step, steps)
			}
		}
		return FixturePNG(req)
	}
	if !Installed() {
		return nil, fmt.Errorf("%w: %s", ErrWeights, InstallCommand())
	}
	body, err := json.Marshal(map[string]any{
		"prompt": req.Prompt, "negative": req.Negative, "seed": req.Seed,
		"width": req.Width, "height": req.Height, "mode": req.Mode,
		"steps": Steps, "guidance_scale": Guidance,
	})
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(strings.TrimSpace(os.Getenv("IMAGEGEN_URL")), "/")
	if url == "" {
		url = "http://127.0.0.1:3008"
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/generate", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 20 * time.Minute}
	res, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusServiceUnavailable {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return nil, sidecarUnavailable(raw)
	}
	if res.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return nil, fmt.Errorf("image generation status %d: %s", res.StatusCode, strings.TrimSpace(string(raw)))
	}
	return readGenerateStream(res.Body, steps, onStep)
}

func sidecarUnavailable(raw []byte) error {
	text := string(raw)
	if strings.Contains(strings.ToLower(text), "out of memory") || strings.Contains(text, "wait_reason=vram") || strings.Contains(strings.ToLower(text), "vram") {
		return ErrVRAM
	}
	if strings.Contains(text, "not installed") || strings.Contains(text, "weights") {
		return fmt.Errorf("%w: %s", ErrWeights, InstallCommand())
	}
	return fmt.Errorf("%w: %s", ErrWeights, strings.TrimSpace(text))
}

func readGenerateStream(r io.Reader, steps int, onStep func(step, steps int)) ([]byte, error) {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 64*1024), 16<<20)
	var png []byte
	for scan.Scan() {
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg struct {
			Step  int    `json:"step"`
			Steps int    `json:"steps"`
			PNG   string `json:"png_b64"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			return nil, err
		}
		if msg.Error != "" {
			if strings.Contains(strings.ToLower(msg.Error), "out of memory") || strings.Contains(msg.Error, "vram") {
				return nil, ErrVRAM
			}
			return nil, errors.New(msg.Error)
		}
		if msg.Step > 0 && onStep != nil {
			total := msg.Steps
			if total < 1 {
				total = steps
			}
			onStep(msg.Step, total)
		}
		if msg.PNG != "" {
			decoded, err := base64.StdEncoding.DecodeString(msg.PNG)
			if err != nil {
				return nil, err
			}
			png = decoded
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	if len(png) == 0 {
		return nil, errors.New("image generation returned no png")
	}
	return png, nil
}

// FixturePNG is a deterministic stand-in. It does not claim a GPU ran.
// Clipart is a green field with one red pixel so the keyer can punch a hole.
func FixturePNG(req Request) ([]byte, error) {
	req = Normalized(req)
	w, h := req.Width, req.Height
	if w < 8 {
		w = 8
	}
	if h < 8 {
		h = 8
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := color.RGBA{R: 20, G: 24, B: 80, A: 255}
	if req.Mode == "clipart" {
		fill = color.RGBA{R: 0, G: 255, B: 0, A: 255}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	if req.Mode == "clipart" {
		img.SetRGBA(w/2, h/2, color.RGBA{R: 220, G: 30, B: 30, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UsingFixture reports the test path. A fixture result must say so in the checkpoint.
func UsingFixture() bool {
	return os.Getenv("IMAGEGEN_FIXTURE") == "1"
}
