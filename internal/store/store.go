// Package store provides concurrency-safe in-memory log storage.
package store

import (
	"sync"
	"time"
)

const (
	DefaultMaxRecords = 100_000
	DefaultMaxBytes   = 64 << 20
)

// Record is a log line and the metadata supplied with it, when available.
type Record struct {
	Line      string
	Timestamp time.Time
	SourceID  string
}

// Store keeps log records in append order.
type Store struct {
	mu         sync.RWMutex
	lines      []Record
	oldest     int
	count      int
	maxRecords int
	usedBytes  int64
	maxBytes   int64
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
func (s *Store) Append(line string) bool {
	return s.AppendRecord(Record{Line: line})
}

// AppendRecord adds a log record to the store.
func (s *Store) AppendRecord(record Record) bool {
	s.mu.Lock()
	if s.maxRecords < 1 {
		s.maxRecords = DefaultMaxRecords
		s.maxBytes = DefaultMaxBytes
		s.lines = make([]Record, s.maxRecords)
	}
	recordBytes := int64(len(record.Line) + len(record.SourceID))
	if recordBytes > s.maxBytes {
		s.mu.Unlock()
		return false
	}
	for s.count > 0 && (s.count >= s.maxRecords || s.usedBytes+recordBytes > s.maxBytes) {
		s.usedBytes -= int64(len(s.lines[s.oldest].Line) + len(s.lines[s.oldest].SourceID))
		s.lines[s.oldest] = Record{}
		s.oldest = (s.oldest + 1) % s.maxRecords
		s.count--
	}
	if s.count < s.maxRecords {
		index := (s.oldest + s.count) % s.maxRecords
		s.lines[index] = record
		s.count++
	}
	s.usedBytes += recordBytes
	s.mu.Unlock()
	return true
}

// Recent returns a copy of the stored lines. A positive limit selects the
// newest lines; zero or a negative limit returns every line.
func (s *Store) Recent(limit int) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	start := 0
	if limit > 0 && limit < s.count {
		start = s.count - limit
	}
	lines := make([]string, s.count-start)
	for i := range lines {
		index := (s.oldest + start + i) % s.maxRecords
		lines[i] = s.lines[index].Line
	}
	return lines
}
