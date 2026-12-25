# SignalCasket

SignalCasket follows a log file and accepts remote log records over gRPC. It stores both sources in a local SQLite database and exposes legacy line queries plus structured event searches over HTTP.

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

By default the HTTP API listens on `127.0.0.1:8080`, the gRPC ingestion service listens on `127.0.0.1:50051`, the tailer checks for new data every second, and the SQLite database is `signalcasket.db` in the current directory. The store retains at most the newest 100,000 records and 64 MiB of event content; the database survives process restarts. These settings can be changed with flags, or with the corresponding `SIGNALCASKET_*` environment variables (`FILE`, `DB_PATH`, `HTTP_ADDR`, `GRPC_ADDR`, `POLL_INTERVAL`, `MAX_RECORDS`, and `MAX_STORE_BYTES`). Flags override environment values. For example:

```sh
go run ./cmd/signalcasket --file application.log --db-path ./data/signalcasket.db --http-addr 127.0.0.1:9090 --grpc-addr 127.0.0.1:50052 --poll-interval 250ms --max-records 250000 --max-store-bytes 134217728
```

Use `--help` to list the available options. The tailer reads existing complete lines and follows appended lines. A line that has not ended with a newline is emitted after its newline arrives. If the file is replaced or truncated, pending unterminated bytes are emitted as a final line and following resumes from the new file contents. A missing file is retried until it appears; transient inspection, open, or read errors are logged and retried. Operational logs are JSON on stderr. Send `Ctrl+C` or `SIGTERM` to stop the process; both servers and the tailer then shut down.

## HTTP API

### `GET /api/v1/events`

Returns recent structured events as JSON records, including the original line,
event timestamp, source identifier, ingestion origin (`file` or `grpc`), and
producer metadata when available: severity, service, environment, revision,
deployment ID, trace ID, and string attributes. The `limit` parameter selects
the newest matching records, returned in ingestion order. Filters can be combined:

```sh
curl 'http://localhost:8080/api/v1/events?limit=20'
curl 'http://localhost:8080/api/v1/events?service=checkout&severity=error&from=2026-01-01T00:00:00Z'
```

Supported exact-match filters are `source_id`, `origin`, `severity`, `service`,
`environment`, `revision`, `deployment_id`, and `trace_id`. Inclusive `from`
and `to` timestamps use RFC3339. Use `before_id` with `limit` to fetch older
pages; take the smallest `id` from the current page and pass it as the next
`before_id`. Results are ordered by ingestion ID from oldest to newest within
each page. Invalid limits, cursors, timestamps, and reversed time ranges return
`400 Bad Request`.

This endpoint preserves source context for debugging integrations while the
existing `/logs` response remains a JSON array of strings for compatibility.

### `GET /api/v1/incidents`

Returns recent incident summaries derived from retained events. Only events
with severity `error` or `fatal` start an incident; related events with other
severities are included as context. Trace IDs group across services. Without a
trace ID, the service groups within fixed five-minute UTC buckets using service
and deployment, service and revision, service, or source ID in that order.
Each summary includes its correlation rule, time span, services, severity
counts, stable ID, and detail URL:

```sh
curl 'http://localhost:8080/api/v1/incidents?service=checkout&limit=50'
# Copy an incident URL from the list response, then request it:
curl http://localhost:8080/api/v1/incidents/inc_0123456789abcdef0123456789abcdef
```

The list defaults to 100 results and accepts limits from 1 to 500. Filters may
include `source_id`, `origin`, `service`, `environment`, `revision`,
`deployment_id`, `trace_id`, and inclusive RFC3339 `from`/`to` bounds. Filtering
happens after correlation so a service filter does not remove other services'
events from a matching trace. Incident time filters select incidents whose
observed time span overlaps the requested interval.

The detail route returns up to 200 related event records, capped at 1 MiB of
event content, and sets `events_truncated` when the preview reaches either cap.
The event list is the earliest retained sample; use `/api/v1/events` with the
incident's trace or
service/deployment/time context to page through the full retained records.

File tailing extracts known fields from JSON object lines: `timestamp` or
`time`, `severity` or `level`, `service`, `environment`, `revision`,
`deployment_id`, `trace_id`, and string `attributes`. The original line is
always preserved. Plain text lines and invalid JSON remain unclassified; the
service does not infer severity from message wording.

### `GET /logs`

Returns the stored lines as a JSON array. An optional non-negative `limit` returns only the newest lines:

```sh
curl http://localhost:8080/logs
curl 'http://localhost:8080/logs?limit=10'
```

`limit=0` returns all retained lines; positive limits return the newest lines. Values above `10000`, malformed values, and negative values return `400 Bad Request`.

SQLite retains at most `--max-records` newest entries (default `100000`) and `--max-store-bytes` of line and metadata string content (default `67108864` bytes). This content budget includes source IDs and structured attributes. When either cap is reached, it deletes the oldest records to make room, including during startup if limits were lowered. A single remote record larger than the byte cap is rejected; a tailed file line larger than the configured byte cap is logged and skipped. Both flags must be positive integers. The service opens one SQLite database for writing; do not run multiple SignalCasket processes against the same database file.

### `GET /status`

Returns `Signalcasket is running` with HTTP 200 while the API is available:

```sh
curl http://localhost:8080/status
```

### `GET /metrics`

Returns Prometheus text exposition with process uptime, goroutines, Go memory,
retained event counts and bytes, configured store limits, and HTTP request
counters by a fixed route and status-class set. Labels are bounded so request
paths cannot create unbounded metric series:

```sh
curl http://127.0.0.1:8080/metrics
```

## Local operator CLI

`cmd/signalctl` reads the local HTTP API and displays event searches, incident
context, and risk report explanations. It refuses non-loopback API URLs. The
default API is `http://127.0.0.1:8080`; use `--api` before the command or set
`SIGNALCASKET_API` to select another local address:

```sh
go run ./cmd/signalctl status
go run ./cmd/signalctl events --service checkout --severity error --limit 20
go run ./cmd/signalctl events --trace trace-123 --json
go run ./cmd/signalctl incidents --service checkout
go run ./cmd/signalctl incidents inc_0123456789abcdef0123456789abcdef
go run ./cmd/signalctl explain --report ./risk-evaluation.json
go run ./cmd/signalctl backup --output ./signalcasket-backup.jsonl
go run ./cmd/signalctl restore --input ./signalcasket-backup.jsonl --db-path ./restored/signalcasket.db
```

The JSONL backup contains retained events fetched through bounded cursor pages.
Restore creates a new SQLite database, assigns new local event IDs, applies the
requested retention limits, and refuses to replace an existing target. Keep
backup files private because they contain the original log content and metadata.
Backups are logical exports from the event API; they do not include repository
evidence datasets or risk reports. Run them while ingestion is quiet to reduce
the chance of a changing live event set during pagination.

The service and CLI currently have no authentication or TLS. The server binds
to loopback by default and the Compose host ports are loopback-only. Do not
change either bind address to expose this service to a network until
authentication, TLS, and secret-redaction controls are implemented.

## Local container deployment

Docker Compose builds the service image, mounts a local log directory read-only, stores the database in the persistent `signalcasket-data` named volume, and binds both ports to loopback so the example is accessible only from this machine. Create the input file and start the service:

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

`docker compose down` keeps the database volume. `docker compose down -v`
removes it and permanently deletes the stored event history.

The container listens on HTTP `8080` and gRPC `50051`; it does not configure TLS or authentication. Keep this sample deployment on a trusted local machine. The container and Go client example are defined in `Dockerfile`, `compose.yaml`, and `examples/go-ingest`.

## Project layout

```text
cmd/signalcasket/       Command-line entry point and signal handling
cmd/signalctl/          Local event, incident, risk explanation, and backup CLI
internal/app/           Runtime wiring and graceful shutdown
internal/httpapi/       HTTP routes
internal/store/         Bounded event store with SQLite persistence and migrations
internal/tailer/        File following
proto/signalcasket/v1/  Versioned protobuf service contract
gen/go/signalcasket/v1/ Generated Go protobuf and gRPC types
internal/grpcapi/       gRPC ingestion implementation
examples/go-ingest/     Small stdin-to-gRPC producer
Dockerfile              Multi-stage container build
compose.yaml            Local Compose deployment
```

## Protobuf contract

`signalcasket.v1.TrailingService` exposes client-streaming `IngestLogs`: remote producers send `LogLine` records and receive an `IngestLogsResponse` after closing the stream. Each record requires line content, a valid protobuf timestamp, and a non-empty producer `source_id`. Optional context includes severity, service, environment, revision, deployment ID, trace ID, and string attributes. Accepted records are written to the same SQLite database as file-tail events and are visible through `/api/v1/events`; `/logs` remains an array of line strings.

The server handles each stream synchronously without an unbounded per-client queue. It accepts at most 32 active ingestion streams, 10,000 records and 8 MiB per stream, with a 256 KiB maximum line and a 1 MiB maximum gRPC message. It validates metadata sizes and supported severity values. If a stream fails after some records have been accepted, those records remain stored; the summary response is sent only when the client closes the stream successfully. Retries may duplicate accepted records because producers do not yet send an idempotency key. The contract is defined in `proto/signalcasket/v1/trailing.proto`.

To regenerate Go code, install `protoc` 3.21.12 and Go, then run:

```sh
make generate-proto
```

The target pins `protoc-gen-go` 1.36.11 and `protoc-gen-go-grpc` 1.6.2, generates into the module-aware `gen/go/signalcasket/v1` package, and keeps its local tool binaries under the ignored `.tools/` directory.

The SQLite store is bounded by record and content-byte limits; oldest entries are deleted at capacity. The current ingestion contract is at-least-once: retrying a record may create a duplicate because the protobuf contract has no producer event ID or deduplication key. File lines larger than 1 MiB are skipped and logged. File replacement and truncation are handled; multi-file tailing remains future work. See [ORCHESTRATOR_PLAN.md](ORCHESTRATOR_PLAN.md) for the orchestrator delivery plan.

## Local risk-model evaluation

After creating an evidence dataset, run the local evaluator:

```sh
go run ./cmd/riskmodel --dataset ./local-evidence.json --output ./risk-evaluation.json
```

The first baseline uses regularized logistic regression with current change
size, prior 90-day file churn, prior 365-day confirmed fixes, and prior
90-day failed tests for the same path. It excludes test results at or after
the change timestamp. Revisions are split in time into training, calibration,
and holdout periods; revisions with equal timestamps stay together. The report
includes precision, recall, Brier score, calibration bins, a historical-rate
baseline, coefficients, support counts, and feature contributions. Candidate
scores are emitted only when the logistic model beats the historical-rate
baseline on holdout Brier score.

Training requires at least 60 labeled file samples, 12 positive and 12 negative
labels, and 20 distinct labeled revisions. The time split must also contain
both classes in the training and holdout periods and enough examples to fit the
calibrator. Otherwise the report says `insufficient_data` and includes no risk
scores. If the model does not beat the baseline, it reports
`not_better_than_baseline` and suppresses candidate scores. Service error
changes are not a feature yet because the evidence dataset does not link
runtime incidents to source files.

## Local repository evidence

`cmd/evidence` exports Git commit dates, parent revisions, changed-file line
counts, optional `go test -json` summaries for multiple historical runs, and
per-file follow-up labels. It reads only the explicitly named local repository
and does not copy source file
contents or contact an issue tracker. The output contains repository-relative
paths and should be stored locally:

Two native Go helpers prepare the inputs without inventing labels. The review
template lists commits and changed paths for human inspection; its blank,
`unreviewed` rows are not valid bug-fix evidence. `capture-tests` checks out the
exact revision in a disposable worktree, runs its tests, and records protected
JSON artifacts plus a manifest entry:

```sh
go run ./cmd/evidence review-template \
  --repo /absolute/path/to/SignalCasket \
  --ref feature/log-orchestrator \
  --output ./bug-fix-review-template.jsonl

go run ./cmd/evidence capture-tests \
  --repo /absolute/path/to/SignalCasket \
  --revision FULL_COMMIT_HASH \
  --output-dir ./evidence-inputs
```

Inspect the review template against linked bug reports and fixing commits.
Copy only confirmed fixes into a separate `bug-fixes.jsonl`; do not pass the
unreviewed template as labels. The test capture command records failed runs as
evidence too. It executes the repository's Go tests at the selected commit.

Import the prepared test manifest and manually reviewed links:

```sh
go run ./cmd/evidence \
  --repo /absolute/path/to/SignalCasket \
  --ref HEAD \
  --test-manifest ./evidence-inputs/test-manifest.jsonl \
  --bug-fixes ./bug-fixes.jsonl \
  --output ./local-evidence.json
```

Each test-manifest JSONL record names one artifact, tested revision, command,
and RFC3339 start/finish times. Relative artifact paths resolve beside the
manifest. Additional records import more runs.

The `--bug-fixes` option accepts JSON Lines with an explicit commit, issue
reference, confirmer, and confirmation method (`issue_linked`, `manual_review`,
or `regression_test`):

```json
{"revision":"FULL_FIX_COMMIT_HASH","issue_ref":"https://example.invalid/issues/42","confirmed_by":"reviewer","confirmation_method":"manual_review"}
```

A changed-file sample is positive when a later confirmed fix touches that same
path within the default 90-day horizon. Samples without a matching link remain
`unknown` unless `--coverage-complete-through` declares that bug-fix link
coverage is complete beyond their full horizon; only then may they be labeled
negative. Commit messages alone never create labels. The dataset records source
revisions, issue references, artifact SHA-256, test command/times, and label
provenance.

For a full, non-shallow Git history, `--unchanged-path-coverage-through` can
also establish conservative negatives. A sample is negative only if its full
follow-up window ends by that date and no later reachable commit changes the
exact path in the window. Merge changes are checked against the first parent.
Any changed path without a confirmed fix remains unknown. The date must be no
later than the latest reachable commit and the collection time. This method
covers the selected Git history and exact paths only.

The importer reports `ready_for_evaluation` when basic label counts meet the
model minimums. The evaluator also checks chronological split support and
baseline performance before emitting candidate scores.
