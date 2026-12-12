# SignalCasket

SignalCasket follows a log file, keeps its lines in memory, and exposes them through an HTTP query API. The repository defines a versioned protobuf contract for remote log ingestion; the gRPC server implementation is the next milestone.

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

By default the HTTP API listens on `:8080` and the tailer checks for new data every second. Both settings can be changed:

```sh
go run ./cmd/signalcasket --file application.log --http-addr 127.0.0.1:9090 --poll-interval 250ms
```

Use `--help` to list the available options. The tailer reads existing complete lines and follows appended lines. A line that has not ended with a newline is emitted after its newline arrives. Send `Ctrl+C` or `SIGTERM` to stop the process; the HTTP server and tailer then shut down.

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
```

## Protobuf contract

`signalcasket.v1.TrailingService` defines client-streaming `IngestLogs`: remote producers send `LogLine` records and receive an `IngestLogsResponse` after closing the stream. Each record has line content, a protobuf timestamp, and a producer `source_id`. The contract is defined in `proto/signalcasket/v1/trailing.proto`; server behavior is not implemented yet.

To regenerate Go code, install `protoc` 3.21.12 and Go, then run:

```sh
make generate-proto
```

The target pins `protoc-gen-go` 1.36.11 and `protoc-gen-go-grpc` 1.6.2, generates into the module-aware `gen/go/signalcasket/v1` package, and keeps its local tool binaries under the ignored `.tools/` directory.

The current store is in memory and grows for the lifetime of the process. File rotation, persistence, multi-file tailing, and the gRPC server are not implemented yet. See [BUILD_PLAN.md](BUILD_PLAN.md) for the next milestones.
