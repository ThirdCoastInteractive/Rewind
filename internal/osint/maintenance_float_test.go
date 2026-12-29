package osint

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestFloatSettingRejectsBadValue(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"osint.toxicity_flag": "nope"})
	_, err := floatSetting(ctx, "osint.toxicity_flag", 0.7)
	if err == nil || !strings.Contains(err.Error(), "osint.toxicity_flag") {
		t.Fatalf("bad setting: %v", err)
	}
	ctx = runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"osint.toxicity_flag": ""})
	got, err := floatSetting(ctx, "osint.toxicity_flag", 0.7)
	if err != nil || got != 0.7 {
		t.Fatalf("empty = %v %v", got, err)
	}
}
