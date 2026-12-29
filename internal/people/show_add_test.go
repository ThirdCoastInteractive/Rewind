package people

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAddShowRejectsAmbiguousFormBeforeDatabase(t *testing.T) {
	person := "00000000-0000-0000-0000-000000000001"
	for _, tc := range []struct{ show, name, role string }{{"", "", "guest"}, {person, "The Show", "host"}, {"invalid", "", "guest"}, {"", "Show", "invalid"}, {"", strings.Repeat("é", 121), "guest"}, {"", "Bad\x00Name", "guest"}} {
		if _, err := (*Store)(nil).AddShow(context.Background(), person, tc.show, tc.name, tc.role, false); !errors.Is(err, ErrShowLinkInvalid) {
			t.Fatalf("invalid form reached write: %+v %v", tc, err)
		}
	}
}
