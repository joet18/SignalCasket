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

### 3. Orchestrate debugging context — complete

- Extract only known severity/context fields from structured JSON file lines;
  preserve the raw line and do not guess severity from free text.
- Create incidents only when a retained event has `error` or `fatal` severity.
- Group by trace ID across services when available. Otherwise use fixed
  five-minute UTC buckets scoped by service/deployment, service/revision,
  service, or source ID, in that order.
- Expose recent incident summaries and stable local detail URLs. Include the
  correlation rule, time span, affected context, event/severity counts, and a
  bounded sample of related events.
- Filter after correlation so query filters do not discard related trace
  context. Bound incident list sizes and event samples.
- Completion: developers can move from retained error events to a reproducible
  incident snapshot with visible correlation reasoning and count evidence.

### 4. Build a labeled code-risk dataset

- Use `cmd/evidence` with an explicit local repository path to collect commit
  ancestry, dates, and changed-file line counts without reading source bodies.
- Import multiple `go test -json` summaries through a manifest, each with its
  revision, exact command, run times, and raw-artifact SHA-256.
- Accept only explicit bug-fix links with an issue reference, confirmer, and
  recorded confirmation method. Commit-message keywords do not create labels.
- Define a prediction target before training, such as whether a changed file is
  linked to a confirmed bug fix touching the same path within a 90-day
  follow-up window. Unobserved follow-up stays `unknown`; negative labels
  require an explicit complete-coverage-through date.
- Export a versioned local JSON dataset with source revisions, label provenance,
  and readiness counts; keep repository identity stable within the local path.
- Completion still requires real confirmed issue links, complete follow-up
  coverage for negative labels, and enough time-ordered labeled revisions for
  a valid holdout evaluation. The importer reports `insufficient_data` until
  Stage 5 defines the evaluation thresholds.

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

## Stage 3 validation target

- Structured JSON file logs preserve their raw message while supplying known
  severity, service, environment, revision, deployment, trace, and attributes.
- Plain text and malformed JSON do not receive guessed severity or context.
- Trace incidents correlate across services; fallback correlation respects
  five-minute boundaries and service/deployment/revision/source scopes.
- Informational-only groups are not incidents; error/fatal groups report
  counts and severity summaries.
- Stable detail URLs resolve while their evidence remains within retention;
  event samples are capped and truncation is explicit.
- `go test ./...` and normal plus CGO-free builds pass.

## Stage 4 validation target

- The importer reads commit ancestry and per-file statistics from an explicit
  local Git path, omitting source file contents and commit messages.
- Test summaries preserve the tested revision, run command/timestamps, package
  outcomes, failed test names, and SHA-256 of the original `go test -json` file.
- A positive label links a changed file to a later explicitly confirmed fix
  within the selected follow-up horizon; unknown labels stay unknown unless a
  complete coverage date supports a negative label.
- Invalid revisions, unconfirmed labels, missing test provenance, malformed
  test JSON, and invalid horizons are rejected. The emitted dataset makes its
  evidence origin and training-readiness limitation explicit.
- `go test ./...`, `go build ./...`, and the CGO-free production build pass.
