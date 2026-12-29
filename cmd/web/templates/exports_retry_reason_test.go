package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/exportq"
)

func TestExportsFailedRowRetryReason(t *testing.T) {
	created := time.Date(2026, 11, 11, 15, 0, 0, 0, time.UTC)
	stopped := exportq.Job{ID: "stopped", Title: "Stopped export", Status: "error", Error: " needs_attention: encoder exited", CreatedAt: created}
	var stoppedHTML bytes.Buffer
	if err := ExportsFailedRow(stopped).Render(context.Background(), &stoppedHTML); err != nil {
		t.Fatal(err)
	}
	html := stoppedHTML.String()
	for _, want := range []string{"What was fixed", `data-exports-retry-reason`, `maxlength="4000"`, ">Retry</button>"} {
		if !strings.Contains(html, want) {
			t.Errorf("needs_attention row missing %q\n%s", want, html)
		}
	}

	plainJob := stopped
	plainJob.ID = "ffmpeg"
	plainJob.Error = "ffmpeg: exit status 1"
	var plainHTML bytes.Buffer
	if err := ExportsFailedRow(plainJob).Render(context.Background(), &plainHTML); err != nil {
		t.Fatal(err)
	}
	plain := plainHTML.String()
	if strings.Contains(plain, "What was fixed") || strings.Contains(plain, "data-exports-retry-reason") {
		t.Fatalf("ordinary failure must stay a one-click retry: %s", plain)
	}
	if !strings.Contains(plain, ">Retry</button>") {
		t.Fatalf("ordinary failure missing retry: %s", plain)
	}
}

func TestExportsQueueRetryReasonSignal(t *testing.T) {
	view := ExportsQueueView{Username: "tester", Lane: "exports", Status: "all"}
	var out bytes.Buffer
	if err := ExportsQueue(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "exportsRetryReason") {
		t.Fatal("retry reason signal missing")
	}
	if !strings.Contains(html, `placeholder="Reason if an export is stopped"`) || !strings.Contains(html, `data-exports-retry-reason`) {
		t.Fatal("bulk retry reason missing")
	}
}

func TestExportsDrawerRetryReason(t *testing.T) {
	created := time.Date(2026, 11, 11, 15, 0, 0, 0, time.UTC)
	stopped := exportq.Job{ID: "stopped", Title: "Stopped export", Status: "error", Error: "needs_attention: deterministic", CreatedAt: created}
	var drawer bytes.Buffer
	if err := ExportsDrawer(exportq.DetailResult{Job: stopped}).Render(context.Background(), &drawer); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(drawer.String(), "What was fixed") || !strings.Contains(drawer.String(), `maxlength="4000"`) || !strings.Contains(drawer.String(), `data-exports-retry-reason`) {
		t.Fatalf("drawer missing reason: %s", drawer.String())
	}
	plain := stopped
	plain.ID = "ffmpeg"
	plain.Error = "ffmpeg: exit status 1"
	var plainDrawer bytes.Buffer
	if err := ExportsDrawer(exportq.DetailResult{Job: plain}).Render(context.Background(), &plainDrawer); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plainDrawer.String(), "What was fixed") || strings.Contains(plainDrawer.String(), "data-exports-retry-reason") {
		t.Fatalf("ordinary drawer asks for a reason: %s", plainDrawer.String())
	}
	if !strings.Contains(plainDrawer.String(), ">Retry</button>") {
		t.Fatalf("ordinary drawer missing retry: %s", plainDrawer.String())
	}
}

func TestExportNeedsAttention(t *testing.T) {
	if !exportNeedsAttention(exportq.Job{Error: " needs_attention: stop"}) {
		t.Fatal("trimmed prefix")
	}
	if exportNeedsAttention(exportq.Job{Error: "ffmpeg: exit status 1"}) {
		t.Fatal("ffmpeg line")
	}
	if exportNeedsAttention(exportq.Job{Error: "needs attention"}) {
		t.Fatal("missing prefix colon")
	}
}
