package encode

import (
	"context"
	"fmt"

	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// recordingSource prefers an explicitly selected DVR over the older snapshot
// that can coexist with it. Only ordinary local archive paths may fall through
// to the caller's conventional master lookup.
func recordingSource(ctx context.Context, videoID, path string) (string, func(), error) {
	_, scoped := plugin.TenantScope(ctx)
	if livedvr.IsPreview(videoID, path) && plugin.LiveIngest() == nil {
		if scoped {
			return "", nil, fmt.Errorf("local DVR is unavailable in a tenant scope")
		}
		src, err := livedvr.LocalSource(videoID, path)
		return src, func() {}, err
	}
	src, cleanup, err := plugin.MasterSourceAt(ctx, path)
	if err != nil && plugin.LiveIngest() == nil {
		return "", cleanup, nil
	}
	return src, cleanup, err
}
