# SignalCasket Build Plan

## Project stage

SignalCasket has a runnable single-file tailer, an HTTP query API, a versioned gRPC client-streaming ingestion service, bounded in-memory retention, and local container packaging. The remaining release work is branch integration and a reviewed release merge.

### Evidence from the available Git history

- `cb1e649` through `906cbc3`: initial file input, continuous tailing, EOF polling, and graceful shutdown.
- `ae0df11`: producer/consumer channel refactor.
- `1ed375e`, `92b3c19`, and `a4337c8`: shared log storage, `GET /logs`, and its `limit` parameter.
- `1d0b54a` on `main`: README describes the intended HTTP and gRPC product, but its file layout and implementation description predate the current branch.
- `e27273a` on `feature/grpc`: adds `proto/trailing/trail.proto` and generated Go files, while deleting the prior `main.go` and `handler.go`.
- `42d51d5` on `feature/grpc`: restores the tailer and HTTP API under `cmd/` and `internal/`, adds runtime flags and graceful shutdown, and updates the README.
- `a329960` on `feature/grpc`: records module checksums and indirect dependencies required for reproducible builds.
- `530b6bd` on `feature/grpc`: implements gRPC ingestion into the shared store.
- `7db60f5` on `feature/grpc`: bounds storage and hardens file tailing.

The history above records the local and remote-tracking state observed before these implementation commits. GitHub issue and pull-request activity was unavailable during that initial assessment, so this plan focuses on fetched commit history and the checked-out source.

## Recommended sequence

### 1. Restore a runnable application foundation — complete

**Goal:** Keep the proven tailer and HTTP API available as the gRPC service is introduced.

- Restored the tailer and HTTP API behavior on the gRPC work branch while retaining the generated protobuf files.
- Organized runtime code into `cmd/signalcasket`, `internal/app`, `internal/tailer`, `internal/store`, and `internal/httpapi`.
- Replaced the stale flat-file README with the current layout and run instructions.
- Added flags for the input file, HTTP address, and polling interval.
- Added bounded-time HTTP shutdown and context-driven tailer shutdown.
- Confirmed the service starts, returns status and existing logs, sees an appended line, validates `limit`, and stops cleanly on interrupt.

**Done when:** the project builds and starts; it tails the configured file; `/logs` and `/status` remain available; shutdown closes listeners and workers cleanly. Verified with Go 1.26.5 using `go build ./...` and a live HTTP smoke check.

### 2. Define and generate the gRPC contract — complete

**Goal:** Make the current proto a stable, usable API contract.

- Chose client-streaming ingestion: remote producers send log records to SignalCasket and receive a summary when their stream closes.
- Added a versioned schema at `proto/signalcasket/v1/trailing.proto` with line content, a protobuf timestamp, source identity, and an ingestion response.
- Set the module-aware Go package to `github.com/joet18/signalcasket/gen/go/signalcasket/v1` and generated both Go message and gRPC service files.
- Added `make generate-proto`, pinning `protoc` 3.21.12, `protoc-gen-go` 1.36.11, and `protoc-gen-go-grpc` 1.6.2. It reuses correctly versioned tools and keeps local binaries ignored under `.tools/`.
- Updated the README and scoped the binary ignore patterns so they do not hide nested source packages.

**Done when:** the API direction is unambiguous, generated code matches the proto, and a clean checkout can reproduce it using documented commands. Verified by regenerating with network access disabled after installing the pinned tools, then running `go build ./...` successfully.

### 3. Implement gRPC and connect it to the log pipeline

**Status: complete.**

**Goal:** Deliver a working stream while preserving the existing HTTP behavior.

- Implement the generated `TrailingService` interface and register it with a gRPC server.
- Append accepted remote records to the same shared store used by file tailing and HTTP queries.
- Define timestamp validation, source identity handling, stream cancellation, and response counts.
- Set stream size and backpressure behavior so one client cannot exhaust memory or block file tailing indefinitely.
- Run HTTP and gRPC servers under the same application context and shut both down gracefully.
- Added a configurable gRPC listener (`--grpc-addr`, default `:50051`), a 1 MiB maximum inbound message, a 32-stream concurrency cap, a 10,000-record and 8 MiB stream budget, and a 256 KiB line limit.
- Verified with `go build ./...` and a live gRPC client smoke check that sent two records and read both through `GET /logs`; confirmed clean shutdown on interrupt.

**Done when:** a client can exercise the agreed stream behavior end to end, HTTP queries reflect the same stored entries, and cancellation and server shutdown complete without leaked goroutines.

### 4. Harden storage and tailing behavior

**Status: complete.**

**Goal:** Make behavior predictable for real log files and sustained use.

- Validate `limit` values, including zero, negative, malformed, and very large values; return a clear client error for invalid input.
- Define memory retention limits or a persistence strategy so the in-memory log slice cannot grow without bound.
- Handle file truncation and rotation, partial lines, read errors, and missing files without terminating the whole process unexpectedly.
- Make listener ports and polling interval configurable, and use structured logging for operational errors.
- Added configurable ring-buffer caps (`--max-records`, default 100,000, and `--max-store-bytes`, default 64 MiB); oldest records are evicted as new entries arrive after either cap.
- Capped tailed file lines at 1 MiB and skip/log oversized lines so a single unterminated file line cannot grow memory without bound.
- Capped positive HTTP query limits at 10,000; `limit=0` returns all retained entries, while malformed, negative, or oversized limits return `400`.
- Reworked the tailer to retry missing files and transient filesystem errors, detect path replacement and truncation, and resume from the beginning after a change. Pending partial bytes are emitted as a final line when the file changes; ordinary partial lines wait for their newline.
- Switched operational logging to JSON structured logs on stderr.
- Verified with `go build ./...`, diff checks, and live smoke checks for retention, HTTP limit rejection, missing-file recovery, append following, truncation, and replacement behavior.

**Done when:** edge cases have documented behavior, memory use is bounded or persistent storage is in place, and the service remains responsive during file and client failures.

### 5. Document, package, and release

**Status: release preparation complete; branch integration pending review.**

**Goal:** Make the service reproducible for contributors and deployable by users.

- Rewrite the README to match the actual package structure, command-line flags, HTTP routes, gRPC contract, and generation workflow.
- Add runnable examples for HTTP queries and the chosen gRPC stream direction.
- Add a Docker image and a minimal deployment example after configuration is stable.
- Add observability (request/stream metrics and health checks) and authentication only when the deployment needs justify them.
- Merge the completed gRPC work back into `develop`, resolve the separate README history on `main`, and update `main` once the integrated release is ready.
- Rewrote the README for the current packages, flags, HTTP behavior, gRPC contract, and local use.
- Added a stdin-to-gRPC Go producer example and a loopback-only Docker Compose deployment with a multi-stage image build and HTTP health check.
- Kept metrics and authentication out of this local development package; the Compose example is explicitly limited to trusted local use.
- The feature branch is ahead of `develop`; release branch merges are held for final review rather than silently changing the shared release branches.

**Done when:** a new contributor can build and run the service from the README, and a reviewed release includes the same documented API and behavior.

## Priority order

1. Review and integrate `feature/grpc` into `develop`.
2. Resolve README history when preparing the eventual `main` release.
3. Add persistence and multi-file tailing if deployment needs require them.

Keep the first gRPC milestone narrow: a runnable service with the existing HTTP API plus one clearly defined gRPC streaming use case. Defer persistence, multi-file tailing, authentication, and deployment work until that vertical slice is stable.
