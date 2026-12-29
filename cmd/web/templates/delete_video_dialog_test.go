package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestDeleteVideoDialogNamesDiskAndKeepsGeneratedChoice(t *testing.T) {
	var out bytes.Buffer
	view := DeleteVideoDialogView{
		Heading: "Delete video",
		Items: []DeleteVideoDialogItem{{
			Title: "Example", Source: "4.2 GB", Generated: "800 MB", Protected: true,
			Note: "Marked earlier. File is still on disk.",
		}},
		ShowArchive: true,
	}
	if err := DeleteVideoDialog(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	for _, want := range []string{
		"Protected",
		"Also delete generated files",
		"Also delete metadata",
		"Archive those stitch projects, then delete",
		"Delete metadata",
		"The file is already gone.",
		"from disk now",
		"Generated files stay on disk after the library row is gone.",
		"/api/videos/delete",
		"confirmDisk",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dialog missing %q", want)
		}
	}
	if strings.Contains(body, "delete_disk") || strings.Contains(body, "recovery period") {
		t.Fatalf("dialog still describes the old grace delete: %s", body)
	}
}
