// Package store provides bounded in-memory and durable SQLite event storage.
package store

import (
	"context"
	"database/sql"
	"sync"
	"time"
)

const (
	DefaultMaxRecords = 100_000
	DefaultMaxBytes   = 64 << 20
)

// Record is a log line and the metadata supplied with it, when available.
type Record struct {
	ID           int64             `json:"id"`
	Line         string            `json:"line"`
	Timestamp    time.Time         `json:"timestamp"`
	SourceID     string            `json:"source_id"`
	Origin       string            `json:"origin"`
	Severity     string            `json:"severity,omitempty"`
	Service      string            `json:"service,omitempty"`
	Environment  string            `json:"environment,omitempty"`
	Revision     string            `json:"revision,omitempty"`
	DeploymentID string            `json:"deployment_id,omitempty"`
	TraceID      string            `json:"trace_id,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

// RecordFilter selects records by exact metadata values and an inclusive time range.
type RecordFilter struct {
	SourceID     string
	Origin       string
	Severity     string
	Service      string
	Environment  string
	Revision     string
	DeploymentID string
	TraceID      string
	BeforeID     int64
	From         *time.Time
	To           *time.Time
}

// Stats is a point-in-time view of retained records and configured limits.
type Stats struct {
	RetainedRecords int   `json:"retained_records"`
	RetainedBytes   int64 `json:"retained_bytes"`
	MaxRecords      int   `json:"max_records"`
	MaxBytes        int64 `json:"max_bytes"`
}

// Store keeps event records in append order, using SQLite when opened with OpenSQLite.
type Store struct {
	mu         sync.RWMutex
	sqlWriteMu sync.Mutex
	lines      []Record
	oldest     int
	count      int
	nextID     int64
	maxRecords int
	usedBytes  int64
	maxBytes   int64
	db         *sql.DB
	sqlCount   int
	sqlBytes   int64
	closeOnce  sync.Once
	closeErr   error
}

// New creates a store that retains at most maxRecords newest records. Values
// below one select the default retention limit.
func New(maxRecords int, maxBytes int64) *Store {
	if maxRecords < 1 {
		maxRecords = DefaultMaxRecords
	}
	if maxBytes < 1 {
		maxBytes = DefaultMaxBytes
	}
	return &Store{lines: make([]Record, maxRecords), maxRecords: maxRecords, maxBytes: maxBytes}
}

// Append adds a line to the store.
func (s *Store) Append(ctx context.Context, line string) (bool, error) {
	return s.AppendRecord(ctx, Record{
		Line:      line,
		Timestamp: time.Now().UTC(),
		SourceID:  "file",
		Origin:    "file",
	})
}

// AppendRecord adds a log record to the store.
func (s *Store) AppendRecord(ctx context.Context, record Record) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if s.db != nil {
		return s.appendSQLite(ctx, record)
	}
	s.mu.Lock()
	if s.maxRecords < 1 {
		s.maxRecords = DefaultMaxRecords
		s.maxBytes = DefaultMaxBytes
		s.lines = make([]Record, s.maxRecords)
	}
	recordBytes := recordSize(record)
	if recordBytes > s.maxBytes {
		s.mu.Unlock()
		return false, nil
	}
	s.nextID++
	record.ID = s.nextID
	for s.count > 0 && (s.count >= s.maxRecords || s.usedBytes+recordBytes > s.maxBytes) {
		s.usedBytes -= recordSize(s.lines[s.oldest])
		s.lines[s.oldest] = Record{}
		s.oldest = (s.oldest + 1) % s.maxRecords
		s.count--
	}
	if s.count < s.maxRecords {
		index := (s.oldest + s.count) % s.maxRecords
		s.lines[index] = cloneRecord(record)
		s.count++
	}
	s.usedBytes += recordBytes
	s.mu.Unlock()
	return true, nil
}

// RecentRecords returns an ingestion-ordered copy of the newest stored records.
// A positive limit selects the newest records; zero returns all retained records.
func (s *Store) RecentRecords(ctx context.Context, limit int) ([]Record, error) {
	return s.QueryRecords(ctx, RecordFilter{}, limit)
}

// Stats returns retained store counters without loading event bodies.
func (s *Store) Stats() Stats {
	if s.db != nil {
		s.sqlWriteMu.Lock()
		defer s.sqlWriteMu.Unlock()
		return Stats{RetainedRecords: s.sqlCount, RetainedBytes: s.sqlBytes, MaxRecords: s.maxRecords, MaxBytes: s.maxBytes}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Stats{RetainedRecords: s.count, RetainedBytes: s.usedBytes, MaxRecords: s.maxRecords, MaxBytes: s.maxBytes}
}

// QueryRecords returns matching records in ingestion order. A positive
// limit selects the newest matches; zero returns all matching retained records.
func (s *Store) QueryRecords(ctx context.Context, filter RecordFilter, limit int) ([]Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.db != nil {
		return s.querySQLite(ctx, filter, limit)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	capacity := s.count
	if limit > 0 && limit < capacity {
		capacity = limit
	}
	records := make([]Record, 0, capacity)
	for offset := s.count - 1; offset >= 0; offset-- {
		index := (s.oldest + offset) % s.maxRecords
		record := s.lines[index]
		if !matches(record, filter) {
			continue
		}
		records = append(records, cloneRecord(record))
		if limit > 0 && len(records) >= limit {
			break
		}
	}
	for left, right := 0, len(records)-1; left < right; left, right = left+1, right-1 {
		records[left], records[right] = records[right], records[left]
	}
	return records, nil
}

func matches(record Record, filter RecordFilter) bool {
	if filter.SourceID != "" && record.SourceID != filter.SourceID {
		return false
	}
	if filter.Origin != "" && record.Origin != filter.Origin {
		return false
	}
	if filter.Severity != "" && record.Severity != filter.Severity {
		return false
	}
	if filter.Service != "" && record.Service != filter.Service {
		return false
	}
	if filter.Environment != "" && record.Environment != filter.Environment {
		return false
	}
	if filter.Revision != "" && record.Revision != filter.Revision {
		return false
	}
	if filter.DeploymentID != "" && record.DeploymentID != filter.DeploymentID {
		return false
	}
	if filter.TraceID != "" && record.TraceID != filter.TraceID {
		return false
	}
	if filter.BeforeID > 0 && record.ID >= filter.BeforeID {
		return false
	}
	if filter.From != nil && record.Timestamp.Before(*filter.From) {
		return false
	}
	if filter.To != nil && record.Timestamp.After(*filter.To) {
		return false
	}
	return true
}

func recordSize(record Record) int64 {
	size := int64(len(record.Line) + len(record.SourceID) + len(record.Origin) + len(record.Severity) + len(record.Service) + len(record.Environment) + len(record.Revision) + len(record.DeploymentID) + len(record.TraceID))
	for key, value := range record.Attributes {
		size += int64(len(key) + len(value))
	}
	return size
}

func cloneRecord(record Record) Record {
	if record.Attributes != nil {
		attributes := record.Attributes
		record.Attributes = make(map[string]string, len(attributes))
		for key, value := range attributes {
			record.Attributes[key] = value
		}
	}
	return record
}

// Recent returns a copy of the stored lines. A positive limit selects the
// newest lines; zero or a negative limit returns every line.
func (s *Store) Recent(ctx context.Context, limit int) ([]string, error) {
	records, err := s.RecentRecords(ctx, limit)
	if err != nil {
		return nil, err
	}
	lines := make([]string, len(records))
	for index, record := range records {
		lines[index] = record.Line
	}
	return lines, nil
}
