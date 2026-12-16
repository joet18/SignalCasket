// Package logparse extracts known context fields from structured JSON log lines.
package logparse

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/joet18/signalcasket/internal/store"
)

const (
	maxContextBytes        = 256
	maxAttributeCount      = 64
	maxAttributeKeyBytes   = 128
	maxAttributeValueBytes = 4096
)

var validSeverity = map[string]struct{}{
	"trace": {}, "debug": {}, "info": {}, "warn": {}, "error": {}, "fatal": {},
}

type jsonLogLine struct {
	Timestamp    string            `json:"timestamp"`
	Time         string            `json:"time"`
	Severity     string            `json:"severity"`
	Level        string            `json:"level"`
	Service      string            `json:"service"`
	Environment  string            `json:"environment"`
	Revision     string            `json:"revision"`
	DeploymentID string            `json:"deployment_id"`
	TraceID      string            `json:"trace_id"`
	Attributes   map[string]string `json:"attributes"`
}

// FromFileLine always preserves raw input. If the line is a JSON object with
// known, valid fields, it also attaches those fields for querying/correlation.
// Unstructured or invalid JSON lines remain ordinary file events.
func FromFileLine(line string, receivedAt time.Time) store.Record {
	record := store.Record{
		Line: line, Timestamp: receivedAt.UTC(), SourceID: "file", Origin: "file",
	}
	if !strings.HasPrefix(strings.TrimSpace(line), "{") {
		return record
	}
	var fields jsonLogLine
	if err := json.Unmarshal([]byte(line), &fields); err != nil {
		return record
	}
	timestamp := fields.Timestamp
	if timestamp == "" {
		timestamp = fields.Time
	}
	if parsed, err := time.Parse(time.RFC3339Nano, timestamp); err == nil {
		record.Timestamp = parsed.UTC()
	}

	severity := strings.ToLower(strings.TrimSpace(fields.Severity))
	if severity == "" {
		severity = strings.ToLower(strings.TrimSpace(fields.Level))
	}
	if severity == "warning" {
		severity = "warn"
	}
	if _, ok := validSeverity[severity]; ok {
		record.Severity = severity
	}
	if len(fields.Service) <= maxContextBytes {
		record.Service = fields.Service
	}
	if len(fields.Environment) <= maxContextBytes {
		record.Environment = fields.Environment
	}
	if len(fields.Revision) <= maxContextBytes {
		record.Revision = fields.Revision
	}
	if len(fields.DeploymentID) <= maxContextBytes {
		record.DeploymentID = fields.DeploymentID
	}
	if len(fields.TraceID) <= maxContextBytes {
		record.TraceID = fields.TraceID
	}
	if len(fields.Attributes) <= maxAttributeCount {
		attributes := make(map[string]string, len(fields.Attributes))
		valid := true
		for key, value := range fields.Attributes {
			if key == "" || len(key) > maxAttributeKeyBytes || len(value) > maxAttributeValueBytes {
				valid = false
				break
			}
			attributes[key] = value
		}
		if valid && len(attributes) > 0 {
			record.Attributes = attributes
		}
	}
	return record
}
