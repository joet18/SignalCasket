# SignalCasket

SignalCasket follows a log file and accepts remote log records over gRPC. It stores both sources in memory and exposes the lines through an HTTP query API.

## Requirements

- Go 1.26.4 or later

## Build and run

Start SignalCasket with a path to the file to follow:

```sh
go run ./cmd/signalcasket --file /path/to/application.log
```

The file may also be supplied as the first positional argument:

```sh
go run ./cmd/signalcasket /path/to/application.log
```

By default the HTTP API listens on `:8080`, the gRPC ingestion service listens on `:50051`, the tailer checks for new data every second, and the in-memory store retains the newest 100,000 records. These settings can be changed:

```sh
go run ./cmd/signalcasket --file application.log --http-addr 127.0.0.1:9090 --grpc-addr 127.0.0.1:50052 --poll-interval 250ms --max-records 250000 --max-store-bytes 134217728
```

Use `--help` to list the available options. The tailer reads existing complete lines and follows appended lines. A line that has not ended with a newline is emitted after its newline arrives. If the file is replaced or truncated, pending unterminated bytes are emitted as a final line and following resumes from the new file contents. A missing file is retried until it appears; transient inspection, open, or read errors are logged and retried. Operational logs are JSON on stderr. Send `Ctrl+C` or `SIGTERM` to stop the process; both servers and the tailer then shut down.

## HTTP API

### `GET /api/v1/events`

Returns recent structured events as JSON records, including the original line,
event timestamp, source identifier, ingestion origin (`file` or `grpc`), and
producer metadata when available: severity, service, environment, revision,
deployment ID, trace ID, and string attributes. The `limit` parameter selects
the newest matching records, returned in chronological order. Filters can be combined:

```sh
curl 'http://localhost:8080/api/v1/events?limit=20'
curl 'http://localhost:8080/api/v1/events?service=checkout&severity=error&from=2026-01-01T00:00:00Z'
```

Supported exact-match filters are `source_id`, `origin`, `severity`, `service`,
`environment`, `revision`, `deployment_id`, and `trace_id`. Inclusive `from`
and `to` timestamps use RFC3339. Invalid limits, timestamps, and reversed time
ranges return `400 Bad Request`.

This endpoint preserves source context for debugging integrations while the
existing `/logs` response remains a JSON array of strings for compatibility.

### `GET /logs`

Returns the stored lines as a JSON array. An optional non-negative `limit` returns only the newest lines:

```sh
curl http://localhost:8080/logs
curl 'http://localhost:8080/logs?limit=10'
```

`limit=0` returns all retained lines; positive limits return the newest lines. Values above `10000`, malformed values, and negative values return `400 Bad Request`.

The in-memory store retains at most `--max-records` newest entries (default `100000`) and `--max-store-bytes` of line and metadata string content (default `67108864` bytes). This content budget includes source IDs and structured attributes. When either cap is reached, it drops the oldest records to make room. A single remote record larger than the byte cap is rejected; a tailed file line larger than the configured byte cap is logged and skipped. Both flags must be positive integers. `GET /logs` with `limit=0` can return the full retained set.

### `GET /status`

Returns `Signalcasket is running` with HTTP 200 while the API is available:

```sh
curl http://localhost:8080/status
```

## Local container deployment

Docker Compose builds the service image, mounts a local log directory read-only, and binds both ports to loopback so the example is accessible only from this machine. Create the input file and start the service:

```sh
mkdir -p logs
touch logs/application.log
docker compose up --build -d
```

The example gRPC producer reads lines from standard input, sends them with a
source ID, timestamp, and optional deployment context, then prints the server's
received-line count:

```sh
printf 'worker started\njob completed\n' | go run ./examples/go-ingest --addr localhost:50051 --source-id worker-1 --severity info --service checkout --environment local --revision 91acb3e --deployment-id dev-2026-01
curl 'http://localhost:8080/api/v1/events?service=checkout&environment=local&limit=10'
docker compose logs -f signalcasket
docker compose down
```

The container listens on HTTP `8080` and gRPC `50051`; it does not configure TLS or authentication. Keep this sample deployment on a trusted local machine. The container and Go client example are defined in `Dockerfile`, `compose.yaml`, and `examples/go-ingest`.

## Project layout

```text
cmd/signalcasket/       Command-line entry point and signal handling
internal/app/           Runtime wiring and graceful shutdown
internal/httpapi/       HTTP routes
internal/store/         Thread-safe in-memory log store
internal/tailer/        File following
proto/signalcasket/v1/  Versioned protobuf service contract
gen/go/signalcasket/v1/ Generated Go protobuf and gRPC types
internal/grpcapi/       gRPC ingestion implementation
examples/go-ingest/     Small stdin-to-gRPC producer
Dockerfile              Multi-stage container build
compose.yaml            Local Compose deployment
```

## Protobuf contract

`signalcasket.v1.TrailingService` exposes client-streaming `IngestLogs`: remote producers send `LogLine` records and receive an `IngestLogsResponse` after closing the stream. Each record requires line content, a valid protobuf timestamp, and a non-empty producer `source_id`. Accepted records are written to the same store as the file tailer and are visible through `GET /logs`. The HTTP response remains an array of line strings.

The server handles each stream synchronously without an unbounded per-client queue. It accepts at most 32 active ingestion streams, 10,000 records and 8 MiB per stream, with a 256 KiB maximum line and a 1 MiB maximum gRPC message. If a stream fails after some records have been accepted, those records remain stored; the summary response is sent only when the client closes the stream successfully. The contract is defined in `proto/signalcasket/v1/trailing.proto`.

To regenerate Go code, install `protoc` 3.21.12 and Go, then run:

```sh
make generate-proto
```

The target pins `protoc-gen-go` 1.36.11 and `protoc-gen-go-grpc` 1.6.2, generates into the module-aware `gen/go/signalcasket/v1` package, and keeps its local tool binaries under the ignored `.tools/` directory.

The store is in memory and bounded by record and content-byte limits, so records are lost on restart and oldest entries are dropped at capacity. File lines larger than 1 MiB are skipped and logged. File replacement and truncation are handled; persistence and multi-file tailing remain future work. See [BUILD_PLAN.md](BUILD_PLAN.md) for the release and future-work status.
