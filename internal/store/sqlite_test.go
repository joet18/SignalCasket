package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSQLitePersistsMetadataAndSupportsFilteredQueries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "events.db")
	storage, err := OpenSQLite(ctx, path, 20, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	firstTime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	secondTime := firstTime.Add(time.Minute)
	first := Record{
		Line: "request started", Timestamp: firstTime, SourceID: "api-1", Origin: "grpc",
		Severity: "info", Service: "checkout", Environment: "test", Revision: "abc123",
		DeploymentID: "deploy-1", TraceID: "trace-1", Attributes: map[string]string{"route": "/orders"},
	}
	second := first
	second.Line = "request failed"
	second.Timestamp = secondTime
	second.Severity = "error"
	second.Attributes = map[string]string{"route": "/orders", "status": "500"}
	for _, record := range []Record{first, second} {
		accepted, err := storage.AppendRecord(ctx, record)
		if err != nil || !accepted {
			t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
		}
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}

	storage, err = OpenSQLite(ctx, path, 20, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	from := firstTime
	to := secondTime
	records, err := storage.QueryRecords(ctx, RecordFilter{
		Service: "checkout", Severity: "error", TraceID: "trace-1", From: &from, To: &to,
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("QueryRecords() returned %d records, want 1", len(records))
	}
	if records[0].ID != 2 || records[0].Line != second.Line || !records[0].Timestamp.Equal(secondTime) || records[0].Origin != "grpc" {
		t.Fatalf("persisted event metadata mismatch: %#v", records[0])
	}
	if !reflect.DeepEqual(records[0].Attributes, second.Attributes) {
		t.Fatalf("persisted attributes = %#v, want %#v", records[0].Attributes, second.Attributes)
	}
	previousPage, err := storage.QueryRecords(ctx, RecordFilter{Service: "checkout", BeforeID: records[0].ID}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(previousPage) != 1 || previousPage[0].ID != 1 || previousPage[0].Line != first.Line {
		t.Fatalf("cursor query = %#v, want the first event", previousPage)
	}
	lines, err := storage.Recent(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"request started", "request failed"}) {
		t.Fatalf("Recent() = %#v", lines)
	}
}

func TestSQLiteRetentionEvictsOldestByRecordAndByteLimits(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "events.db")
	storage, err := OpenSQLite(ctx, path, 10, 43)
	if err != nil {
		t.Fatal(err)
	}
	baseTime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	makeRecord := func(line string, offset int) Record {
		return Record{
			Line: line, Timestamp: baseTime.Add(time.Duration(offset) * time.Second),
			SourceID: "s", Origin: "grpc", Service: "svc",
			Attributes: map[string]string{"key": "value"},
		}
	}
	for index, line := range []string{"first", "second", "third"} {
		accepted, err := storage.AppendRecord(ctx, makeRecord(line, index))
		if err != nil || !accepted {
			t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
		}
	}
	records, err := storage.RecentRecords(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Line != "second" || records[1].Line != "third" {
		t.Fatalf("byte retention records = %#v, want second and third", records)
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}

	storage, err = OpenSQLite(ctx, path, 1, 43)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	records, err = storage.RecentRecords(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Line != "third" {
		t.Fatalf("startup count retention records = %#v, want only third", records)
	}
}

func TestSQLiteRejectsRecordLargerThanByteBudget(t *testing.T) {
	storage, err := OpenSQLite(context.Background(), filepath.Join(t.TempDir(), "events.db"), 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	accepted, err := storage.AppendRecord(context.Background(), Record{
		Line: "line", Timestamp: time.Now().UTC(), SourceID: "source", Origin: "grpc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if accepted {
		t.Fatal("AppendRecord() accepted a record larger than the byte budget")
	}
	records, err := storage.RecentRecords(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("oversized append retained %d records", len(records))
	}
}

func TestSQLiteCountRetentionEvictsOldestDuringWrites(t *testing.T) {
	ctx := context.Background()
	storage, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "events.db"), 2, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	for index, line := range []string{"first", "second", "third"} {
		accepted, err := storage.AppendRecord(ctx, Record{
			Line: line, Timestamp: time.Date(2026, 12, 1, 0, 0, index, 0, time.UTC), SourceID: "test", Origin: "file",
		})
		if err != nil || !accepted {
			t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
		}
	}
	records, err := storage.RecentRecords(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Line != "second" || records[1].Line != "third" {
		t.Fatalf("count retention records = %#v, want second and third", records)
	}
}

func TestSQLiteStoresFullRangeGoTimestamps(t *testing.T) {
	ctx := context.Background()
	storage, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "events.db"), 10, 1024)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	farFuture := time.Date(9999, 12, 31, 23, 59, 59, 987654321, time.UTC)
	accepted, err := storage.AppendRecord(ctx, Record{
		Line: "future timestamp", Timestamp: farFuture, SourceID: "test", Origin: "grpc",
	})
	if err != nil || !accepted {
		t.Fatalf("AppendRecord() = (%t, %v), want (true, nil)", accepted, err)
	}
	from := farFuture.Add(-time.Second)
	to := farFuture
	records, err := storage.QueryRecords(ctx, RecordFilter{From: &from, To: &to}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !records[0].Timestamp.Equal(farFuture) {
		t.Fatalf("full-range timestamp query = %#v", records)
	}
}
