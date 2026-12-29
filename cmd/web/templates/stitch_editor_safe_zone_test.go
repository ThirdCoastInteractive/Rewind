package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchSafeZoneFragmentsRenderServerHTML(t *testing.T) {
	var panel bytes.Buffer
	if err := StitchSafeZonePanel("project-id").Render(context.Background(), &panel); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"safe-zone/html", `id="stitch-safe-zone-report"`, "Run the check"} {
		if !strings.Contains(panel.String(), want) {
			t.Errorf("safe-zone panel missing %q", want)
		}
	}

	view := StitchSafeZoneView{Checked: true, Report: stitch.SafeReport{
		OK:       false,
		Warnings: []string{"faces_unchecked"},
		Shots:    []stitch.SafeHit{{ShotIndex: 0, Problems: []stitch.SafeProblem{{Layer: "caption-1", Kind: "bottom"}}}},
	}}
	var report bytes.Buffer
	if err := StitchSafeZoneReport(view).Render(context.Background(), &report); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Safe zone: issues found", "faces_unchecked", "Shot 1", "caption-1 bottom"} {
		if !strings.Contains(report.String(), want) {
			t.Errorf("safe-zone report missing %q", want)
		}
	}
}
