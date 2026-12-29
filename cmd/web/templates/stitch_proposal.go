package templates

import (
	"context"
	"fmt"
	"thirdcoast.systems/rewind/internal/stitch"
)

type alternatePreviewKey struct{}
type AlternatePreview struct {
	Plan             *stitch.AlternateCut
	Note, OtherTitle string
	Before           int64
	After            stitch.Document
}

func WithAlternatePreview(ctx context.Context, p AlternatePreview) context.Context {
	return context.WithValue(ctx, alternatePreviewKey{}, p)
}
func alternateTime(us int64) string {
	return fmt.Sprintf("%d:%02d.%02d", us/60000000, us/1000000%60, us/10000%100)
}
