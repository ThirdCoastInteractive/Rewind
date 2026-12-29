# Server observability plan

## Decision

Keep Graphite for the existing sitespeed.io browser benchmark history. Add an OpenTelemetry pipeline for application traces (and optionally service metrics) with ClickHouse/ClickStack as the trace store and investigation UI. Graphite is a time-series metrics sink; it is not a distributed trace store and cannot show a request's parent/child spans. ClickHouse is only justified here if we want searchable OTel traces, logs, and high-cardinality attributes with the ClickStack UI. Do not dual-write the same metrics to both systems without a concrete dashboard need.

## Request path

```text
Browser / API client
  -> Echo server span (route template, method, status, duration, request ID)
    -> handler spans for costly operations (search, file/blob, external ML calls)
      -> pgx spans (operation, duration, error, connection events)
        -> PostgreSQL
  -> OTLP -> OpenTelemetry Collector / ClickStack -> ClickHouse -> HyperDX UI
```

Trace context must stay in `context.Context` from Echo request through `dbc.Queries(c.Request().Context())` and the pgx calls. This makes SQL spans children of the inbound HTTP span. Worker work that begins from queue polling has no incoming request context; create a job span when claiming/processing the job and persist trace context only for explicit asynchronous handoffs where continuity is useful.

## Instrumentation choices

- Initialize one OpenTelemetry SDK/provider and W3C Trace Context + Baggage propagator at process startup; shut it down with the existing application context.
- Add Echo v4 compatible OpenTelemetry middleware at the top of `setupMiddleware()`, after request-ID setup and before application middleware.
- Attach a pgx v5 `QueryTracer` to the shared pool config in `internal/application/postgres.go`, preserving the existing slow-query tracer by composing both tracers. Add pool stats instrumentation as metrics.
- Keep SQL parameter values out of spans (the pgx instrumentation omits them by default). Parameterized SQL statement text helps identify hot queries without recording the user's search term. Never export cookies, bearer tokens, request bodies, or raw user search terms as attributes.
- Add targeted child spans around search handlers and expensive downstream calls. HTTP+DB spans give broad coverage; targeted spans name business phases without instrumenting every helper.
- Preserve existing request logs; add trace_id/span_id fields so logs can jump to traces.

## Search performance diagnosis

Use sitespeed.io/Browsertime for end-to-end page and browser timings, retaining Graphite as-is. For the search API, add a reproducible browser journey and an API-level benchmark against a known test dataset. In ClickStack, compare HTTP route latency with child PostgreSQL spans and query fingerprints, then use `EXPLAIN (ANALYZE, BUFFERS)` on the implicated query before changing indexes or query structure. Record p50/p95 and database pool wait/usage alongside latency.

## Implemented

- Process startup configures OTLP/HTTP trace and metric exporters only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. Defaults are `service.name=rewind`, W3C trace-context and baggage propagation, and batch/periodic export. Exporter setup errors are logged and do not prevent Rewind from starting.
- Echo's official v4 middleware is registered immediately after request-ID middleware. Route spans and HTTP duration metrics therefore cover the shared server chain; existing request logs include the trace and span IDs.
- The shared pgx pool records query spans and pool statistics. Its query tracer composes with the existing slow-query logger. Parameter values remain excluded from spans. An HTTP server connection-state metric counts accepted sockets until close or hijack, including idle and WebSocket connections.
- `observability.Start` names the slow shared work: `ffmpeg`, `yt-dlp`, `stitch.live_preview` (with `censor.clip`, `censor.load`, and `stitch.timeline`), `poster.template`, `poster.render`, `whisper`, and `ollama.chat`. Queue jobs that have no inbound request use `job.download`, `job.ingest`, `job.assets`, `job.export`, and `job.ml`. Span attributes are an operation name, a byte count, a template key, or a job id. They do not include cookies, tokens, request bodies, filter graphs, or search text.
- `rewind-ml` calls the same setup when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. The workstation overlay exports it as service `rewind-ml` to the same ClickStack receiver. `ml.Dockerfile` copies `internal/observability` with the other worker packages.
- `docker-compose.observability.yml` adds ClickStack to the workstation source-build stack. `make up` builds Rewind with the overlay and starts the stack; `make up-fast` starts it without building. The UI is on `http://localhost:8130`. `make down` stops ClickStack with the app. `make observability-down` stops only ClickStack. `make observability-check` lists recent stored span names and counts. This local all-in-one setup is for development and investigation, not a production HA deployment.
- ClickStack's OTLP receiver requires an ingestion authorization header. `make up` creates a random local `CLICKSTACK_API_KEY` in the git-ignored `.env` file when one is not set, configures the ClickStack `INGESTION_API_KEY`, and passes the same value as Rewind's `OTEL_EXPORTER_OTLP_HEADERS`. This avoids needing to copy a key from HyperDX Team Settings. Pin ClickStack at a release that honors `INGESTION_API_KEY`; older all-in-one images may ignore the configured key and reject exports with `401 Unauthorized`.
- The UI binds to all workstation interfaces on host port 8130 by default; set `CLICKSTACK_BIND_ADDRESS=127.0.0.1` to restrict it to localhost. Set `CLICKSTACK_EXTERNAL_URL` in `.env` when using a workstation hostname or LAN IP so HyperDX generates the right links. `make up` creates a stable `CLICKSTACK_SESSION_SECRET` so API restarts do not invalidate sessions. HyperDX Mongo metadata uses the persistent `clickstack-mongo` Compose volume; ClickHouse traces remain in `bin/dev/clickstack/data`.
- HyperDX Search initially selects the Logs source, which stays empty because this setup currently exports traces and metrics, not OpenTelemetry logs. Select the Traces source and use a recent time range to see Echo and pgx spans. `make observability-check` reports trace spans from the last five minutes, not lifetime totals.
- Existing sitespeed.io, Graphite, and Grafana targets are unchanged.

## Investigating DVR playback

Run `make observability-dvr` for the last 50 DVR spans in the past 15 minutes. In ClickStack select Traces, filter on `SpanAttributes.video.id`, then use `SpanAttributes.playback.id` to follow one player attachment across HTTP requests. The playback ID is random and independent of the login session. Use each TraceId to inspect its parent HTTP request and database calls. The client sends numeric timings and fixed event names through the authenticated video API. No browser exporter key is required.

- `dvr.client` reports the engine, event, position, seek target, duration and forward buffer. Read `playback.elapsed_ms` for time from player initialization to ready, seeking to seeked, or waiting to playing. The server span duration measures handling of the report. A user pause can extend the interval until playing.
- `dvr.playlist` and `dvr.range` include response status and bytes. A partial response includes first and last byte offsets and the total file size. Compare the requested time with the range. Starting at zero should request the head of the file. An untagged request may be an old client.
- `dvr.publish` measures a preview update and includes the fragment count, total bytes, through time in seconds and whether it advanced or failed. `dvr.transcribe.enqueue` records the interval, priority and ML job ID. These background spans share the video ID with playback. Queueing does not imply transcription has finished.

- `dvr.diarize` is the worker's bounded speaker pass. `dvr.context.enqueue` and `dvr.context.publish` share the same video ID and absolute interval fields (`dvr.start_s`, `dvr.end_s`). On publication inspect `dvr.turns`, `dvr.windows` and `dvr.shorts`. A window without turns can reflect silence or the transcript-only fallback. Check `live_speaker_state.state->'coverage'` for completed audio ranges and `context_window_sets.metrics` for published intervals.

- `dvr.tail.publish` reports the final fragment count and playable time, plus the last partial caption interval when needed. Filter by `job.id` or `video.id`. To measure actual transfer, look for the job log's `Kick DVR tail` line with missing ranges and bytes. The downloader's final file size includes the saved prefix.

## Next steps

1. Verify a browser request that queries Postgres appears in ClickStack as one trace with an Echo server span and child pgx query spans.
2. Add a focused search journey to the sitespeed suite, capture baseline timings, and correlate slow searches with their database spans and pool wait metrics.
3. Review trace retention and sampling volume with representative workload before enabling export in production Compose files. The default exporter is disabled unless an OTLP endpoint is configured.

## Code generation

There is no generated route or middleware registry in this server. `setupMiddleware()` is the central explicit registration point; generation would add complexity without removing meaningful wiring. Existing sqlc and templ generation are unrelated and should remain unchanged.
