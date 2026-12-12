// Package store provides concurrency-safe in-memory log storage.
package store

import "sync"

// Store keeps log lines in append order.
type Store struct {
	mu    sync.RWMutex
	lines []string
}

// Append adds a line to the store.
func (s *Store) Append(line string) {
	s.mu.Lock()
	s.lines = append(s.lines, line)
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
	return append([]string(nil), s.lines[start:]...)
}
