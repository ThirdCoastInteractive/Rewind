// Package observability configures process-wide OpenTelemetry providers.
package observability

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
)

var openHTTPConnections metric.Int64UpDownCounter

// Setup configures OpenTelemetry when OTEL_EXPORTER_OTLP_ENDPOINT is set.
// Without an endpoint, the application keeps the SDK's no-op providers.
func Setup(ctx context.Context) (func(context.Context) error, error) {
	endpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	if endpoint == "" {
		return func(context.Context) error { return nil }, nil
	}

	serviceName := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME"))
	if serviceName == "" {
		serviceName = "rewind"
	}
	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithAttributes(semconv.ServiceName(serviceName), attribute.String("service.namespace", "rewind")),
	)
	if err != nil {
		return nil, fmt.Errorf("create telemetry resource: %w", err)
	}

	traceExporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create OTLP trace exporter: %w", err)
	}
	metricExporter, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create OTLP metric exporter: %w", err)
	}

	tracerProvider := trace.NewTracerProvider(
		trace.WithBatcher(traceExporter),
		trace.WithResource(res),
	)
	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter)),
	)
	connectionCounter, err := meterProvider.Meter("thirdcoast.systems/rewind/internal/observability").Int64UpDownCounter(
		"http.server.open_connections",
		metric.WithDescription("Open HTTP connections, including idle and hijacked connections."),
	)
	if err != nil {
		_ = tracerProvider.Shutdown(ctx)
		_ = meterProvider.Shutdown(ctx)
		return nil, fmt.Errorf("create HTTP connection metric: %w", err)
	}
	otel.SetTracerProvider(tracerProvider)
	otel.SetMeterProvider(meterProvider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	openHTTPConnections = connectionCounter

	return func(shutdownCtx context.Context) error {
		return errors.Join(tracerProvider.Shutdown(shutdownCtx), meterProvider.Shutdown(shutdownCtx))
	}, nil
}

// InstrumentHTTPConnections records accepted sockets until they close or are hijacked.
func InstrumentHTTPConnections(server *http.Server) {
	if openHTTPConnections == nil {
		openHTTPConnections, _ = otel.Meter("thirdcoast.systems/rewind/internal/observability").Int64UpDownCounter(
			"http.server.open_connections",
			metric.WithDescription("Open HTTP connections, including idle and hijacked connections."),
		)
	}
	previous := server.ConnState
	server.ConnState = func(conn net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			openHTTPConnections.Add(context.Background(), 1)
		case http.StateClosed, http.StateHijacked:
			openHTTPConnections.Add(context.Background(), -1)
		}
		if previous != nil {
			previous(conn, state)
		}
	}
}
