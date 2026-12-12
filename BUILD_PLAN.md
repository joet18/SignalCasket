# SignalCasket Build Plan

## Project stage

SignalCasket has a restored, runnable application foundation for a single-file tailer and HTTP query API. The active `feature/grpc` branch also contains generated protobuf definitions, but the gRPC server and stream behavior are not implemented yet. The immediate next milestone is to settle the gRPC stream direction and contract.

### Evidence from the available Git history

- `cb1e649` through `906cbc3`: initial file input, continuous tailing, EOF polling, and graceful shutdown.
- `ae0df11`: producer/consumer channel refactor.
- `1ed375e`, `92b3c19`, and `a4337c8`: shared log storage, `GET /logs`, and its `limit` parameter.
- `1d0b54a` on `main`: README describes the intended HTTP and gRPC product, but its file layout and implementation description predate the current branch.
- `e27273a` on `feature/grpc`: adds `proto/trailing/trail.proto` and generated Go files, while deleting the prior `main.go` and `handler.go`.
- Current stage-one implementation: restores the tailer and HTTP API under `cmd/` and `internal/`, adds runtime flags and graceful shutdown, and updates the README and module dependencies. This implementation is pending commit and push.

At the time this plan was prepared, `feature/grpc` was the current branch and its upstream was at the same commit. `develop` and `feature/http-api` pointed to `a4337c8`; `main` had a separate README commit. The GitHub CLI could not reach `api.github.com`, so this assessment uses local remote-tracking refs and commit history. It does not include current GitHub issues, pull requests, or activity not fetched into this checkout.

## Recommended sequence

### 1. Restore a runnable application foundation — complete

**Goal:** Keep the proven tailer and HTTP API available as the gRPC service is introduced.

- Restored the tailer and HTTP API behavior on the gRPC work branch while retaining the generated protobuf files.
- Organized runtime code into `cmd/signalcasket`, `internal/app`, `internal/tailer`, `internal/store`, and `internal/httpapi`.
- Replaced the stale flat-file README with the current layout and run instructions.
- Added flags for the input file, HTTP address, and polling interval.
- Added bounded-time HTTP shutdown and context-driven tailer shutdown.

**Done when:** the project builds and starts; it tails the configured file; `/logs` and `/status` remain available; shutdown closes listeners and workers cleanly. Build verification was not available in the implementation environment because the Go toolchain is not installed.

### 2. Define and generate the gRPC contract

**Goal:** Make the current proto a stable, usable API contract.

- Decide whether `IngestLogs` means clients send log entries into SignalCasket or SignalCasket streams tailed entries out to clients. The current name and client-streaming signature describe ingestion, while the repository’s product description emphasizes tailing and streaming logs outward.
- Define fields and semantics for timestamps, source identity, stream completion, and errors. Prefer a protobuf `Timestamp` if timestamps need interoperable parsing rather than an unconstrained string.
- Set a module-aware `go_package` option and generate code using documented, pinned protobuf and gRPC tooling.
- Record the generation command so the checked-in generated files can be reproduced.

**Done when:** the API direction is unambiguous, generated code matches the proto, and a clean checkout can reproduce it using documented commands.

### 3. Implement gRPC and connect it to the log pipeline

**Goal:** Deliver a working stream while preserving the existing HTTP behavior.

- Implement the generated `TrailingService` interface and register it with a gRPC server.
- Reuse the shared log pipeline rather than maintaining separate HTTP and gRPC copies of log data.
- Decide explicitly whether the gRPC service ingests client logs, streams newly tailed logs to subscribers, or exposes separate RPCs for both directions.
- Define backpressure, cancellation, reconnect, and per-client error behavior. Ensure a slow or disconnected client cannot block file tailing indefinitely.
- Run HTTP and gRPC servers under the same application context and shut both down gracefully.

**Done when:** a client can exercise the agreed stream behavior end to end, HTTP queries reflect the same stored entries, and cancellation and server shutdown complete without leaked goroutines.

### 4. Harden storage and tailing behavior

**Goal:** Make behavior predictable for real log files and sustained use.

- Validate `limit` values, including zero, negative, malformed, and very large values; return a clear client error for invalid input.
- Define memory retention limits or a persistence strategy so the in-memory log slice cannot grow without bound.
- Handle file truncation and rotation, partial lines, read errors, and missing files without terminating the whole process unexpectedly.
- Make listener ports and polling interval configurable, and use structured logging for operational errors.

**Done when:** edge cases have documented behavior, memory use is bounded or persistent storage is in place, and the service remains responsive during file and client failures.

### 5. Document, package, and release

**Goal:** Make the service reproducible for contributors and deployable by users.

- Rewrite the README to match the actual package structure, command-line flags, HTTP routes, gRPC contract, and generation workflow.
- Add runnable examples for HTTP queries and the chosen gRPC stream direction.
- Add a Docker image and a minimal deployment example after configuration is stable.
- Add observability (request/stream metrics and health checks) and authentication only when the deployment needs justify them.
- Merge the completed gRPC work back into `develop`, resolve the separate README history on `main`, and update `main` once the integrated release is ready.

**Done when:** a new contributor can build and run the service from the README, and a release includes the same documented API and behavior.

## Priority order

1. Restore the tailer and HTTP implementation on `feature/grpc`.
2. Decide the gRPC stream direction and finalize the proto.
3. Implement and integrate the gRPC server.
4. Bound storage and address file rotation and stream backpressure.
5. Update docs, container packaging, and release branch flow.

Keep the first gRPC milestone narrow: a runnable service with the existing HTTP API plus one clearly defined gRPC streaming use case. Defer persistence, multi-file tailing, authentication, and deployment work until that vertical slice is stable.
