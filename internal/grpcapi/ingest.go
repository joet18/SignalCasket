// Package grpcapi implements the versioned gRPC service.
package grpcapi

import (
	"errors"
	"io"
	"log/slog"
	"sync/atomic"

	signalcasketv1 "github.com/joet18/signalcasket/gen/go/signalcasket/v1"
	"github.com/joet18/signalcasket/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	maxActiveIngestStreams = 32
	maxLinesPerStream      = 10_000
	maxBytesPerStream      = 8 << 20
	maxLineBytes           = 256 << 10
	maxAttributeCount      = 64
	maxAttributeKeyBytes   = 128
	maxAttributeValueBytes = 4096
)

var allowedSeverities = map[string]struct{}{
	"trace": {}, "debug": {}, "info": {}, "warn": {}, "error": {}, "fatal": {},
}

// IngestServer receives remote log records and appends them to the shared
// store. Each stream is processed synchronously, so there is no unbounded
// per-client queue between gRPC and storage.
type IngestServer struct {
	signalcasketv1.UnimplementedTrailingServiceServer
	logs   *store.Store
	active atomic.Int32
}

// NewIngestServer creates a gRPC ingestion service backed by logs.
func NewIngestServer(logs *store.Store) *IngestServer {
	return &IngestServer{logs: logs}
}

// IngestLogs appends valid records as they arrive and reports the count after
// the client closes its send side. Records accepted before a later stream error
// remain stored.
func (s *IngestServer) IngestLogs(stream grpc.ClientStreamingServer[signalcasketv1.LogLine, signalcasketv1.IngestLogsResponse]) error {
	if s.active.Add(1) > maxActiveIngestStreams {
		s.active.Add(-1)
		return status.Error(codes.ResourceExhausted, "too many active ingestion streams")
	}
	defer s.active.Add(-1)

	var count int64
	var receivedBytes int64
	for {
		entry, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return stream.SendAndClose(&signalcasketv1.IngestLogsResponse{
				Success:       true,
				LinesReceived: count,
			})
		}
		if err != nil {
			return err
		}
		if entry == nil {
			return status.Error(codes.InvalidArgument, "log record is required")
		}
		if entry.GetSourceId() == "" {
			return status.Error(codes.InvalidArgument, "source_id is required")
		}
		if len(entry.GetSourceId()) > 256 {
			return status.Error(codes.InvalidArgument, "source_id exceeds 256 bytes")
		}
		if entry.GetTimestamp() == nil {
			return status.Error(codes.InvalidArgument, "timestamp is required")
		}
		if err := entry.GetTimestamp().CheckValid(); err != nil {
			return status.Errorf(codes.InvalidArgument, "invalid timestamp: %v", err)
		}
		if entry.GetSeverity() != "" {
			if _, ok := allowedSeverities[entry.GetSeverity()]; !ok {
				return status.Error(codes.InvalidArgument, "severity must be trace, debug, info, warn, error, or fatal")
			}
		}
		for _, field := range []struct{ name, value string }{
			{"service", entry.GetService()},
			{"environment", entry.GetEnvironment()},
			{"revision", entry.GetRevision()},
			{"deployment_id", entry.GetDeploymentId()},
			{"trace_id", entry.GetTraceId()},
		} {
			if len(field.value) > 256 {
				return status.Errorf(codes.InvalidArgument, "%s exceeds 256 bytes", field.name)
			}
		}
		if len(entry.GetAttributes()) > maxAttributeCount {
			return status.Errorf(codes.InvalidArgument, "attributes exceed %d entries", maxAttributeCount)
		}
		for key, value := range entry.GetAttributes() {
			if key == "" || len(key) > maxAttributeKeyBytes {
				return status.Errorf(codes.InvalidArgument, "attribute keys must contain 1 to %d bytes", maxAttributeKeyBytes)
			}
			if len(value) > maxAttributeValueBytes {
				return status.Errorf(codes.InvalidArgument, "attribute %q exceeds %d bytes", key, maxAttributeValueBytes)
			}
		}
		if len(entry.GetLine()) > maxLineBytes {
			return status.Errorf(codes.ResourceExhausted, "line exceeds %d bytes", maxLineBytes)
		}
		if count >= maxLinesPerStream {
			return status.Errorf(codes.ResourceExhausted, "stream exceeds %d records", maxLinesPerStream)
		}
		receivedBytes += int64(proto.Size(entry))
		if receivedBytes > maxBytesPerStream {
			return status.Errorf(codes.ResourceExhausted, "stream exceeds %d bytes", maxBytesPerStream)
		}

		accepted, err := s.logs.AppendRecord(stream.Context(), store.Record{
			Line:         entry.GetLine(),
			Timestamp:    entry.GetTimestamp().AsTime(),
			SourceID:     entry.GetSourceId(),
			Origin:       "grpc",
			Severity:     entry.GetSeverity(),
			Service:      entry.GetService(),
			Environment:  entry.GetEnvironment(),
			Revision:     entry.GetRevision(),
			DeploymentID: entry.GetDeploymentId(),
			TraceID:      entry.GetTraceId(),
			Attributes:   entry.GetAttributes(),
		})
		if err != nil {
			slog.Error("cannot persist ingested log record", "source_id", entry.GetSourceId(), "error", err)
			return status.Error(codes.Unavailable, "event storage is temporarily unavailable")
		}
		if !accepted {
			return status.Error(codes.ResourceExhausted, "record exceeds the configured store byte limit")
		}
		count++
	}
}
