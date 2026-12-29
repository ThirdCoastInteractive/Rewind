package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchProjectLinksUnlock(t *testing.T) {
	const projectID = "11111111-1111-1111-1111-111111111111"
	uploaded := []YouTubeUploadView{{Status: "uploaded", VideoID: "abcdefghijk"}}
	html := renderProjectLinks(t, projectID, "", uploaded, true, "")
	if !strings.Contains(html, "Unlock for edits") || !strings.Contains(html, "/api/stitch/projects/"+projectID+"/unlock") {
		t.Fatalf("uploaded read-only project hid unlock: %s", html)
	}
	if strings.Contains(html, "stitch-parent-form") {
		t.Fatal("read-only project still edits the parent")
	}
	if !strings.Contains(html, "Copy this project to change project links.") {
		t.Fatal("read-only note missing")
	}
	byID := renderProjectLinks(t, projectID, "abcdefghijk", nil, true, "Unlocked. Reload this page to edit.")
	if !strings.Contains(byID, "Unlock for edits") || !strings.Contains(byID, "Unlocked. Reload this page to edit.") {
		t.Fatalf("youtube id unlock: %s", byID)
	}
	open := renderProjectLinks(t, projectID, "", nil, false, "")
	if strings.Contains(open, "Unlock for edits") {
		t.Fatalf("working project offered unlock: %s", open)
	}
	if !strings.Contains(open, "stitch-parent-form") {
		t.Fatal("working project hid parent edit")
	}
}

func renderProjectLinks(t *testing.T, projectID, youtubeID string, uploads []YouTubeUploadView, readOnly bool, notice string) string {
	t.Helper()
	var buf bytes.Buffer
	err := StitchProjectLinks(projectID, stitch.Snapshot{}, "", "", youtubeID, uploads, readOnly, notice).Render(context.Background(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf.String()
}
