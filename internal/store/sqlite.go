package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const currentSchemaVersion = 1

// OpenSQLite opens or creates a durable event store, applies schema migrations,
// and restores retention counters from the database.
func OpenSQLite(ctx context.Context, path string, maxRecords int, maxBytes int64) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("database path is required")
	}
	if path == ":memory:" {
		return nil, errors.New("a file-backed SQLite path is required")
	}
	if maxRecords < 1 {
		maxRecords = DefaultMaxRecords
	}
	if maxBytes < 1 {
		maxBytes = DefaultMaxBytes
	}

	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	file, err := os.OpenFile(absolutePath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("close database file: %w", err)
	}

	options := url.Values{}
	options.Set("_busy_timeout", "5000")
	options.Set("_journal_mode", "WAL")
	options.Set("_synchronous", "NORMAL")
	options.Set("_foreign_keys", "on")
	options.Set("_time_integer_format", "unix_nano")
	dsn := (&url.URL{Scheme: "file", Path: absolutePath, RawQuery: options.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to SQLite database: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}

	store := &Store{db: db, maxRecords: maxRecords, maxBytes: maxBytes}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(content_bytes), 0) FROM events`).Scan(&store.sqlCount, &store.sqlBytes); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("restore retention counters: %w", err)
	}
	if err := store.enforceSQLiteRetention(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin SQLite migration: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at_ns INTEGER NOT NULL
		)`); err != nil {
		return fmt.Errorf("create migration table: %w", err)
	}
	var version int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > currentSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, currentSchemaVersion)
	}
	if version < 1 {
		statements := []string{
			`CREATE TABLE events (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				timestamp_sec INTEGER NOT NULL,
				timestamp_nano INTEGER NOT NULL CHECK (timestamp_nano >= 0 AND timestamp_nano < 1000000000),
				line TEXT NOT NULL,
				source_id TEXT NOT NULL,
				origin TEXT NOT NULL,
				severity TEXT NOT NULL DEFAULT '',
				service TEXT NOT NULL DEFAULT '',
				environment TEXT NOT NULL DEFAULT '',
				revision TEXT NOT NULL DEFAULT '',
				deployment_id TEXT NOT NULL DEFAULT '',
				trace_id TEXT NOT NULL DEFAULT '',
				attributes_json TEXT NOT NULL DEFAULT '{}',
				content_bytes INTEGER NOT NULL CHECK (content_bytes >= 0)
			)`,
			`CREATE INDEX idx_events_timestamp_id ON events(timestamp_sec, timestamp_nano, id)`,
			`CREATE INDEX idx_events_source_id ON events(source_id, id)`,
			`CREATE INDEX idx_events_origin ON events(origin, id)`,
			`CREATE INDEX idx_events_severity ON events(severity, id)`,
			`CREATE INDEX idx_events_service ON events(service, id)`,
			`CREATE INDEX idx_events_environment ON events(environment, id)`,
			`CREATE INDEX idx_events_revision ON events(revision, id)`,
			`CREATE INDEX idx_events_deployment_id ON events(deployment_id, id)`,
			`CREATE INDEX idx_events_trace_id ON events(trace_id, id)`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("apply schema migration 1: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at_ns) VALUES(1, ?)`, time.Now().UTC().UnixNano()); err != nil {
			return fmt.Errorf("record schema migration: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit SQLite migration: %w", err)
	}
	return nil
}

func (s *Store) appendSQLite(ctx context.Context, record Record) (bool, error) {
	contentBytes := recordSize(record)
	if contentBytes > s.maxBytes {
		return false, nil
	}
	attributes, err := json.Marshal(record.Attributes)
	if err != nil {
		return false, fmt.Errorf("encode event attributes: %w", err)
	}
	if record.Attributes == nil {
		attributes = []byte("{}")
	}

	s.sqlWriteMu.Lock()
	defer s.sqlWriteMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin event transaction: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO events (
		timestamp_sec, timestamp_nano, line, source_id, origin, severity, service, environment,
		revision, deployment_id, trace_id, attributes_json, content_bytes
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.Timestamp.UTC().Unix(), record.Timestamp.UTC().Nanosecond(), record.Line, record.SourceID, record.Origin,
		record.Severity, record.Service, record.Environment, record.Revision,
		record.DeploymentID, record.TraceID, string(attributes), contentBytes)
	if err != nil {
		return false, fmt.Errorf("insert event: %w", err)
	}
	if _, err := result.LastInsertId(); err != nil {
		return false, fmt.Errorf("read inserted event ID: %w", err)
	}

	count := s.sqlCount + 1
	usedBytes := s.sqlBytes + contentBytes
	for count > s.maxRecords || usedBytes > s.maxBytes {
		var oldestID int64
		var oldestBytes int64
		if err := tx.QueryRowContext(ctx, `SELECT id, content_bytes FROM events ORDER BY id LIMIT 1`).Scan(&oldestID, &oldestBytes); err != nil {
			return false, fmt.Errorf("find oldest event for retention: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE id = ?`, oldestID); err != nil {
			return false, fmt.Errorf("evict oldest event: %w", err)
		}
		count--
		usedBytes -= oldestBytes
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit event: %w", err)
	}
	s.sqlCount = count
	s.sqlBytes = usedBytes
	return true, nil
}

func (s *Store) enforceSQLiteRetention(ctx context.Context) error {
	s.sqlWriteMu.Lock()
	defer s.sqlWriteMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin startup retention: %w", err)
	}
	defer tx.Rollback()
	count, usedBytes := s.sqlCount, s.sqlBytes
	for count > s.maxRecords || usedBytes > s.maxBytes {
		var id int64
		var contentBytes int64
		if err := tx.QueryRowContext(ctx, `SELECT id, content_bytes FROM events ORDER BY id LIMIT 1`).Scan(&id, &contentBytes); err != nil {
			return fmt.Errorf("find oldest event during startup retention: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE id = ?`, id); err != nil {
			return fmt.Errorf("evict event during startup retention: %w", err)
		}
		count--
		usedBytes -= contentBytes
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit startup retention: %w", err)
	}
	s.sqlCount, s.sqlBytes = count, usedBytes
	return nil
}

// Close closes the persistent database. It is safe to call more than once.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	s.closeOnce.Do(func() { s.closeErr = s.db.Close() })
	return s.closeErr
}

func (s *Store) querySQLite(ctx context.Context, filter RecordFilter, limit int) ([]Record, error) {
	query := `SELECT id, timestamp_sec, timestamp_nano, line, source_id, origin, severity, service,
		environment, revision, deployment_id, trace_id, attributes_json
		FROM events WHERE 1=1`
	args := make([]any, 0, 10)
	conditions := []struct {
		column string
		value  string
	}{
		{"source_id", filter.SourceID}, {"origin", filter.Origin},
		{"severity", filter.Severity}, {"service", filter.Service},
		{"environment", filter.Environment}, {"revision", filter.Revision},
		{"deployment_id", filter.DeploymentID}, {"trace_id", filter.TraceID},
	}
	for _, condition := range conditions {
		if condition.value != "" {
			query += " AND " + condition.column + " = ?"
			args = append(args, condition.value)
		}
	}
	if filter.From != nil {
		query += " AND (timestamp_sec > ? OR (timestamp_sec = ? AND timestamp_nano >= ?))"
		args = append(args, filter.From.UTC().Unix(), filter.From.UTC().Unix(), filter.From.UTC().Nanosecond())
	}
	if filter.To != nil {
		query += " AND (timestamp_sec < ? OR (timestamp_sec = ? AND timestamp_nano <= ?))"
		args = append(args, filter.To.UTC().Unix(), filter.To.UTC().Unix(), filter.To.UTC().Nanosecond())
	}
	if filter.BeforeID > 0 {
		query += " AND id < ?"
		args = append(args, filter.BeforeID)
	}
	query += " ORDER BY id DESC"
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close()
	records := make([]Record, 0)
	for rows.Next() {
		var id int64
		var timestampSec int64
		var timestampNano int64
		var record Record
		var attributes string
		if err := rows.Scan(
			&id, &timestampSec, &timestampNano, &record.Line, &record.SourceID, &record.Origin,
			&record.Severity, &record.Service, &record.Environment, &record.Revision,
			&record.DeploymentID, &record.TraceID, &attributes,
		); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		record.ID = id
		record.Timestamp = time.Unix(timestampSec, timestampNano).UTC()
		if err := json.Unmarshal([]byte(attributes), &record.Attributes); err != nil {
			return nil, fmt.Errorf("decode event attributes: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read events: %w", err)
	}
	for left, right := 0, len(records)-1; left < right; left, right = left+1, right-1 {
		records[left], records[right] = records[right], records[left]
	}
	return records, nil
}
