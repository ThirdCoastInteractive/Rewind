package templates

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
)

func TestClippingWorkspaceBoundary(t *testing.T) {
	for _, tc := range []struct {
		role       string
		live, want bool
	}{
		{"admin", false, true}, {"editor", false, true},
		{"unauthenticated", false, false}, {"admin", true, false},
	} {
		ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, tc.role)
		ctx = context.WithValue(ctx, ctxkeys.LiveProduct, tc.live)
		var b strings.Builder
		if err := Clipping("test").Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		for _, element := range []string{"clipping-workspace", "New assignment", "data-cw-page", "data-cw-message"} {
			if strings.Contains(b.String(), element) != tc.want {
				t.Fatalf("role=%s live=%v, expected %q visible=%v", tc.role, tc.live, element, tc.want)
			}
		}
	}
}
