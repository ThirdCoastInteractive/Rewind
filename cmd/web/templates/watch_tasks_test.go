package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestCutTaskPanelsKeepEditorHooks(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkeys.UISection, "look")
	ctx = runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"censor.enabled": true})
	var out bytes.Buffer
	if err := VideoCutContent(VideoDetail{ID: "fixture"}, nil, nil).Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, hook := range []string{`data-section-selected="look"`, `id="cut-panel-clips"`, `id="cut-panel-edit"`, `id="cut-panel-audio"`, `id="cut-panel-export"`, `data-cut-context-list`, `data-censor-panel`, `data-cut-transport-time`, `data-cut-autosave-trigger`} {
		if !strings.Contains(html, hook) {
			t.Errorf("missing %s", hook)
		}
	}
	if strings.Contains(html, "data-censor-mode") {
		t.Fatal("Cut must not offer export overrides ignored by the server")
	}
	for _, label := range []string{"Library", "Show matches on timeline", "data-censor-reset", "data-cut-sound-form",
		`data-bind="_exportCensor"`, `censor: $_exportCensor ? null : {enabled: false}`,
		`data-bind="_exportFilters"`, `skip_filters: !$_exportFilters`} {
		if !strings.Contains(html, label) {
			t.Errorf("missing %s", label)
		}
	}
	if strings.Count(html, "cut-meters-toggle") != 1 {
		t.Fatal("expected one meters button")
	}
	if strings.Count(html, `role="tabpanel"`) != 5 {
		t.Fatal("expected five task panels")
	}
}

func TestWatchTasksPreservePlayerAndEvidenceWorkspace(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkeys.UISection, "processing")
	var out bytes.Buffer
	if err := VideoDetailContent(VideoDetail{ID: "fixture", CanWrite: true}, nil, nil).Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if strings.Contains(html, "@components.Icon") {
		t.Fatal("raw component call leaked into host layout")
	}
	for _, hook := range []string{`Back to Library`, `Host layout`, `Clear saved layout`, `data-section-selected="processing"`, `id="watch-panel-details"`, `id="watch-panel-processing"`, `id="video-processing"`, `Open in Cut`, `data-watch-page`} {
		if !strings.Contains(html, hook) {
			t.Errorf("missing %s", hook)
		}
	}
}
