# SignalCasket Log Orchestrator Plan

## Goal

Grow SignalCasket from a bounded log collector into a local-first debugging
orchestrator that connects runtime evidence to code changes and test outcomes.
It should explain what evidence led to an alert or risk score. A statistical
score is a triage aid, not a claim that a specific change contains a bug.

## Current foundation

SignalCasket follows one file, accepts streamed structured records over gRPC,
persists a bounded event history in SQLite, and exposes legacy and structured
HTTP queries. The versioned event API preserves source context and filters by
metadata and time while `/logs` keeps its original string-array response.

## Build sequence

### 1. Preserve debuggable event context — complete

- Give every event a timestamp, source identity, and ingestion origin.
- Expose structured records through a versioned API without breaking `/logs`.
- Add severity, service, environment, deployment/revision, trace ID, and
  optional bounded string attributes to the protobuf contract and event model.
- Add exact-match metadata filters and inclusive RFC3339 time filters to the
  event query API. Preserve source-only `/logs` output for compatibility.
- Validate producer metadata and count it toward the bounded event content budget.
- Completion: clients can submit and query the event context consistently;
  the legacy endpoint remains unchanged and the application builds cleanly.

### 2. Make the event pipeline durable and queryable — complete

- Add a pure-Go SQLite driver, versioned schema migration, WAL mode, and
  bounded connection management to preserve static container builds.
- Persist the canonical event fields and index time, source, origin, severity,
  service, environment, revision, deployment, and trace lookups.
- Enforce record-count and content-byte retention atomically on ingestion and
  on startup when configured limits are lowered.
- Add a stable database event ID and `before_id` cursor for bounded event pages.
- Propagate storage failures: gRPC returns `Unavailable`, HTTP queries return
  `500`, and a file-tail persistence failure stops the service visibly.
- Define delivery as at-least-once; retries can duplicate records because the
  current producer contract has no event idempotency key.
- Persist Compose data in a named volume. Support one SignalCasket writer per
  database file; concurrent writers from multiple processes are unsupported.
- Completion: verified database reopen preserves events, filters/pagination
  work, retention remains within configured content/count budgets, and tests
  plus normal and CGO-free builds pass.

### 3. Orchestrate debugging context

- Correlate events by trace/request ID, service, build revision, and time window.
- Add incident snapshots that include nearby errors, deployment metadata, and
  related source events, with stable links/IDs for sharing locally.
- Add derived counters and rates only when events carry trustworthy severity
  and timestamps; expose their sample window and denominator.
- Completion: a developer can move from a suspicious event to a reproducible,
  evidence-backed incident view.

### 4. Build a labeled code-risk dataset

- Ingest repository commits, changed-file statistics, test results, and known
  bug-fix links from Git history or an explicitly configured issue source.
- Define a prediction target before training, such as whether a changed file is
  linked to a confirmed bug fix within a documented time window.
- Keep repository identity, revisions, and labels traceable so data leakage
  and duplicate observations can be detected.
- Completion: training data has documented provenance, label quality, and
  enough time-ordered examples for a valid holdout evaluation.

### 5. Add an explainable statistical risk model

- Start with a calibrated, regularized baseline using observable features such
  as change size, recent churn, prior bug-fix frequency, test failures, and
  service error-rate changes. Compare it with a simple historical-rate baseline.
- Split evaluation by time/revision, report precision/recall and calibration,
  and show confidence/sample support and top contributing features.
- Suppress or mark scores as insufficient-data when labels or history are thin.
- Completion: scores are reproducible, evaluated on held-out history, and
  clearly presented as prioritization signals rather than diagnoses.

### 6. Package and operate the orchestrator

- Add a local UI/CLI for event search, incident context, and risk explanations.
- Add structured operational metrics, export/backup, configuration, and
  authentication before supporting non-local deployments.
- Validate Docker Compose with a working Docker engine and document resource,
  retention, and security settings.

## Data and safety boundaries

- Default to local storage and explicit repository paths; do not upload source
  code or logs to external services.
- Redact secrets and allow configurable retention before adding broad ingestion.
- Keep raw evidence and derived predictions distinguishable.
- Make every prediction traceable to its model version, feature window, and
  source observations.

## Stage 1 validation target

- Existing `/logs` JSON string behavior remains unchanged.
- File-tailed and gRPC events are visible with accurate origin, timestamp, and
  source metadata at `/api/v1/events`; gRPC events also preserve validated
  severity, service, environment, revision, deployment, trace, and attributes.
- Event filters support those metadata fields and inclusive RFC3339 time bounds;
  invalid filters and `limit` values return a client error.
- Record metadata and attributes count toward the bounded store content budget.
- `go build ./...` and focused API/store tests pass.

## Stage 2 validation target

- SQLite migration initializes a new database and safely reopens an existing
  database.
- Event metadata and timestamps survive a process/store close and reopen.
- Count and content-byte retention evict oldest events during writes and when
  startup limits are lowered.
- Metadata, time, and `before_id` filters return bounded pages; `/logs` still
  returns only strings.
- `go test ./...`, `go build ./...`, and the Dockerfile's CGO-free Go build pass.
