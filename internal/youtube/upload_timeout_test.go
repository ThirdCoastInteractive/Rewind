package youtube

import (
	"testing"
	"time"
)

func TestUploadClientTimeoutScalesWithFileSize(t *testing.T) {
	const chunk = int64(40 << 20)
	if got := uploadClientTimeout(0); got != 30*time.Minute {
		t.Fatalf("empty = %s", got)
	}
	if got := uploadClientTimeout(chunk); got != 30*time.Minute {
		t.Fatalf("small = %s", got)
	}
	if got := uploadClientTimeout(20 * chunk); got != 40*time.Minute {
		t.Fatalf("20 chunks = %s", got)
	}
	if got := uploadClientTimeout(200 * chunk); got != 6*time.Hour {
		t.Fatalf("cap = %s", got)
	}
}
