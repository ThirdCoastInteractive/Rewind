package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/archive"
)

func TestRuntimeHealthBannerShowsDownRuntime(t *testing.T) {
	rows := make([]*db.MlRuntimeHealth, 0, len(archive.CanonicalRuntimes))
	for _, name := range archive.CanonicalRuntimes {
		row := &db.MlRuntimeHealth{Kind: name}
		if name == "textcls" || name == "sentiment" || name == "toxicity" {
			row.LastError = "textcls runtime is down: connection refused"
		}
		rows = append(rows, row)
	}
	var buf bytes.Buffer
	if err := RuntimeHealthBanner(rows, nil).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	if !strings.Contains(body, `id="runtime-health-banner"`) || !strings.Contains(body, "textcls is down") {
		t.Fatalf("banner=%s", body)
	}
	if !strings.Contains(body, "runtime is down") || strings.Contains(body, "sentiment is down") || strings.Contains(body, "toxicity is down") {
		t.Fatalf("banner=%s", body)
	}
	if strings.Contains(body, "ollama is down") {
		t.Fatalf("healthy runtime leaked into banner: %s", body)
	}
}

func TestRuntimeHealthBannerHiddenWhenUp(t *testing.T) {
	rows := make([]*db.MlRuntimeHealth, 0, len(archive.CanonicalRuntimes))
	for _, name := range archive.CanonicalRuntimes {
		rows = append(rows, &db.MlRuntimeHealth{Kind: name})
	}
	var buf bytes.Buffer
	if err := RuntimeHealthBanner(rows, nil).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("banner=%s", buf.String())
	}
}

func TestRuntimeHealthBannerHidesJobFailure(t *testing.T) {
	rows := make([]*db.MlRuntimeHealth, 0, len(archive.CanonicalRuntimes))
	for _, name := range archive.CanonicalRuntimes {
		rows = append(rows, &db.MlRuntimeHealth{Kind: name, LastError: "cuda driver mismatch"})
	}
	var buf bytes.Buffer
	if err := RuntimeHealthBanner(rows, nil).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("banner=%s", buf.String())
	}
}
