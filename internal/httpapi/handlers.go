// Package httpapi exposes the event store over HTTP.
package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/joet18/signalcasket/internal/incidents"
	"github.com/joet18/signalcasket/internal/store"
)

const (
	maxQueryLimit        = 10_000
	defaultIncidentLimit = 100
	maxIncidentLimit     = 500
)

// NewHandler builds the HTTP routes for querying logs and checking status.
func NewHandler(logs *store.Store) http.Handler {
	mux := http.NewServeMux()
	requestStats := &requestMetrics{started: time.Now()}
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		filter, limit, ok := parseEventQuery(w, r)
		if !ok {
			return
		}
		records, err := logs.QueryRecords(r.Context(), filter, limit)
		if err != nil {
			http.Error(w, "event query failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(records)
	})
	mux.HandleFunc("GET /api/v1/incidents", func(w http.ResponseWriter, r *http.Request) {
		filter, limit, ok := parseIncidentQuery(w, r)
		if !ok {
			return
		}
		records, err := logs.QueryRecords(r.Context(), store.RecordFilter{}, 0)
		if err != nil {
			http.Error(w, "incident query failed", http.StatusInternalServerError)
			return
		}
		correlated := incidents.Correlate(records, 0)
		summaries := make([]incidents.Summary, 0, min(len(correlated), limit))
		for _, incident := range correlated {
			if !matchesIncident(incident.Summary, filter) {
				continue
			}
			summaries = append(summaries, incident.Summary)
			if len(summaries) == limit {
				break
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(summaries)
	})
	mux.HandleFunc("GET /api/v1/incidents/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if incidents.ValidateID(id) != nil {
			http.NotFound(w, r)
			return
		}
		records, err := logs.QueryRecords(r.Context(), store.RecordFilter{}, 0)
		if err != nil {
			http.Error(w, "incident query failed", http.StatusInternalServerError)
			return
		}
		for _, incident := range incidents.Correlate(records, incidents.MaxEventPreview) {
			if incident.ID == id {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(incident)
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /logs", func(w http.ResponseWriter, r *http.Request) {
		limit, ok := parseLimit(w, r)
		if !ok {
			return
		}

		lines, err := logs.Recent(r.Context(), limit)
		if err != nil {
			http.Error(w, "log query failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(lines)
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Signalcasket is running"))
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		writeMetrics(w, logs, requestStats)
	})
	return requestStats.instrument(mux)
}

type requestMetrics struct {
	started  time.Time
	requests [7][3]atomic.Uint64
}

var metricRouteNames = [...]string{"events", "incidents", "incident_detail", "logs", "status", "metrics", "other"}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (m *requestMetrics) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		m.requests[metricRoute(r.URL.Path)][statusClass(status)].Add(1)
	})
}

func metricRoute(path string) int {
	switch {
	case path == "/api/v1/events":
		return 0
	case path == "/api/v1/incidents":
		return 1
	case strings.HasPrefix(path, "/api/v1/incidents/"):
		return 2
	case path == "/logs":
		return 3
	case path == "/status":
		return 4
	case path == "/metrics":
		return 5
	default:
		return 6
	}
}

func statusClass(status int) int {
	switch {
	case status >= 500:
		return 2
	case status >= 400:
		return 1
	default:
		return 0
	}
}

func writeMetrics(w http.ResponseWriter, logs *store.Store, metrics *requestMetrics) {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	_, _ = fmt.Fprintf(w, "# HELP signalcasket_uptime_seconds Process uptime in seconds.\n# TYPE signalcasket_uptime_seconds gauge\nsignalcasket_uptime_seconds %.3f\n", time.Since(metrics.started).Seconds())
	_, _ = fmt.Fprintf(w, "# HELP signalcasket_process_goroutines Current Go goroutine count.\n# TYPE signalcasket_process_goroutines gauge\nsignalcasket_process_goroutines %d\n", runtime.NumGoroutine())
	_, _ = fmt.Fprintf(w, "# HELP signalcasket_process_memory_bytes Current Go heap allocation and system memory.\n# TYPE signalcasket_process_memory_bytes gauge\nsignalcasket_process_memory_bytes{kind=\"heap_alloc\"} %d\nsignalcasket_process_memory_bytes{kind=\"system\"} %d\n", memory.HeapAlloc, memory.Sys)
	stats := logs.Stats()
	_, _ = fmt.Fprintf(w, "# HELP signalcasket_store_retained_records Records currently retained.\n# TYPE signalcasket_store_retained_records gauge\nsignalcasket_store_retained_records %d\n", stats.RetainedRecords)
	_, _ = fmt.Fprintf(w, "# HELP signalcasket_store_retained_bytes Event content bytes currently retained.\n# TYPE signalcasket_store_retained_bytes gauge\nsignalcasket_store_retained_bytes %d\n", stats.RetainedBytes)
	_, _ = fmt.Fprintf(w, "# HELP signalcasket_store_limit Configured event retention limits.\n# TYPE signalcasket_store_limit gauge\nsignalcasket_store_limit{kind=\"records\"} %d\nsignalcasket_store_limit{kind=\"content_bytes\"} %d\n", stats.MaxRecords, stats.MaxBytes)
	_, _ = fmt.Fprintln(w, "# HELP signalcasket_http_requests_total HTTP requests by fixed route and status class.\n# TYPE signalcasket_http_requests_total counter")
	for route, name := range metricRouteNames {
		for class, label := range [...]string{"2xx", "4xx", "5xx"} {
			_, _ = fmt.Fprintf(w, "signalcasket_http_requests_total{route=\"%s\",status_class=\"%s\"} %d\n", name, label, metrics.requests[route][class].Load())
		}
	}
}

func matchesIncident(incident incidents.Summary, filter store.RecordFilter) bool {
	if filter.SourceID != "" && !contains(incident.SourceIDs, filter.SourceID) {
		return false
	}
	if filter.Origin != "" && !contains(incident.Origins, filter.Origin) {
		return false
	}
	if filter.Service != "" && !contains(incident.Services, filter.Service) {
		return false
	}
	if filter.Environment != "" && !contains(incident.Environments, filter.Environment) {
		return false
	}
	if filter.Revision != "" && !contains(incident.Revisions, filter.Revision) {
		return false
	}
	if filter.DeploymentID != "" && !contains(incident.DeploymentIDs, filter.DeploymentID) {
		return false
	}
	if filter.TraceID != "" && incident.TraceID != filter.TraceID {
		return false
	}
	if filter.From != nil && incident.LastSeen.Before(*filter.From) {
		return false
	}
	if filter.To != nil && incident.FirstSeen.After(*filter.To) {
		return false
	}
	return true
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func parseIncidentQuery(w http.ResponseWriter, r *http.Request) (store.RecordFilter, int, bool) {
	query := r.URL.Query()
	filter := store.RecordFilter{
		SourceID:     query.Get("source_id"),
		Origin:       query.Get("origin"),
		Service:      query.Get("service"),
		Environment:  query.Get("environment"),
		Revision:     query.Get("revision"),
		DeploymentID: query.Get("deployment_id"),
		TraceID:      query.Get("trace_id"),
	}
	for name, value := range map[string]string{
		"source_id": filter.SourceID, "origin": filter.Origin, "service": filter.Service,
		"environment": filter.Environment, "revision": filter.Revision,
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
	limit := defaultIncidentLimit
	if rawLimit := query.Get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > maxIncidentLimit {
			http.Error(w, "limit must be an integer from 1 to 500", http.StatusBadRequest)
			return store.RecordFilter{}, 0, false
		}
		limit = parsed
	}
	return filter, limit, true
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
	if rawID := query.Get("before_id"); rawID != "" {
		beforeID, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || beforeID < 1 {
			http.Error(w, "before_id must be a positive integer", http.StatusBadRequest)
			return store.RecordFilter{}, 0, false
		}
		filter.BeforeID = beforeID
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
