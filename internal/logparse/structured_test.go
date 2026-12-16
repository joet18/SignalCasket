package logparse

import (
	"testing"
	"time"
)

func TestFromFileLineExtractsKnownJSONContext(t *testing.T) {
	receivedAt := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	line := `{"time":"2026-12-16T10:01:02.123Z","level":"WARNING","service":"checkout","environment":"test","revision":"abc123","deployment_id":"deploy-1","trace_id":"trace-1","attributes":{"route":"/orders"},"msg":"failed"}`
	record := FromFileLine(line, receivedAt)
	if record.Line != line || record.Origin != "file" || record.SourceID != "file" {
		t.Fatalf("raw file record was not preserved: %#v", record)
	}
	if record.Severity != "warn" || record.Service != "checkout" || record.TraceID != "trace-1" || record.DeploymentID != "deploy-1" {
		t.Fatalf("structured fields were not extracted: %#v", record)
	}
	if record.Timestamp.Format(time.RFC3339Nano) != "2026-12-16T10:01:02.123Z" || record.Attributes["route"] != "/orders" {
		t.Fatalf("timestamp/attributes were not extracted: %#v", record)
	}
}

func TestFromFileLineDoesNotGuessFromPlainTextOrInvalidSeverity(t *testing.T) {
	receivedAt := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for _, line := range []string{"ERROR connection lost", `{"level":"critical","msg":"failed"}`} {
		record := FromFileLine(line, receivedAt)
		if record.Severity != "" || !record.Timestamp.Equal(receivedAt) {
			t.Errorf("FromFileLine(%q) guessed metadata: %#v", line, record)
		}
	}
}
