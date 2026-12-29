package observability

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/attribute"
)

func TestStartEnds(t *testing.T) {
	ctx, end := Start(context.Background(), "test.ok", attribute.String("k", "v"))
	if ctx == nil {
		t.Fatal("nil context")
	}
	end(nil)

	ctx, end = Start(nil, "test.err")
	if ctx == nil {
		t.Fatal("nil context")
	}
	end(errors.New("boom"))
}
