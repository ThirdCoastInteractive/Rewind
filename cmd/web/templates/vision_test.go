package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestScenesInitialAndEmptyResultsHaveDifferentGuidance(t *testing.T) {
	for _, tc := range []struct {
		searched bool
		want     string
	}{{false, "Describe a scene to begin"}, {true, "No matching scenes"}} {
		var out bytes.Buffer
		if err := VisualResults(nil, "", tc.searched).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Fatal(out.String())
		}
	}
	var out bytes.Buffer
	if err := VisualResults(nil, "Scene model unavailable").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `role="alert"`) || !strings.Contains(out.String(), "Scene model unavailable") {
		t.Fatal("error missing")
	}
	if strings.Contains(out.String(), "No matching scenes") {
		t.Fatal("error presented as no results")
	}
}
