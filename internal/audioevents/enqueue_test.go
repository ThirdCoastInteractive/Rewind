package audioevents

import "testing"

func TestSetCurrentIgnoresModelDigest(t *testing.T) {
	if !SetCurrent("succeeded", "file", "cfg", "file", "cfg") {
		t.Fatal("matching source and config should be current")
	}
	if SetCurrent("succeeded", "file", "old", "file", "cfg") {
		t.Fatal("a config change is not current")
	}
	if SetCurrent("failed", "file", "cfg", "file", "cfg") || SetCurrent("succeeded", "old", "cfg", "file", "cfg") {
		t.Fatal("failed or stale sets are not current")
	}
}
