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
- Provide native Go helpers to generate a commit-review template and capture
  `go test -json` at an exact revision in a disposable worktree. The template
  remains explicitly unreviewed until a person verifies issue and fix evidence.
- Define a prediction target before training, such as whether a changed file is
  linked to a confirmed bug fix touching the same path within a 90-day
  follow-up window. Unobserved follow-up stays `unknown`; negative labels
  require an explicit complete-coverage-through date.
- Export a versioned local JSON dataset with source revisions, label provenance,
  and readiness counts; keep repository identity stable within the local path.
- Optionally establish conservative negatives from a complete Git history when
  the exact path has no later changes during the full follow-up window. Include
  merge changes and preserve the observation date in the dataset.
- Completion still requires real confirmed issue links, complete follow-up
  coverage for negative labels, and enough time-ordered labeled revisions for
  a valid holdout evaluation. The importer reports `insufficient_data` until
  the basic evaluation thresholds are met.

### 5. Add an explainable statistical risk model

- `cmd/riskmodel` consumes the local Stage 4 evidence dataset and emits a
  versioned evaluation report. The first regularized logistic baseline uses
  current file change size, prior 90-day path churn, prior 365-day confirmed
  fixes, and prior 90-day failed tests. Features are bounded to evidence before
  the change timestamp; runtime incident signals remain unavailable until
  incidents can be linked to source files.
- Split complete revisions chronologically into training, calibration, and
  holdout periods. Fit Platt calibration on the middle period, then compare
  holdout precision/recall, Brier score, and calibration bins against a
  historical-rate baseline. Report sample support, coefficients, and each
  holdout prediction's feature contributions.
- Require at least 60 labeled file samples, 12 samples of each class, 20
  labeled revisions, at least 20 training samples, 10 calibration samples, 10
  holdout samples, and both classes in every required split. Keep equal-time
  revision groups together.
- Emit candidate risk scores only if logistic holdout Brier score beats the
  historical-rate baseline. Otherwise return `not_better_than_baseline` and
  suppress candidate scores. Thin data returns `insufficient_data` with no
  predictions.
- Completion: enough real confirmed labels pass the stated thresholds, the
  time-ordered evaluation report is reproducible, and any emitted scores are
  explained prioritization signals rather than diagnoses.

### 6. Package and operate the orchestrator

- Add `cmd/signalctl` for local event searches, incident lists/details, and
  evidence-based risk report explanations.
- Add bounded Prometheus text metrics for process health, retained storage, and
  HTTP request counts; configure runtime defaults through flags or environment
  variables.
- Add paginated JSONL event backup and a restore command that creates a new
  SQLite database without overwriting an existing target.
- Keep service defaults and Compose host ports on loopback. Authentication,
  TLS, and secret redaction are required before non-local exposure.
- Verify Go tests, normal builds, and CGO-free builds. Run `docker compose
  config` and a live container smoke test when the Docker engine is available.
- Completion: local operators can inspect events/incidents, interpret an
  evaluator report, export/restore retained events, and inspect operational
  metrics; deployment boundaries and any unverified container checks are
  documented.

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
- The Go capture helper binds each test artifact to a resolved commit hash and
  records RFC3339 run bounds, stdout/stderr artifacts, and artifact hashes.
- Invalid revisions, unconfirmed labels, missing test provenance, malformed
  test JSON, and invalid horizons are rejected. The emitted dataset makes its
  evidence origin and training-readiness limitation explicit.
- `go test ./...`, `go build ./...`, and the CGO-free production build pass.

## Stage 5 validation target

- Unlabeled and below-threshold datasets return `insufficient_data`, with no
  metrics that imply a trained model and no candidate scores.
- Training, calibration, and holdout revisions are chronological, and equal
  timestamp groups do not cross split boundaries.
- Feature tests show that future fix/test evidence and tests from the same
  change do not enter pre-change features.
- A calibrated regularized logistic baseline reports support, precision,
  recall, Brier score, calibration bins, and comparison to historical rate.
- Holdout explanations identify source revision/path and feature contributions;
  candidate scores are suppressed if holdout Brier does not beat the baseline.
- `go test ./...`, `go build ./...`, and the CGO-free production build pass.
