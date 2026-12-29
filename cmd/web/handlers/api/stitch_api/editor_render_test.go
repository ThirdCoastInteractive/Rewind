package stitch_api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestValidRenderRequestDefaults(t *testing.T) {
	rev := int64(4)
	req := renderRequest{ExpectedRevision: &rev, OperationKey: "export-key"}
	if err := validRenderRequest(nil, &req); err != nil {
		t.Fatal(err)
	}
	if req.OperationKey != "export-key" {
		t.Fatalf("api key: %q", req.OperationKey)
	}
	if req.CaptionMode != "" {
		t.Fatalf("omitted caption mode should reach the shared project resolver: %q", req.CaptionMode)
	}
	if req.Scope != "all" {
		t.Fatalf("scope default: %q", req.Scope)
	}
}

func TestValidRenderRequestRequiresRevisionAndKey(t *testing.T) {
	if err := validRenderRequest(nil, &renderRequest{OperationKey: "k"}); err == nil {
		t.Fatal("expected revision error")
	}
	rev := int64(0)
	req := renderRequest{ExpectedRevision: &rev}
	if err := validRenderRequest(nil, &req); err != nil {
		t.Fatal(err)
	}
	if req.OperationKey == "" {
		t.Fatal("server should assign an operation key")
	}
	long := renderRequest{ExpectedRevision: &rev, OperationKey: strings.Repeat("a", 201)}
	if err := validRenderRequest(nil, &long); err == nil {
		t.Fatal("expected a long key to fail")
	}
}

func TestPageRenderRequestMintsOperationKeyAndPreservesExplicitCensor(t *testing.T) {
	rev := int64(1)
	first := renderRequest{ExpectedRevision: &rev, OperationKey: "client-picked", RenderOptions: stitch.RenderOptions{Censor: &censor.Options{Enabled: false}}}
	second := renderRequest{ExpectedRevision: &rev, OperationKey: "client-picked", RenderOptions: stitch.RenderOptions{Censor: &censor.Options{Enabled: true, Mode: "tone", ToneHz: 1000}}}
	a := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/x/exports", nil)
	a.Header.Set("Sec-Fetch-Site", "same-origin")
	b := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/x/exports", nil)
	b.Header.Set("Sec-Fetch-Site", "same-origin")
	if err := validRenderRequest(a, &first); err != nil {
		t.Fatal(err)
	}
	if err := validRenderRequest(b, &second); err != nil {
		t.Fatal(err)
	}
	if first.OperationKey == "" || second.OperationKey == "" || first.OperationKey == second.OperationKey {
		t.Fatalf("page keys should be distinct server ids, got %q and %q", first.OperationKey, second.OperationKey)
	}
	if first.OperationKey == "client-picked" || second.OperationKey == "client-picked" {
		t.Fatal("page request reused the client key")
	}
	if first.Censor == nil || first.Censor.Enabled {
		t.Fatalf("page request dropped explicit disabled censor settings: %+v", first.Censor)
	}
	if second.Censor == nil || !second.Censor.Enabled || second.Censor.Mode != "tone" {
		t.Fatalf("page request dropped explicit enabled censor settings: %+v", second.Censor)
	}
	longKey := strings.Repeat("a", 201)
	long := renderRequest{ExpectedRevision: &rev, OperationKey: longKey}
	page := httptest.NewRequest(http.MethodPost, "/exports", nil)
	page.Header.Set("Sec-Fetch-Site", "same-origin")
	if err := validRenderRequest(page, &long); err != nil {
		t.Fatal(err)
	}
	if long.OperationKey == "" || long.OperationKey == longKey {
		t.Fatalf("long browser key should be ignored, got %q", long.OperationKey)
	}
	api := renderRequest{ExpectedRevision: &rev, OperationKey: "api-key"}
	if err := validRenderRequest(httptest.NewRequest(http.MethodPost, "/exports", nil), &api); err != nil {
		t.Fatal(err)
	}
	if api.OperationKey != "api-key" {
		t.Fatalf("api key: %q", api.OperationKey)
	}
}

func TestRenderJobResponseIncludesProgressPct(t *testing.T) {
	job := stitch.RenderJob{Kind: "", Status: "processing", Progress: 42, MIME: "video/mp4"}
	out := renderJobResponse(job)
	if out["kind"] != "export" {
		t.Fatalf("kind default: %v", out["kind"])
	}
	if out["progress_pct"] != int32(42) {
		t.Fatalf("progress_pct: %v", out["progress_pct"])
	}
	if out["progress"] != int32(42) {
		t.Fatalf("progress: %v", out["progress"])
	}
}
