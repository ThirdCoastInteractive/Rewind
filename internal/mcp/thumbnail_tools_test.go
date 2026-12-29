package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbs"
)

func TestThumbnailToolParityInventory(t *testing.T) {
	want := []string{"create_thumbnail", "get_thumbnail", "list_thumbnails", "add_thumbnail_layer", "move_thumbnail_layer", "crop_thumbnail_layer", "set_thumbnail_text", "set_thumbnail_frame", "cut_thumbnail_background", "set_thumbnail_bobblehead", "set_thumbnail_pop", "reorder_thumbnail_layer", "delete_thumbnail_layer", "set_thumbnail_style", "save_thumb_style", "suggest_thumbnail_frames", "render_thumbnail", "set_project_thumbnail", "request_retry", "list_retry_requests", "get_project_feedback", "resolve_retry_request", "thumbnail_history", "undo_thumbnail", "redo_thumbnail", "set_thumbnail_layout", "repair_safe_zone", "import_thumbnail_spec", "make_thumbnail", "describe_thumbnail_editor", "list_thumb_styles", "set_thumbnail_grade", "set_thumbnail_border", "set_thumbnail_vignette", "set_thumbnail_tilt", "set_thumbnail_shadow", "list_thumbnail_examples", "search_clipart", "add_thumbnail_sticker", "save_thumbnail_template", "get_thumbnail_template", "list_thumbnail_templates", "update_thumbnail_template", "delete_thumbnail_template", "template_from_thumbnail", "save_show_theme", "list_show_themes", "get_show_theme", "delete_show_theme", "describe_thumbnail_templates", "make_thumbnail_variants", "delete_thumbnail", "delete_thumb_style", "submit_image_job", "get_image_job", "cancel_image_job", "list_library_assets", "get_library_asset", "search_library_assets", "create_library_upload", "finalize_library_upload", "import_library_url", "save_library_asset", "add_thumbnail_plate", "add_thumbnail_clipart", "set_thumbnail_layer_lock", "set_thumbnail_layer_visible", "set_thumbnail_mask", "capture_subject_mask", "archive_library_asset", "delete_library_version"}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerThumbnailTools(srv, nil, "")
	listed := listedToolDescriptions(t, srv)
	for _, name := range want {
		if _, ok := listed[name]; !ok {
			t.Errorf("tool %q not registered", name)
		}
		if _, ok := liveMCPToolAllowlist()[name]; !ok {
			t.Errorf("tool %q not allowed", name)
		}
	}
}

func TestNormalizeMCPTextLayerUsesPortraitSafeDefaults(t *testing.T) {
	layer := map[string]any{"type": "text", "text": "Kino tonight"}
	if err := normalizeMCPTextLayer(layer, 1080, 1920); err != nil {
		t.Fatal(err)
	}
	if got := layer["xy"].([]float64); len(got) != 2 || got[0] != 540 || got[1] != 200 {
		t.Fatalf("portrait default position = %#v", layer["xy"])
	}
	if layer["anchor"] != "center" || layer["size"] != 120.0 || layer["maxw"] != 830.0 {
		t.Fatalf("portrait defaults = %#v", layer)
	}
	encoded, err := json.Marshal(layer["words"])
	if err != nil {
		t.Fatal(err)
	}
	var words [][]any
	if err := json.Unmarshal(encoded, &words); err != nil || len(words) != 1 || words[0][0] != "Kino tonight" || words[0][1] != nil {
		t.Fatalf("normalized words = %s (err %v)", encoded, err)
	}
}

func TestNormalizeMCPTextLayerPreservesExplicitGeometryAndPairs(t *testing.T) {
	xy := []float64{120, 260}
	words := [][]string{{"Kino", "fill"}}
	layer := map[string]any{"type": "text", "xy": xy, "words": words}
	if err := normalizeMCPTextLayer(layer, 1080, 1920); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(layer["xy"], xy) || !reflect.DeepEqual(layer["words"], words) {
		t.Fatalf("explicit geometry or word pairs changed: %#v", layer)
	}
}

func TestNormalizeMCPTextLayerMapsFontSizeAlias(t *testing.T) {
	layer := map[string]any{"type": "text", "text": "Alias", "font_size": 88.0}
	if err := normalizeMCPTextLayer(layer, 1080, 1920); err != nil {
		t.Fatal(err)
	}
	if layer["size"] != 88.0 {
		t.Fatalf("font_size alias not normalized: %#v", layer)
	}
}

func TestCutThumbnailBackgroundRecordsFaceMask(t *testing.T) {
	spec := bobbleFrameSpec(1)
	if err := thumbs.CutFrameBackground(&spec, 0, "face"); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec.Layers[0])
	if err != nil {
		t.Fatal(err)
	}
	var stored poster.Layer
	if err = json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Mask != "face" || !strings.Contains(string(raw), `"mask":"face"`) {
		t.Fatalf("mask face was not recorded: %s", raw)
	}
	subject := bobbleFrameSpec(1)
	if err = thumbs.CutFrameBackground(&subject, 0, "subject"); err != nil {
		t.Fatal(err)
	}
	if subject.Layers[0].Mask != "subject" {
		t.Fatalf("mask subject = %q", subject.Layers[0].Mask)
	}
}

func TestSetThumbnailPopRejectsFourthPileFrame(t *testing.T) {
	spec := bobbleFrameSpec(2)
	before := append([]poster.Layer(nil), spec.Layers...)
	err := thumbs.SetFramePop(&spec, 0, "pile")
	if err == nil || !strings.Contains(err.Error(), "fourth") || !strings.Contains(err.Error(), "three") {
		t.Fatalf("expected a fourth-frame rejection, got %v", err)
	}
	if !reflect.DeepEqual(spec.Layers, before) {
		t.Fatalf("rejected pile changed layers: %#v", spec.Layers)
	}
	full := bobbleFrameSpec(3)
	if err = thumbs.SetFramePop(&full, 1, "pile"); err == nil || !strings.Contains(err.Error(), "fourth") {
		t.Fatalf("three-frame pile = %v", err)
	}
	one := bobbleFrameSpec(1)
	face := 2
	one.Layers[0].FaceIndex = &face
	if err = thumbs.SetFramePop(&one, 0, "pile"); err != nil {
		t.Fatal(err)
	}
	if len(one.Layers) != 3 {
		t.Fatalf("pile produced %d layers", len(one.Layers))
	}
	want := []float64{1, 1.45, 1.9}
	for i, scale := range want {
		if one.Layers[i].Type != "frame" || one.Layers[i].HeadScale != scale || one.Layers[i].FaceIndex == nil || *one.Layers[i].FaceIndex != face {
			t.Fatalf("pile layer %d = %#v", i, one.Layers[i])
		}
	}
}

func TestSetThumbnailBobbleheadDefaultAndShoutBar(t *testing.T) {
	spec := bobbleFrameSpec(1)
	if err := thumbs.SetFrameBobblehead(&spec, 0, thumbs.DefaultBobbleHeadScale, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].HeadScale != 1.85 || spec.Layers[0].FaceIndex != nil {
		t.Fatalf("default bobble = %#v", spec.Layers[0])
	}
	if err := thumbs.SetFramePop(&spec, 0, "shout"); err != nil {
		t.Fatal(err)
	}
	if len(spec.Layers) != 2 || spec.Layers[0].Type != "bar" || spec.Layers[0].Color != "accent" || spec.Layers[1].Type != "frame" || spec.Layers[1].Pop != "shout" {
		t.Fatalf("shout layers = %#v", spec.Layers)
	}
	if err := thumbs.SetFramePop(&spec, 1, "shout"); err != nil {
		t.Fatal(err)
	}
	if len(spec.Layers) != 2 || spec.Layers[0].Color != "accent" {
		t.Fatalf("second shout added a bar: %#v", spec.Layers)
	}
}

func bobbleFrameSpec(frames int) poster.Spec {
	layers := make([]poster.Layer, frames)
	width := 1280.0 / float64(frames)
	for i := range layers {
		layers[i] = poster.Layer{Type: "frame", Box: []float64{float64(i) * width, 0, width, 720}, Crop: []float64{0, 0, 1920, 1080}}
	}
	return poster.Spec{Size: []int{1280, 720}, Quality: 90, Layers: layers}
}

func TestThumbnailAssetURLSignatureBindsBothIDsAndExpiry(t *testing.T) {
	t.Setenv("SESSION_SECRET", "thumbnail-test-secret")
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	u, err := SignThumbnailAssetURL("thumb-1", "asset-2", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "/stitch/thumbnails/thumb-1/renders/asset-2.jpg?") {
		t.Fatalf("url=%q", u)
	}
	var exp, sig string
	for _, part := range strings.Split(strings.SplitN(u, "?", 2)[1], "&") {
		kv := strings.SplitN(part, "=", 2)
		if kv[0] == "exp" {
			exp = kv[1]
		}
		if kv[0] == "sig" {
			sig = kv[1]
		}
	}
	if !ValidThumbnailAssetSignature("thumb-1", "asset-2", exp, sig, now) {
		t.Fatal("fresh signature rejected")
	}
	if ValidThumbnailAssetSignature("thumb-other", "asset-2", exp, sig, now) {
		t.Fatal("signature accepted another thumbnail")
	}
	if ValidThumbnailAssetSignature("thumb-1", "asset-other", exp, sig, now) {
		t.Fatal("signature accepted another asset")
	}
	if ValidThumbnailAssetSignature("thumb-1", "asset-2", exp, sig, now.Add(2*time.Hour)) {
		t.Fatal("expired signature accepted")
	}
}

func TestFrameAndPreviewSignaturesBindIdentity(t *testing.T) {
	t.Setenv("SESSION_SECRET", "thumbnail-test-secret")
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	video := "53f620fb-672b-59e3-a7af-d648a1307e9b"
	frame, err := SignFrameURL(video, 4415, 640, now)
	if err != nil {
		t.Fatal(err)
	}
	exp, sig := signedQuery(t, frame)
	if !ValidFrameSignature(video, "4415", "640", "jpg", exp, sig, now) {
		t.Fatal("fresh frame signature rejected")
	}
	if !ValidFrameSignature(video, "4415.000", "640", "", exp, sig, now) {
		t.Fatal("equivalent frame timestamp rejected")
	}
	if ValidFrameSignature(video, "4416", "640", "jpg", exp, sig, now) {
		t.Fatal("signature accepted another timestamp")
	}
	if ValidFrameSignature(video, "4415", "320", "jpg", exp, sig, now) {
		t.Fatal("signature accepted another width")
	}
	if ValidFrameSignature(video, "4415", "640", "png", exp, sig, now) {
		t.Fatal("signature accepted another format")
	}
	if ValidFrameSignature("other-video", "4415", "640", "jpg", exp, sig, now) {
		t.Fatal("signature accepted another video")
	}
	if ValidFrameSignature(video, "4415", "640", "jpg", exp, sig, now.Add(2*time.Hour)) {
		t.Fatal("expired frame signature accepted")
	}
	thumb := "41bd2742-e0f2-4415-a87f-bd5f3e6888a0"
	preview, err := SignThumbnailPreviewURL(thumb, "yt", 480, 6, now)
	if err != nil {
		t.Fatal(err)
	}
	exp, sig = signedQuery(t, preview)
	if !ValidThumbnailPreviewSignature(thumb, "yt", "480", "6", exp, sig, now) {
		t.Fatal("fresh preview signature rejected")
	}
	if ValidThumbnailPreviewSignature(thumb, "long", "480", "6", exp, sig, now) {
		t.Fatal("signature accepted another size")
	}
	if ValidThumbnailPreviewSignature(thumb, "yt", "320", "6", exp, sig, now) {
		t.Fatal("signature accepted another preview width")
	}
	if ValidThumbnailPreviewSignature(thumb, "yt", "480", "7", exp, sig, now) {
		t.Fatal("signature accepted another revision")
	}
	if ValidThumbnailPreviewSignature("other-thumb", "yt", "480", "6", exp, sig, now) {
		t.Fatal("signature accepted another thumbnail")
	}
	plain, err := SignThumbnailPreviewURL(thumb, "", 0, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "size=") || strings.Contains(plain, "rev=") {
		t.Fatalf("plain preview url = %s", plain)
	}
	exp, sig = signedQuery(t, plain)
	if !ValidThumbnailPreviewSignature(thumb, "", "", "", exp, sig, now) {
		t.Fatal("plain preview signature rejected")
	}
	if ValidThumbnailPreviewSignature(thumb, "yt", "", "", exp, sig, now) {
		t.Fatal("plain preview signature accepted a size")
	}
}

func signedQuery(t *testing.T, raw string) (string, string) {
	t.Helper()
	_, query, ok := strings.Cut(raw, "?")
	if !ok {
		t.Fatalf("url has no query: %s", raw)
	}
	var exp, sig string
	for _, part := range strings.Split(query, "&") {
		key, value, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		if key == "exp" {
			exp = value
		}
		if key == "sig" {
			sig = value
		}
	}
	if exp == "" || sig == "" {
		t.Fatalf("url missing capability: %s", raw)
	}
	return exp, sig
}
