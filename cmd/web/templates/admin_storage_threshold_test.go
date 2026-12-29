package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAdminStoragePageShowsVolumeMinimums(t *testing.T) {
	var out bytes.Buffer
	volumes := []AdminStorageVolume{{Name: "Download spool", Path: "/spool", Total: "10 GiB", Used: "8 GiB", Free: "2 GiB", UsedPercent: "80", Minimum: "1 GiB", MinimumPercent: "10", RequiredFree: "1 GiB"}}
	if err := AdminStoragePage("admin", AdminStorageList{}, volumes).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Download spool", "/spool", "2 GiB free", "minimum free 1 GiB or 10%"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("storage page missing %q", want)
		}
	}
}
