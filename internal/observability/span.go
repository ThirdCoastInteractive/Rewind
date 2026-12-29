package observability

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Start begins a span named name as a child of ctx.
// The returned function ends the span. Pass the work's error, or nil.
// A canceled context is not recorded as a span error.
// Attributes must stay free of cookies, tokens, request bodies, and search text.
func Start(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := otel.Tracer("thirdcoast.systems/rewind").Start(ctx, name, trace.WithAttributes(attrs...))
	return ctx, func(err error) {
		if err != nil && ctx.Err() == nil {
			msg := err.Error()
			if len(msg) > 240 {
				msg = msg[:240]
			}
			span.RecordError(errors.New(msg))
			span.SetStatus(codes.Error, msg)
		}
		span.End()
	}
}
