package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joet18/signalcasket/internal/store"
)

func TestEventsEndpointFiltersStructuredRecordsAndKeepsLogsCompatible(t *testing.T) {
	logs := store.New(10, 1<<20)
	when := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	for _, record := range []store.Record{
		{Line: "started", Timestamp: when, SourceID: "worker-1", Origin: "grpc", Severity: "info", Service: "checkout"},
		{Line: "failed", Timestamp: when.Add(time.Second), SourceID: "worker-1", Origin: "grpc", Severity: "error", Service: "checkout", TraceID: "trace-1", Attributes: map[string]string{"status": "500"}},
	} {
		accepted, err := logs.AppendRecord(context.Background(), record)
		if err != nil || !accepted {
			t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
		}
	}
	handler := NewHandler(logs)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/events?service=checkout&severity=error&trace_id=trace-1", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("events endpoint status = %d, body=%s", response.Code, response.Body.String())
	}
	var events []store.Record
	if err := json.Unmarshal(response.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Line != "failed" || events[0].Attributes["status"] != "500" {
		t.Fatalf("events response = %#v", events)
	}

	request = httptest.NewRequest(http.MethodGet, "/logs?limit=1", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "[\"failed\"]\n" {
		t.Fatalf("legacy logs response = status %d, body %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/events?service=checkout&limit=1", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if err := json.Unmarshal(response.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Line != "failed" {
		t.Fatalf("first event page = %#v", events)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/events?service=checkout&before_id="+strconv.FormatInt(events[0].ID, 10), nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if err := json.Unmarshal(response.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Line != "started" {
		t.Fatalf("second event page = %#v", events)
	}
}

func TestEventsEndpointRejectsInvalidTimeRange(t *testing.T) {
	handler := NewHandler(store.New(10, 1024))
	request := httptest.NewRequest(http.MethodGet, "/api/v1/events?from=not-a-time", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestHandlerServesSQLiteRecordsAfterReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "events.db")
	logs, err := store.OpenSQLite(ctx, path, 10, 1024)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := logs.AppendRecord(ctx, store.Record{
		Line: "persisted", Timestamp: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
		SourceID: "service-a", Origin: "grpc", Service: "catalog", Severity: "info",
	})
	if err != nil || !accepted {
		t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
	}
	if err := logs.Close(); err != nil {
		t.Fatal(err)
	}

	logs, err = store.OpenSQLite(ctx, path, 10, 1024)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	request := httptest.NewRequest(http.MethodGet, "/api/v1/events?service=catalog", nil)
	response := httptest.NewRecorder()
	NewHandler(logs).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("events status = %d, body=%s", response.Code, response.Body.String())
	}
	var events []store.Record
	if err := json.Unmarshal(response.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ID != 1 || events[0].Line != "persisted" {
		t.Fatalf("persisted events response = %#v", events)
	}
}

func TestIncidentEndpointsListAndReturnExplainableSnapshot(t *testing.T) {
	logs := store.New(10, 1<<20)
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for _, record := range []store.Record{
		{Line: "request began", Timestamp: start, SourceID: "api", Origin: "grpc", Service: "checkout", TraceID: "trace-1", Severity: "info"},
		{Line: "request failed", Timestamp: start.Add(time.Second), SourceID: "api", Origin: "grpc", Service: "checkout", TraceID: "trace-1", Severity: "error"},
		{Line: "routine status", Timestamp: start, SourceID: "worker", Origin: "grpc", Service: "worker", Severity: "info"},
	} {
		accepted, err := logs.AppendRecord(context.Background(), record)
		if err != nil || !accepted {
			t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
		}
	}
	handler := NewHandler(logs)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/incidents?service=checkout", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("incident list status = %d, body=%s", response.Code, response.Body.String())
	}
	var summaries []struct {
		ID          string `json:"id"`
		URL         string `json:"url"`
		Correlation string `json:"correlation"`
		EventCount  int    `json:"event_count"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &summaries); err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].Correlation != "trace_id" || summaries[0].EventCount != 2 {
		t.Fatalf("incident summaries = %#v", summaries)
	}
	if summaries[0].URL != "/api/v1/incidents/"+summaries[0].ID {
		t.Fatalf("incident URL = %q, id = %q", summaries[0].URL, summaries[0].ID)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, summaries[0].URL, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("incident detail status = %d, body=%s", response.Code, response.Body.String())
	}
	var snapshot struct {
		TraceID         string         `json:"trace_id"`
		ErrorCount      int            `json:"error_count"`
		Events          []store.Record `json:"events"`
		EventsTruncated bool           `json:"events_truncated"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.TraceID != "trace-1" || snapshot.ErrorCount != 1 || len(snapshot.Events) != 2 || snapshot.EventsTruncated {
		t.Fatalf("incident snapshot = %#v", snapshot)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/incidents/inc_unknown", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("unknown incident status = %d, want 404", response.Code)
	}
}

func TestIncidentEndpointRejectsUnboundedPageSize(t *testing.T) {
	handler := NewHandler(store.New(10, 1024))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/incidents?limit=501", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestMetricsEndpointReportsRuntimeAndStoreCounters(t *testing.T) {
	logs := store.New(10, 1024)
	accepted, err := logs.AppendRecord(context.Background(), store.Record{
		Line: "failed request", Timestamp: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
		SourceID: "api", Origin: "file", Severity: "error",
	})
	if err != nil || !accepted {
		t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
	}
	handler := NewHandler(logs)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("events status = %d", response.Code)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("metrics status/content type = %d/%q", response.Code, response.Header().Get("Content-Type"))
	}
	for _, expected := range []string{
		"signalcasket_store_retained_records 1",
		"signalcasket_store_retained_bytes ",
		`signalcasket_http_requests_total{route="events",status_class="2xx"} 1`,
	} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("metrics body is missing %q", expected)
		}
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(response.Body.String(), `signalcasket_http_requests_total{route="metrics",status_class="2xx"} 1`) {
		t.Fatalf("metrics request counter missing: %s", response.Body.String())
	}
}
