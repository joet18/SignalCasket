// Package store provides concurrency-safe in-memory log storage.
package store

import (
	"sync"
	"time"
)

// Record is a log line and the metadata supplied with it, when available.
type Record struct {
	Line      string
	Timestamp time.Time
	SourceID  string
}

// Store keeps log records in append order.
type Store struct {
	mu    sync.RWMutex
	lines []Record
}

// Append adds a line to the store.
func (s *Store) Append(line string) {
	s.AppendRecord(Record{Line: line})
}

// AppendRecord adds a log record to the store.
func (s *Store) AppendRecord(record Record) {
	s.mu.Lock()
	s.lines = append(s.lines, record)
	s.mu.Unlock()
}

// Recent returns a copy of the stored lines. A positive limit selects the
// newest lines; zero or a negative limit returns every line.
func (s *Store) Recent(limit int) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	start := 0
	if limit > 0 && limit < len(s.lines) {
		start = len(s.lines) - limit
	}
	lines := make([]string, len(s.lines)-start)
	for i, record := range s.lines[start:] {
		lines[i] = record.Line
	}
	return lines
}
