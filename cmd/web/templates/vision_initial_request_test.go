package templates

import "testing"

func TestVisualInitialRequestAlwaysHasValidExpression(t *testing.T) {
	if got := visualInitialRequest(VisualPageOptions{}); got == "" {
		t.Fatal("empty DataStar init aborts form binding")
	}
	if got := visualInitialRequest(VisualPageOptions{Query: "red guitar"}); got == "void 0" {
		t.Fatal("query must trigger initial search")
	}
}
