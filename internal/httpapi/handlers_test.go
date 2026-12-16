package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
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
