package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAdminStoragePageOmitsRestore(t *testing.T) {
	var out bytes.Buffer
	if err := AdminStoragePage("admin", AdminStorageList{Page: 1}, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	for _, want := range []string{"Check available space and see which recordings use it.", "Add archive storage", "REWIND_ARCHIVE_HOST_PATH", "Refresh capacity", `id="storage-table"`, `id="delete-video-dialog"`, "Delete videos", "All matching"} {
		if !strings.Contains(body, want) {
			t.Errorf("storage page missing %q", want)
		}
	}
	for _, gone := range []string{"Restore", "Confirm delete", "Delete…", "/admin/storage/cleanup/"} {
		if strings.Contains(body, gone) {
			t.Errorf("storage page still has %q", gone)
		}
	}
}
