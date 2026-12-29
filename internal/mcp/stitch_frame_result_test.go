package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchFrameReadyReturnsPNG(t *testing.T) {
	path, rawPNG := writeStitchFramePNG(t)
	doc := map[string]any{
		"document": map[string]any{
			"width":  1080,
			"height": 1920,
			"segments": []any{
				map[string]any{"start_us": 0, "duration_us": 1_000_000, "layout": map[string]any{"mode": "single_speaker", "crops": []any{map[string]any{"x": 0, "y": 0, "width": 1, "height": 1}}}},
			},
		},
		"resolved": []any{
			map[string]any{"type": "gap", "start_us": 0, "duration_us": 500_000},
			map[string]any{"type": "clip", "start_us": 500_000, "duration_us": 1_500_000, "layout": map[string]any{
				"mode":  "screen_hosts",
				"crops": []any{map[string]any{"x": 0, "y": 0, "width": 1, "height": 0.7}, map[string]any{"x": 0, "y": 0.7, "width": 0.5, "height": 0.3}, map[string]any{"x": 0.5, "y": 0.7, "width": 0.5, "height": 0.3}},
			}},
		},
		"options": map[string]any{"frame_time_us": 100_000},
	}
	res, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, doc, 600_000), stitchFrameRawBudget)
	if err != nil || res.IsError {
		t.Fatalf("status failed: %v", err)
	}
	body, img := decodeStitchFrame(t, res)
	if img == nil || img.MIMEType != "image/png" || !bytes.Equal(img.Data, rawPNG) {
		t.Fatalf("png content %#v", img)
	}
	wire, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Content []struct {
			Type     string `json:"type"`
			MIMEType string `json:"mimeType"`
			Data     string `json:"data"`
		} `json:"content"`
	}
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Content) != 2 || decoded.Content[1].Type != "image" || decoded.Content[1].MIMEType != "image/png" {
		t.Fatalf("wire %#v", decoded.Content)
	}
	got, err := base64.StdEncoding.DecodeString(decoded.Content[1].Data)
	if err != nil || !bytes.Equal(got, rawPNG) {
		t.Fatal("PNG was double encoded or corrupted")
	}
	if body["width"] != float64(1080) || body["height"] != float64(1920) {
		t.Fatalf("canvas %#v %#v", body["width"], body["height"])
	}
	layout, _ := body["layout"].(map[string]any)
	if layout["mode"] != "screen_hosts" {
		t.Fatalf("layout %#v", body["layout"])
	}
	crops, _ := layout["crops"].([]any)
	if len(crops) != 3 {
		t.Fatalf("crops %#v", layout["crops"])
	}
	if _, ok := body["error"]; ok {
		t.Fatalf("unexpected error %#v", body["error"])
	}
	if _, ok := body["size_bytes"]; ok {
		t.Fatalf("frame size %#v", body["size_bytes"])
	}

	gap, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, doc, 100_000), stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	gapBody, gapImg := decodeStitchFrame(t, gap)
	if gapImg == nil {
		t.Fatal("missing png in gap")
	}
	if _, ok := gapBody["layout"]; ok {
		t.Fatalf("invented layout in gap %#v", gapBody["layout"])
	}
	if gapBody["width"] != float64(1080) || gapBody["height"] != float64(1920) {
		t.Fatalf("gap canvas %#v", gapBody)
	}

	fromSnap, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, doc, 0), stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	snapBody, _ := decodeStitchFrame(t, fromSnap)
	if _, ok := snapBody["layout"]; ok {
		t.Fatalf("frame 0 should stay in the gap, got %#v", snapBody["layout"])
	}
	doc["options"] = map[string]any{"frame_time_us": 600_000}
	fromOpts, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, doc, 0), stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	optBody, _ := decodeStitchFrame(t, fromOpts)
	optLayout, _ := optBody["layout"].(map[string]any)
	if optLayout["mode"] != "screen_hosts" {
		t.Fatalf("snapshot frame time layout %#v", optBody["layout"])
	}
}

func TestReadyFrameAssetURLSignedUnderOneHour(t *testing.T) {
	t.Setenv("SESSION_SECRET", "frame-url-secret")
	path, _ := writeStitchFramePNG(t)
	id := uuid.New()
	job := stitchFrameJob(t, path, map[string]any{"document": map[string]any{"width": 8, "height": 4}}, 0)
	job.ID = pgtype.UUID{Bytes: id, Valid: true}
	before := time.Now().Unix()
	res, _, err := stitchRenderStatusResult(job, stitchFrameRawBudget)
	if err != nil || res.IsError {
		t.Fatal(err)
	}
	after := time.Now().Unix()
	body, img := decodeStitchFrame(t, res)
	if img == nil {
		t.Fatal("missing png")
	}
	rawURL, _ := body["asset_url"].(string)
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/api/stitch/"+id.String()+"/stream" {
		t.Fatalf("path %s", u.Path)
	}
	exp, err := strconv.ParseInt(u.Query().Get("exp"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if exp < before+int64(stitchFrameURLTTL/time.Second) || exp > after+int64(stitchFrameURLTTL/time.Second) {
		t.Fatalf("expiry %d outside one hour of %d..%d", exp, before, after)
	}
	sig := u.Query().Get("sig")
	if !ValidStitchFrameSignature(id.String(), u.Query().Get("exp"), sig, time.Unix(before, 0)) {
		t.Fatal("signed asset_url rejected")
	}
	if ValidStitchFrameSignature(id.String(), u.Query().Get("exp"), sig, time.Unix(exp, 0)) {
		t.Fatal("signature still valid at expiry")
	}

	video := mcpRenderJobResponse(stitch.RenderJob{ID: job.ID, Kind: "export", Status: "ready", MIME: "video/mp4", AssetURL: "/api/stitch/x/stream"})
	videoURL, _ := video["asset_url"].(string)
	videoParsed, parseErr := url.Parse(videoURL)
	if parseErr != nil || !ValidStitchAssetSignature(id.String(), "export", videoParsed.Query().Get("exp"), videoParsed.Query().Get("sig"), time.Now()) {
		t.Fatalf("video URL was not signed: %s", videoURL)
	}
	queued := mcpRenderJobResponse(stitch.RenderJob{ID: job.ID, Kind: "frame", Status: "queued", MIME: "image/png", AssetURL: "/api/stitch/x/stream"})
	queuedURL, _ := queued["asset_url"].(string)
	if queuedURL != "/api/stitch/"+id.String()+"/stream" {
		t.Fatalf("queued frame url %s", queuedURL)
	}
}

func TestStitchFrameDocumentSegmentsAndBareCanvas(t *testing.T) {
	path, _ := writeStitchFramePNG(t)
	doc := map[string]any{
		"document": map[string]any{
			"width":  640,
			"height": 360,
			"segments": []any{
				map[string]any{"start_us": 0, "duration_us": 2_000_000, "layout": map[string]any{"mode": "two_speakers"}},
			},
		},
	}
	res, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, doc, 1_000_000), stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	body, img := decodeStitchFrame(t, res)
	if img == nil || body["width"] != float64(640) || body["height"] != float64(360) {
		t.Fatalf("document canvas %#v img %#v", body, img)
	}
	layout, _ := body["layout"].(map[string]any)
	if layout["mode"] != "two_speakers" {
		t.Fatalf("layout %#v", body["layout"])
	}

	bare := map[string]any{
		"width":  1080,
		"height": 1920,
		"segments": []any{
			map[string]any{"start_us": 0, "duration_us": 1_000, "layout": map[string]any{"mode": "preserve_scene"}},
		},
	}
	bareRes, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, bare, 0), stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	bareBody, _ := decodeStitchFrame(t, bareRes)
	bareLayout, _ := bareBody["layout"].(map[string]any)
	if bareBody["width"] != float64(1080) || bareBody["height"] != float64(1920) || bareLayout["mode"] != "preserve_scene" {
		t.Fatalf("bare %#v", bareBody)
	}
}

func TestStitchFrameOmitsUnknownCanvas(t *testing.T) {
	path, _ := writeStitchFramePNG(t)
	doc := map[string]any{
		"document": map[string]any{
			"width":  0,
			"height": 0,
			"segments": []any{
				map[string]any{"start_us": 0, "duration_us": 1_000, "layout": map[string]any{"mode": "preserve_scene"}},
			},
		},
	}
	res, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, doc, 0), stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	body, img := decodeStitchFrame(t, res)
	if img == nil {
		t.Fatal("missing png")
	}
	if _, ok := body["width"]; ok {
		t.Fatalf("invented width %#v", body["width"])
	}
	if _, ok := body["height"]; ok {
		t.Fatalf("invented height %#v", body["height"])
	}
	layout, _ := body["layout"].(map[string]any)
	if layout["mode"] != "preserve_scene" {
		t.Fatalf("layout %#v", body["layout"])
	}
	partial := map[string]any{"document": map[string]any{"width": 0, "height": 360, "segments": []any{}}}
	partialRes, _, err := stitchRenderStatusResult(stitchFrameJob(t, path, partial, 0), stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	partialBody, _ := decodeStitchFrame(t, partialRes)
	if _, ok := partialBody["width"]; ok || partialBody["height"] != float64(360) {
		t.Fatalf("partial canvas %#v", partialBody)
	}
}

func TestStitchFrameTooLargeKeepsStatus(t *testing.T) {
	t.Setenv("SESSION_SECRET", "frame-inline-budget-test")
	path, rawPNG := writeStitchFramePNG(t)
	doc := map[string]any{"document": map[string]any{"width": 1080, "height": 1920, "segments": []any{
		map[string]any{"start_us": 0, "duration_us": 1_000, "layout": map[string]any{"mode": "single_speaker"}},
	}}}
	job := stitchFrameJob(t, path, doc, 0)
	job.ID = pgtype.UUID{Bytes: uuid.MustParse("11111111-1111-4111-8111-111111111111"), Valid: true}
	res, _, err := stitchRenderStatusResult(job, len(rawPNG)-1)
	if err != nil || res.IsError {
		t.Fatalf("status should not fail: %v isError %v", err, res != nil && res.IsError)
	}
	if len(res.Content) != 1 {
		t.Fatalf("attached oversized image: %d", len(res.Content))
	}
	body, _ := decodeStitchFrame(t, res)
	errText, _ := body["error"].(string)
	if errText != stitchFrameTooLarge {
		t.Fatalf("error %#v", body["error"])
	}
	if body["status"] != "ready" || body["width"] != float64(1080) || body["height"] != float64(1920) {
		t.Fatalf("fields %#v", body)
	}
	assetURL, _ := body["asset_url"].(string)
	parsed, parseErr := url.Parse(assetURL)
	if parseErr != nil || parsed.Path != "/api/stitch/11111111-1111-4111-8111-111111111111/stream" || !ValidStitchAssetSignature(job.ID.String(), "frame", parsed.Query().Get("exp"), parsed.Query().Get("sig"), time.Now()) {
		t.Fatalf("oversized frame should retain a signed asset_url: %q err=%v", assetURL, parseErr)
	}
	layout, _ := body["layout"].(map[string]any)
	if layout["mode"] != "single_speaker" {
		t.Fatalf("layout %#v", body["layout"])
	}

	missing := stitchFrameJob(t, filepath.Join(t.TempDir(), "gone.png"), doc, 0)
	missingRes, _, err := stitchRenderStatusResult(missing, stitchFrameRawBudget)
	if err != nil || missingRes.IsError || len(missingRes.Content) != 1 {
		t.Fatalf("missing file failed: %v", err)
	}
	missingBody, _ := decodeStitchFrame(t, missingRes)
	if missingBody["error"] != stitchFrameMissing || missingBody["width"] != float64(1080) {
		t.Fatalf("missing %#v", missingBody)
	}

	notPNG := filepath.Join(t.TempDir(), "frame.png")
	if err := os.WriteFile(notPNG, []byte("not a png"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := stitchFrameJob(t, notPNG, doc, 0)
	bad.Error = "render failed"
	badRes, _, err := stitchRenderStatusResult(bad, stitchFrameRawBudget)
	if err != nil || badRes.IsError {
		t.Fatal(err)
	}
	badBody, _ := decodeStitchFrame(t, badRes)
	if badBody["error"] != "render failed" || badBody["image_error"] != stitchFrameMissing {
		t.Fatalf("clobbered error %#v", badBody)
	}
}

func TestReadStitchFramePNGInlineBudgetBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
		want string
	}{
		{name: "exact budget is inline", size: stitchFrameRawBudget},
		{name: "over budget is rejected", size: stitchFrameRawBudget + 1, want: stitchFrameTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "frame.png")
			data := make([]byte, tc.size)
			copy(data, pngSignature)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			got, reason := readStitchFramePNG(path, stitchFrameRawBudget)
			if reason != tc.want {
				t.Fatalf("reason=%q want %q", reason, tc.want)
			}
			if tc.want == "" && len(got) != stitchFrameRawBudget {
				t.Fatalf("inline size=%d want %d", len(got), stitchFrameRawBudget)
			}
			if tc.want != "" && got != nil {
				t.Fatalf("over-budget data was returned: %d bytes", len(got))
			}
		})
	}
}

func TestStitchFrameQueuedAndExportStayJSON(t *testing.T) {
	path, _ := writeStitchFramePNG(t)
	docRaw, err := json.Marshal(map[string]any{"document": map[string]any{"width": 1080, "height": 1920}})
	if err != nil {
		t.Fatal(err)
	}
	queued := stitch.RenderJob{Kind: "frame", Status: "queued", MIME: "image/png", FilePath: path, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	assertSameStatusJSON(t, queued)
	running := stitch.RenderJob{Kind: "export", Status: "running", MIME: "video/mp4", FilePath: path, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	assertSameStatusJSON(t, running)
	pending := stitch.RenderJob{Kind: "preview", Status: "queued", MIME: "video/mp4", FilePath: path, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	assertSameStatusJSON(t, pending)
	missing := stitch.RenderJob{Kind: "export", Status: "ready", MIME: "video/mp4", FilePath: filepath.Join(t.TempDir(), "gone.mp4"), Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	assertSameStatusJSON(t, missing)
	blank := stitch.RenderJob{Kind: "preview", Status: "ready", MIME: "video/webm", FilePath: "  ", Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	assertSameStatusJSON(t, blank)
}

func TestStitchFramePreviewAndExportReturnBytes(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("not a real mp4")
	path := filepath.Join(dir, "out.mp4")
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	docRaw := []byte(`{"document":{"width":1080,"height":1920}}`)
	for _, kind := range []string{"preview", "export"} {
		job := stitch.RenderJob{Kind: kind, Status: "ready", MIME: "video/mp4", FilePath: path, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
		res, _, err := stitchRenderStatusResult(job, stitchFrameRawBudget)
		if err != nil || res.IsError {
			t.Fatalf("%s status failed: %v", kind, err)
		}
		if len(res.Content) != 2 {
			t.Fatalf("%s content %d", kind, len(res.Content))
		}
		body := decodeStitchStatus(t, res)
		if body["status"] != "ready" || body["kind"] != kind || body["mime"] != "video/mp4" {
			t.Fatalf("%s fields %#v", kind, body)
		}
		if body["size_bytes"] != float64(len(payload)) {
			t.Fatalf("%s size %#v", kind, body["size_bytes"])
		}
		if _, ok := body["error"]; ok {
			t.Fatalf("%s error %#v", kind, body["error"])
		}
		if _, ok := body["width"]; ok {
			t.Fatalf("%s invented canvas %#v", kind, body["width"])
		}
		block, ok := res.Content[1].(*mcpsdk.EmbeddedResource)
		if !ok || block.Resource == nil || block.Resource.MIMEType != "video/mp4" || !bytes.Equal(block.Resource.Blob, payload) {
			t.Fatalf("%s block %#v", kind, res.Content[1])
		}
		wire, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type     string `json:"type"`
				Resource struct {
					MIMEType string `json:"mimeType"`
					Blob     string `json:"blob"`
				} `json:"resource"`
			} `json:"content"`
		}
		if err := json.Unmarshal(wire, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.IsError || len(decoded.Content) != 2 || decoded.Content[1].Type != "resource" || decoded.Content[1].Resource.MIMEType != "video/mp4" {
			t.Fatalf("%s wire %#v", kind, decoded)
		}
		got, err := base64.StdEncoding.DecodeString(decoded.Content[1].Resource.Blob)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatal("media was double encoded or corrupted")
		}
	}

	webm := stitch.RenderJob{Kind: "export", Status: "ready", MIME: "video/webm", FilePath: path, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	webmRes, _, err := stitchRenderStatusResult(webm, stitchFrameRawBudget)
	if err != nil || webmRes.IsError {
		t.Fatal(err)
	}
	webmBlock, ok := webmRes.Content[1].(*mcpsdk.EmbeddedResource)
	if !ok || webmBlock.Resource.MIMEType != "video/webm" || !bytes.Equal(webmBlock.Resource.Blob, payload) {
		t.Fatalf("webm %#v", webmRes.Content[1])
	}

	pngPath, rawPNG := writeStitchFramePNG(t)
	mislabeled := stitch.RenderJob{Kind: "export", Status: "ready", MIME: "image/png", FilePath: pngPath, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	pngRes, _, err := stitchRenderStatusResult(mislabeled, stitchFrameRawBudget)
	if err != nil || pngRes.IsError || len(pngRes.Content) != 2 {
		t.Fatalf("mislabeled: %v", err)
	}
	pngBlock, ok := pngRes.Content[1].(*mcpsdk.EmbeddedResource)
	if !ok || pngBlock.Resource.MIMEType != "image/png" || !bytes.Equal(pngBlock.Resource.Blob, rawPNG) {
		t.Fatalf("mislabeled block %#v", pngRes.Content[1])
	}
	pngBody := decodeStitchStatus(t, pngRes)
	if _, ok := pngBody["width"]; ok || pngBody["size_bytes"] != float64(len(rawPNG)) {
		t.Fatalf("mislabeled body %#v", pngBody)
	}

	emptyPath := filepath.Join(dir, "empty.mp4")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	emptyJob := stitch.RenderJob{Kind: "preview", Status: "ready", MIME: "video/mp4", FilePath: emptyPath, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	emptyRes, _, err := stitchRenderStatusResult(emptyJob, stitchFrameRawBudget)
	if err != nil || emptyRes.IsError || len(emptyRes.Content) != 1 {
		t.Fatalf("empty file failed: %v", err)
	}
	emptyBody := decodeStitchStatus(t, emptyRes)
	if emptyBody["size_bytes"] != float64(0) {
		t.Fatalf("empty size %#v", emptyBody["size_bytes"])
	}
	if _, ok := emptyBody["error"]; ok {
		t.Fatalf("empty error %#v", emptyBody["error"])
	}

	bigPath := filepath.Join(dir, "big.mp4")
	big, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(stitchMediaByteBudget + 1); err != nil {
		t.Fatal(err)
	}
	if err := big.Close(); err != nil {
		t.Fatal(err)
	}
	bigJob := stitch.RenderJob{Kind: "preview", Status: "ready", MIME: "video/mp4", FilePath: bigPath, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	bigRes, _, err := stitchRenderStatusResult(bigJob, stitchFrameRawBudget)
	if err != nil || bigRes == nil || bigRes.IsError {
		t.Fatalf("too large failed the call: %v", err)
	}
	if len(bigRes.Content) != 1 {
		t.Fatalf("attached oversized media: %d", len(bigRes.Content))
	}
	bigBody := decodeStitchStatus(t, bigRes)
	if bigBody["error"] != stitchMediaTooLarge || bigBody["status"] != "ready" || bigBody["size_bytes"] != float64(stitchMediaByteBudget+1) {
		t.Fatalf("too large %#v", bigBody)
	}

	exactPath := filepath.Join(dir, "exact.mp4")
	exact, err := os.Create(exactPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := exact.Truncate(stitchMediaByteBudget); err != nil {
		t.Fatal(err)
	}
	if err := exact.Close(); err != nil {
		t.Fatal(err)
	}
	exactJob := stitch.RenderJob{Kind: "export", Status: "ready", MIME: "video/mp4", FilePath: exactPath, Document: docRaw, AssetURL: "/api/stitch/x/stream"}
	exactRes, _, err := stitchRenderStatusResult(exactJob, stitchFrameRawBudget)
	if err != nil || exactRes.IsError || len(exactRes.Content) != 2 {
		t.Fatalf("exact budget: %v content %d", err, len(exactRes.Content))
	}
	exactBlock, ok := exactRes.Content[1].(*mcpsdk.EmbeddedResource)
	exactBody := decodeStitchStatus(t, exactRes)
	var blobLen int
	var mime string
	if ok && exactBlock != nil && exactBlock.Resource != nil {
		blobLen = len(exactBlock.Resource.Blob)
		mime = exactBlock.Resource.MIMEType
	}
	if !ok || mime != "video/mp4" || int64(blobLen) != stitchMediaByteBudget || exactBody["size_bytes"] != float64(stitchMediaByteBudget) {
		t.Fatalf("exact body %#v blob %d mime %s", exactBody, blobLen, mime)
	}
	if _, ok := exactBody["error"]; ok {
		t.Fatalf("exact error %#v", exactBody["error"])
	}
}

func decodeStitchStatus(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty result")
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("text %#v", res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func assertSameStatusJSON(t *testing.T, job stitch.RenderJob) {
	t.Helper()
	got, _, err := stitchRenderStatusResult(job, stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	want, _, err := jsonResult(mcpRenderJobResponse(job))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Content) != 1 {
		t.Fatalf("content %d", len(got.Content))
	}
	gotText := got.Content[0].(*mcpsdk.TextContent).Text
	wantText := want.Content[0].(*mcpsdk.TextContent).Text
	if gotText != wantText {
		t.Fatalf("status changed\n%s\n%s", gotText, wantText)
	}
}

func stitchFrameJob(t *testing.T, path string, doc any, frame int64) stitch.RenderJob {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return stitch.RenderJob{
		Kind:     "frame",
		Status:   "ready",
		MIME:     "image/png",
		FilePath: path,
		Document: raw,
		Options:  stitch.RenderOptions{FrameTimeUS: frame},
		AssetURL: "/api/stitch/x/stream",
	}
}

func writeStitchFramePNG(t *testing.T) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 4))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "frame.png")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, buf.Bytes()
}

func decodeStitchFrame(t *testing.T, res *mcpsdk.CallToolResult) (map[string]any, *mcpsdk.ImageContent) {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty result")
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("text %#v", res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatal(err)
	}
	if len(res.Content) == 1 {
		return body, nil
	}
	img, ok := res.Content[1].(*mcpsdk.ImageContent)
	if !ok {
		t.Fatalf("image %#v", res.Content[1])
	}
	return body, img
}
