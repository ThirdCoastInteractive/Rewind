package content

import (
	"os"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestMarkMissingStitchExport(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "export.mp4")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		path     string
		status   db.ExportStatus
		want     db.ExportStatus
	}{
		{name: "present ready file", path: file, status: db.ExportStatusReady, want: db.ExportStatusReady},
		{name: "missing ready file", path: filepath.Join(root, "missing.mp4"), status: db.ExportStatusReady, want: db.ExportStatus("missing")},
		{name: "directory is not a file", path: root, status: db.ExportStatusReady, want: db.ExportStatus("missing")},
		{name: "non-ready job unchanged", path: filepath.Join(root, "missing.mp4"), status: db.ExportStatusError, want: db.ExportStatusError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := &db.LatestStitchJobPerProjectRow{Status: tt.status, FilePath: tt.path}
			markMissingStitchExport(job)
			if job.Status != tt.want {
				t.Fatalf("status = %q, want %q", job.Status, tt.want)
			}
		})
	}
}
