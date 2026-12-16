// Package httpapi exposes the in-memory log store over HTTP.
package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/joet18/signalcasket/internal/store"
)

const maxQueryLimit = 10_000

// NewHandler builds the HTTP routes for querying logs and checking status.
func NewHandler(logs *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		filter, limit, ok := parseEventQuery(w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(logs.QueryRecords(filter, limit))
	})
	mux.HandleFunc("GET /logs", func(w http.ResponseWriter, r *http.Request) {
		limit, ok := parseLimit(w, r)
		if !ok {
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(logs.Recent(limit))
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Signalcasket is running"))
	})
	return mux
}

func parseEventQuery(w http.ResponseWriter, r *http.Request) (store.RecordFilter, int, bool) {
	limit, ok := parseLimit(w, r)
	if !ok {
		return store.RecordFilter{}, 0, false
	}
	query := r.URL.Query()
	filter := store.RecordFilter{
		SourceID:     query.Get("source_id"),
		Origin:       query.Get("origin"),
		Severity:     query.Get("severity"),
		Service:      query.Get("service"),
		Environment:  query.Get("environment"),
		Revision:     query.Get("revision"),
		DeploymentID: query.Get("deployment_id"),
		TraceID:      query.Get("trace_id"),
	}
	for name, value := range map[string]string{
		"source_id": filter.SourceID, "origin": filter.Origin, "severity": filter.Severity,
		"service": filter.Service, "environment": filter.Environment, "revision": filter.Revision,
		"deployment_id": filter.DeploymentID, "trace_id": filter.TraceID,
	} {
		if len(value) > 256 {
			http.Error(w, name+" filter exceeds 256 bytes", http.StatusBadRequest)
			return store.RecordFilter{}, 0, false
		}
	}
	for name, destination := range map[string]**time.Time{"from": &filter.From, "to": &filter.To} {
		raw := query.Get(name)
		if raw == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			http.Error(w, name+" must be an RFC3339 timestamp", http.StatusBadRequest)
			return store.RecordFilter{}, 0, false
		}
		*destination = &parsed
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		http.Error(w, "from must be earlier than or equal to to", http.StatusBadRequest)
		return store.RecordFilter{}, 0, false
	}
	return filter, limit, true
}

func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 0 || limit > maxQueryLimit {
			http.Error(w, "limit must be an integer from 0 to 10000", http.StatusBadRequest)
			return 0, false
		}
		return limit, true
	}
	return 0, true
}
