// Package vision connects timestamped Rewind media to a private inference service.
package vision

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/png"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"time"
)

// CLIPModel is the pinned visual/text embedding family.
const CLIPModel = "ViT-B-32__openai"

// FaceModel is the explicitly installed face detection and embedding model.
const FaceModel = "antelopev2"

// SubjectModel is the person-segmentation model registered in services/vision/models.py.
// It is not the face detector, and it is not installed until its license is accepted.
const SubjectModel = "mediapipe_selfie_segmentation"

// Client never downloads models or sends original media files to inference.
type Client struct {
	URL, Token string
	HTTP       *http.Client
}

// Model describes an installed, immutable inference recipe.
type Model struct {
	Name        string `json:"name"`
	Ready       bool   `json:"ready"`
	Fingerprint string `json:"fingerprint"`
	Dimensions  int    `json:"dimensions"`
	Recipe      string `json:"recipe"`
	Revision    string `json:"revision"`
	License     string `json:"license"`
	Capability  string `json:"capability"`
	Error       string `json:"error,omitempty"`
	Cause       string `json:"cause,omitempty"`
}

// Capabilities describes available models and providers.
type Capabilities struct {
	Models    []Model  `json:"models"`
	Providers []string `json:"providers"`
}

// Prediction is compatible with the CLIP response.
type Prediction struct {
	CLIP   string `json:"clip"`
	Faces  []Face `json:"facial-recognition"`
	Width  int    `json:"imageWidth"`
	Height int    `json:"imageHeight"`
}

// Face is a face detection returned in the uploaded image's pixel coordinates.
type Face struct {
	Box       map[string]int `json:"boundingBox"`
	Embedding string         `json:"embedding"`
	Score     float64        `json:"score"`
}

// SubjectMask is the grayscale PNG person mask for one frame.
// PNG byte value 0 is background and 255 is the person. Width and Height match the frame.
type SubjectMask struct {
	VideoID   string
	Timestamp float64
	Model     string
	Width     int
	Height    int
	PNG       []byte
}

// BatchItem preserves the caller's identifier even when an individual image fails.
type BatchItem struct {
	ID     string          `json:"id"`
	Result Prediction      `json:"result"`
	Error  json.RawMessage `json:"error,omitempty"`
}

// FromEnv creates the configured service client; an empty URL disables background indexing.
func FromEnv() *Client {
	return &Client{URL: strings.TrimRight(os.Getenv("VISION_URL"), "/"), Token: os.Getenv("VISION_TOKEN")}
}
func (c *Client) request(ctx context.Context, path, contentType string, body io.Reader, out any) error {
	_, raw, err := c.exchange(ctx, path, contentType, body, 8<<20)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (c *Client) exchange(ctx context.Context, path, contentType string, body io.Reader, limit int64) (http.Header, []byte, error) {
	if c.URL == "" {
		return nil, nil, fmt.Errorf("waiting_model: VISION_URL is not configured")
	}
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	req, e := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if e != nil {
		return nil, nil, e
	}
	req.Header.Set("Content-Type", contentType)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 150 * time.Second}
	}
	resp, e := hc.Do(req)
	if e != nil {
		return nil, nil, e
	}
	defer resp.Body.Close()
	raw, e := io.ReadAll(io.LimitReader(resp.Body, limit))
	if e != nil {
		return nil, nil, e
	}
	if resp.StatusCode != 200 {
		return resp.Header, raw, fmt.Errorf("vision HTTP %d: %.1200s", resp.StatusCode, raw)
	}
	return resp.Header, raw, nil
}

// Capabilities returns readiness without warming any GPU models.
func (c *Client) Capabilities(ctx context.Context) (Capabilities, error) {
	var out Capabilities
	e := c.request(ctx, "/v1/capabilities", "", nil, &out)
	return out, e
}

// Release drains inference and waits for the GPU child process to exit.
// An unreachable vision host is treated as already released so Ollama work
// can proceed when visual indexing is not deployed.
func (c *Client) Release(ctx context.Context) error {
	if c.URL == "" {
		return nil
	}
	var out struct {
		Released bool `json:"released"`
	}
	if e := c.request(ctx, "/v1/runtime/release", "application/json", strings.NewReader("{}"), &out); e != nil {
		return nil
	}
	if !out.Released {
		return fmt.Errorf("vision GPU release not acknowledged")
	}
	return nil
}
func entries(text bool) string {

	kind := "visual"
	if text {
		kind = "textual"
	}
	return fmt.Sprintf(`{"clip":{"%s":{"modelName":"ViT-B-32__openai"}}}`, kind)
}

func faceEntries() string {
	return fmt.Sprintf(`{"facial-recognition":{"detection":{"modelName":%q,"options":{"minScore":0.7}},"recognition":{"modelName":%q}}}`, FaceModel, FaceModel)
}

// DetectFaces runs the installed face detector on one supplied frame.
// It does not install, download, or accept a model license.
func (c *Client) DetectFaces(ctx context.Context, image []byte) (Prediction, error) {
	if len(image) == 0 || len(image) > 8<<20 {
		return Prediction{}, fmt.Errorf("face image is empty or exceeds 8 MiB")
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("entries", faceEntries()); err != nil {
		return Prediction{}, err
	}
	p, err := w.CreateFormFile("image", "frame.jpg")
	if err != nil {
		return Prediction{}, err
	}
	if _, err = p.Write(image); err != nil {
		return Prediction{}, err
	}
	if err = w.Close(); err != nil {
		return Prediction{}, err
	}
	var out Prediction
	err = c.request(ctx, "/predict", w.FormDataContentType(), &body, &out)
	return out, err
}

// SubjectMask requests the person mask for one video frame.
// The caller supplies the exact frame at timestamp. It does not install the
// segmenter, accept a license, or replace a missing model with a face ellipse.
func (c *Client) SubjectMask(ctx context.Context, videoID string, timestamp float64, imageBytes []byte) (SubjectMask, error) {
	if strings.TrimSpace(videoID) == "" || len(videoID) > 128 || strings.ContainsAny(videoID, " \t\r\n/\\") {
		return SubjectMask{}, fmt.Errorf("video_id is required")
	}
	if math.IsNaN(timestamp) || math.IsInf(timestamp, 0) || timestamp < 0 {
		return SubjectMask{}, fmt.Errorf("timestamp is required")
	}
	if len(imageBytes) == 0 || len(imageBytes) > 8<<20 {
		return SubjectMask{}, fmt.Errorf("subject image is empty or exceeds 8 MiB")
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("video_id", videoID); err != nil {
		return SubjectMask{}, err
	}
	if err := w.WriteField("timestamp", strconv.FormatFloat(timestamp, 'f', -1, 64)); err != nil {
		return SubjectMask{}, err
	}
	part, err := w.CreateFormFile("image", "frame.jpg")
	if err != nil {
		return SubjectMask{}, err
	}
	if _, err = part.Write(imageBytes); err != nil {
		return SubjectMask{}, err
	}
	if err = w.Close(); err != nil {
		return SubjectMask{}, err
	}
	header, raw, err := c.exchange(ctx, "/v1/subject-mask", w.FormDataContentType(), &body, 24<<20)
	if err != nil {
		return SubjectMask{}, err
	}
	if !strings.HasPrefix(header.Get("Content-Type"), "image/png") || !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		return SubjectMask{}, fmt.Errorf("vision subject mask is not a png")
	}
	if header.Get("X-Vision-Model") != SubjectModel {
		return SubjectMask{}, fmt.Errorf("vision subject mask model is %s, want %s", header.Get("X-Vision-Model"), SubjectModel)
	}
	if header.Get("X-Vision-Video-Id") != videoID {
		return SubjectMask{}, fmt.Errorf("vision subject mask video id mismatch")
	}
	if header.Get("X-Vision-Mask-Encoding") != "grayscale-png" {
		return SubjectMask{}, fmt.Errorf("vision subject mask encoding is not grayscale-png")
	}
	gotT, err := strconv.ParseFloat(header.Get("X-Vision-Timestamp"), 64)
	if err != nil || math.Abs(gotT-timestamp) > 1e-4 {
		return SubjectMask{}, fmt.Errorf("vision subject mask timestamp mismatch")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != "png" || cfg.Width <= 0 || cfg.Height <= 0 || !grayscaleConfig(cfg) {
		return SubjectMask{}, fmt.Errorf("vision subject mask is not a grayscale png")
	}
	if width := header.Get("X-Vision-Width"); width != "" && width != strconv.Itoa(cfg.Width) {
		return SubjectMask{}, fmt.Errorf("vision subject mask width mismatch")
	}
	if height := header.Get("X-Vision-Height"); height != "" && height != strconv.Itoa(cfg.Height) {
		return SubjectMask{}, fmt.Errorf("vision subject mask height mismatch")
	}
	return SubjectMask{VideoID: videoID, Timestamp: timestamp, Model: SubjectModel, Width: cfg.Width, Height: cfg.Height, PNG: raw}, nil
}

func grayscaleConfig(cfg image.Config) bool {
	switch cfg.ColorModel {
	case color.GrayModel, color.Gray16Model, color.AlphaModel, color.Alpha16Model:
		return true
	default:
		return false
	}
}

// Predict encodes an interactive text or image query on CPU.
func (c *Client) Predict(ctx context.Context, text string, image []byte) (Prediction, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("entries", entries(image == nil))
	if image != nil {
		p, e := w.CreateFormFile("image", "reference.jpg")
		if e != nil {
			return Prediction{}, e
		}
		_, _ = p.Write(image)
	} else {
		_ = w.WriteField("text", text)
	}
	_ = w.Close()
	var out Prediction
	e := c.request(ctx, "/predict", w.FormDataContentType(), &body, &out)
	return out, e
}

// Batch indexes bounded images on the selected inference provider.
func (c *Client) Batch(ctx context.Context, ids []string, images [][]byte) ([]BatchItem, error) {
	return c.batch(ctx, ids, images, entries(false), "vision")
}

// BatchFaces runs the explicitly installed face detection and embedding recipe.
func (c *Client) BatchFaces(ctx context.Context, ids []string, images [][]byte) ([]BatchItem, error) {
	return c.batch(ctx, ids, images, faceEntries(), "face")
}

func (c *Client) batch(ctx context.Context, ids []string, images [][]byte, recipe, label string) ([]BatchItem, error) {
	if len(ids) < 1 || len(ids) > 32 || len(ids) != len(images) {
		return nil, fmt.Errorf("invalid %s batch", label)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("entries", recipe)
	device := runtimecfg.String(ctx, "vision.device")
	if device == "" {
		device = "cpu"
	}
	_ = w.WriteField("device", device)
	raw, _ := json.Marshal(ids)
	_ = w.WriteField("ids", string(raw))
	for _, img := range images {
		p, e := w.CreateFormFile("images", "frame.jpg")
		if e != nil {
			return nil, e
		}
		_, _ = p.Write(img)
	}
	_ = w.Close()
	if body.Len() > 24<<20 {
		return nil, fmt.Errorf("%s batch exceeds byte limit", label)
	}
	var out struct {
		Results []BatchItem `json:"results"`
	}
	e := c.request(ctx, "/v1/predict-batch", w.FormDataContentType(), &body, &out)
	if e != nil {
		return nil, e
	}
	if len(out.Results) != len(ids) {
		return nil, fmt.Errorf("vision returned incomplete %s batch", label)
	}
	for i, r := range out.Results {
		if r.ID != ids[i] {
			return nil, fmt.Errorf("vision returned mismatched %s batch IDs", label)
		}
	}
	return out.Results, nil
}

// Normalize validates an embedding and returns a unit-length pgvector input.
func Normalize(raw string) (string, error) {
	var v []float64
	if e := json.Unmarshal([]byte(raw), &v); e != nil {
		return "", e
	}
	if len(v) != 512 {
		return "", fmt.Errorf("expected 512-dimensional embedding")
	}
	var norm float64
	for _, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", fmt.Errorf("nonfinite embedding")
		}
		norm += x * x
	}
	if norm <= 0 || math.IsInf(norm, 0) {
		return "", fmt.Errorf("invalid embedding norm")
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] /= norm
	}
	b, e := json.Marshal(v)
	return string(b), e
}
