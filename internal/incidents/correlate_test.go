package incidents

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/joet18/signalcasket/internal/store"
)

func TestCorrelateGroupsTraceAcrossServicesAndRequiresError(t *testing.T) {
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	records := []store.Record{
		{ID: 1, Line: "request started", Timestamp: start, SourceID: "web", Origin: "grpc", Service: "checkout", TraceID: "trace-a", Severity: "info"},
		{ID: 2, Line: "payment failed", Timestamp: start.Add(time.Second), SourceID: "payments", Origin: "grpc", Service: "payments", TraceID: "trace-a", Severity: "error"},
		{ID: 3, Line: "healthy", Timestamp: start, SourceID: "worker", Origin: "grpc", Service: "worker", TraceID: "trace-b", Severity: "info"},
	}
	incidents := Correlate(records, MaxEventPreview)
	if len(incidents) != 1 {
		t.Fatalf("Correlate() returned %d incidents, want 1", len(incidents))
	}
	incident := incidents[0]
	if incident.Correlation != "trace_id" || incident.TraceID != "trace-a" || incident.EventCount != 2 || incident.ErrorCount != 1 {
		t.Fatalf("trace incident summary = %#v", incident.Summary)
	}
	if !reflect.DeepEqual(incident.Services, []string{"checkout", "payments"}) {
		t.Fatalf("services = %#v", incident.Services)
	}
	if incident.ID == "" || incident.URL != "/api/v1/incidents/"+incident.ID {
		t.Fatalf("incident link is not stable: %#v", incident.Summary)
	}
	if repeated := Correlate(records, MaxEventPreview); repeated[0].ID != incident.ID {
		t.Fatalf("incident ID changed between identical builds: %q != %q", repeated[0].ID, incident.ID)
	}
}

func TestCorrelateFallbackUsesFiveMinuteScopedBuckets(t *testing.T) {
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	base := store.Record{SourceID: "api", Origin: "file", Service: "checkout", Environment: "test", DeploymentID: "deploy-a"}
	makeRecord := func(id int64, line string, offset time.Duration, deployment, severity string) store.Record {
		record := base
		record.ID = id
		record.Line = line
		record.Timestamp = start.Add(offset)
		record.DeploymentID = deployment
		record.Severity = severity
		return record
	}
	records := []store.Record{
		makeRecord(1, "failure one", 0, "deploy-a", "error"),
		makeRecord(2, "nearby warning", 4*time.Minute, "deploy-a", "warn"),
		makeRecord(3, "boundary failure", 5*time.Minute, "deploy-a", "error"),
		makeRecord(4, "other deployment", time.Second, "deploy-b", "fatal"),
	}
	incidents := Correlate(records, 20)
	if len(incidents) != 3 {
		t.Fatalf("Correlate() returned %d incidents, want 3", len(incidents))
	}
	for _, incident := range incidents {
		if incident.Correlation != "service_deployment_5m" {
			t.Fatalf("correlation explanation = %q", incident.Correlation)
		}
	}
	for _, incident := range incidents {
		if incident.DeploymentIDs[0] == "deploy-a" && incident.FirstSeen.Equal(start) {
			if incident.EventCount != 2 || incident.EventsTruncated {
				t.Fatalf("same-window grouping = %#v", incident)
			}
			return
		}
	}
	t.Fatal("did not find the expected deploy-a incident")
}

func TestCorrelateCapsEventPreview(t *testing.T) {
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	records := make([]store.Record, 0, MaxEventPreview+5)
	for index := range MaxEventPreview + 5 {
		records = append(records, store.Record{
			ID: int64(index + 1), Line: fmt.Sprintf("event-%d", index),
			Timestamp: start.Add(time.Duration(index) * time.Second), SourceID: "source",
			TraceID: "shared-trace", Severity: "info",
		})
	}
	records[len(records)-1].Severity = "error"
	incidents := Correlate(records, MaxEventPreview+1)
	if len(incidents) != 1 || len(incidents[0].Events) != MaxEventPreview || !incidents[0].EventsTruncated {
		t.Fatalf("event preview cap not applied: %#v", incidents)
	}
	if incidents[0].EventCount != MaxEventPreview+5 {
		t.Fatalf("event_count = %d", incidents[0].EventCount)
	}
}

func TestCorrelateCapsEventPreviewContentBytes(t *testing.T) {
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	records := []store.Record{
		{ID: 1, Line: string(make([]byte, MaxPreviewContentBytes)), Timestamp: start, SourceID: "source", TraceID: "shared-trace", Severity: "error"},
		{ID: 2, Line: "context", Timestamp: start.Add(time.Second), SourceID: "source", TraceID: "shared-trace", Severity: "info"},
	}
	incidents := Correlate(records, MaxEventPreview)
	if len(incidents) != 1 || len(incidents[0].Events) != 1 || !incidents[0].EventsTruncated {
		t.Fatalf("event content cap not applied: %#v", incidents)
	}
	if incidents[0].EventCount != 2 {
		t.Fatalf("event_count = %d", incidents[0].EventCount)
	}
}

func TestValidateID(t *testing.T) {
	if err := ValidateID("inc_0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "inc_short", "inc_zz23456789abcdef0123456789abcdef"} {
		if ValidateID(value) == nil {
			t.Errorf("ValidateID(%q) unexpectedly succeeded", value)
		}
	}
}
