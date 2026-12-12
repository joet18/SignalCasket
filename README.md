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

By default the HTTP API listens on `:8080`, the gRPC ingestion service listens on `:50051`, and the tailer checks for new data every second. These settings can be changed:

```sh
go run ./cmd/signalcasket --file application.log --http-addr 127.0.0.1:9090 --grpc-addr 127.0.0.1:50052 --poll-interval 250ms
```

Use `--help` to list the available options. The tailer reads existing complete lines and follows appended lines. A line that has not ended with a newline is emitted after its newline arrives. Send `Ctrl+C` or `SIGTERM` to stop the process; both servers and the tailer then shut down.

## HTTP API

### `GET /logs`

Returns the stored lines as a JSON array. An optional non-negative `limit` returns only the newest lines:

```sh
curl http://localhost:8080/logs
curl 'http://localhost:8080/logs?limit=10'
```

`limit=0` returns all stored lines. A malformed or negative limit returns `400 Bad Request`.

### `GET /status`

Returns `Signalcasket is running` with HTTP 200 while the API is available:

```sh
curl http://localhost:8080/status
```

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
```

## Protobuf contract

`signalcasket.v1.TrailingService` exposes client-streaming `IngestLogs`: remote producers send `LogLine` records and receive an `IngestLogsResponse` after closing the stream. Each record requires line content, a valid protobuf timestamp, and a non-empty producer `source_id`. Accepted records are written to the same store as the file tailer and are visible through `GET /logs`. The HTTP response remains an array of line strings.

The server handles each stream synchronously without an unbounded per-client queue. It accepts at most 32 active ingestion streams, 10,000 records and 8 MiB per stream, with a 256 KiB maximum line and a 1 MiB maximum gRPC message. If a stream fails after some records have been accepted, those records remain stored; the summary response is sent only when the client closes the stream successfully. The contract is defined in `proto/signalcasket/v1/trailing.proto`.

To regenerate Go code, install `protoc` 3.21.12 and Go, then run:

```sh
make generate-proto
```

The target pins `protoc-gen-go` 1.36.11 and `protoc-gen-go-grpc` 1.6.2, generates into the module-aware `gen/go/signalcasket/v1` package, and keeps its local tool binaries under the ignored `.tools/` directory.

The current store is in memory and grows for the lifetime of the process. File rotation, persistence, and multi-file tailing remain future work. See [BUILD_PLAN.md](BUILD_PLAN.md) for the next milestones.
