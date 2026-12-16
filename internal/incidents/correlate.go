// Package incidents groups retained events into explainable debugging incidents.
package incidents

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/joet18/signalcasket/internal/store"
)

const (
	CorrelationWindow      = 5 * time.Minute
	MaxEventPreview        = 200
	MaxPreviewContentBytes = 1 << 20
)

// Summary is the shareable, explainable incident overview.
type Summary struct {
	ID             string         `json:"id"`
	URL            string         `json:"url"`
	Correlation    string         `json:"correlation"`
	FirstSeen      time.Time      `json:"first_seen"`
	LastSeen       time.Time      `json:"last_seen"`
	Services       []string       `json:"services"`
	SourceIDs      []string       `json:"source_ids"`
	Origins        []string       `json:"origins"`
	Environments   []string       `json:"environments"`
	Revisions      []string       `json:"revisions"`
	DeploymentIDs  []string       `json:"deployment_ids"`
	TraceID        string         `json:"trace_id,omitempty"`
	EventCount     int            `json:"event_count"`
	ErrorCount     int            `json:"error_count"`
	FatalCount     int            `json:"fatal_count"`
	SeverityCounts map[string]int `json:"severity_counts"`
}

// Incident includes a bounded sample of related events. EventCount describes
// all matched events, while Events contains at most MaxEventPreview records.
type Incident struct {
	Summary
	Events          []store.Record `json:"events"`
	EventsTruncated bool           `json:"events_truncated"`
}

type accumulator struct {
	incident     Incident
	previewBytes int64
	services     map[string]struct{}
	sourceIDs    map[string]struct{}
	origins      map[string]struct{}
	environments map[string]struct{}
	revisions    map[string]struct{}
	deployments  map[string]struct{}
}

// Correlate returns deterministic incidents in most-recently-seen order.
// Only groups containing an error or fatal record are incidents. When
// maxEventPreview is zero, no event bodies are retained in the summaries.
func Correlate(records []store.Record, maxEventPreview int) []Incident {
	if maxEventPreview < 0 {
		maxEventPreview = 0
	}
	if maxEventPreview > MaxEventPreview {
		maxEventPreview = MaxEventPreview
	}
	groups := make(map[string]*accumulator)
	for _, record := range records {
		key, correlation, traceID := groupKey(record)
		group := groups[key]
		if group == nil {
			id := incidentID(key)
			group = &accumulator{
				incident: Incident{Summary: Summary{
					ID: id, URL: "/api/v1/incidents/" + id, Correlation: correlation,
					FirstSeen: record.Timestamp, LastSeen: record.Timestamp,
					TraceID: traceID, SeverityCounts: make(map[string]int),
				}},
				services: make(map[string]struct{}), sourceIDs: make(map[string]struct{}),
				origins: make(map[string]struct{}), environments: make(map[string]struct{}),
				revisions: make(map[string]struct{}), deployments: make(map[string]struct{}),
			}
			groups[key] = group
		}
		addRecord(group, record, maxEventPreview)
	}

	incidents := make([]Incident, 0, len(groups))
	for _, group := range groups {
		if group.incident.ErrorCount+group.incident.FatalCount == 0 {
			continue
		}
		group.incident.Services = sortedValues(group.services)
		group.incident.SourceIDs = sortedValues(group.sourceIDs)
		group.incident.Origins = sortedValues(group.origins)
		group.incident.Environments = sortedValues(group.environments)
		group.incident.Revisions = sortedValues(group.revisions)
		group.incident.DeploymentIDs = sortedValues(group.deployments)
		incidents = append(incidents, group.incident)
	}
	sort.Slice(incidents, func(i, j int) bool {
		if incidents[i].LastSeen.Equal(incidents[j].LastSeen) {
			return incidents[i].ID < incidents[j].ID
		}
		return incidents[i].LastSeen.After(incidents[j].LastSeen)
	})
	return incidents
}

func groupKey(record store.Record) (key, correlation, traceID string) {
	if record.TraceID != "" {
		key = encodedKey("trace", record.TraceID)
		return key, "trace_id", record.TraceID
	}
	var scope, rule string
	switch {
	case record.DeploymentID != "":
		scope = encodedKey("deployment", record.Service, record.Environment, record.DeploymentID)
		rule = "deployment_5m"
		if record.Service != "" {
			rule = "service_deployment_5m"
		}
	case record.Revision != "":
		scope = encodedKey("revision", record.Service, record.Environment, record.Revision)
		rule = "revision_5m"
		if record.Service != "" {
			rule = "service_revision_5m"
		}
	case record.Service != "":
		scope = encodedKey("service", record.Service, record.Environment)
		rule = "service_5m"
	default:
		scope = encodedKey("source", record.SourceID, record.Environment)
		rule = "source_5m"
	}
	seconds := record.Timestamp.UTC().Unix()
	windowSeconds := int64(CorrelationWindow / time.Second)
	window := seconds / windowSeconds
	if seconds < 0 && seconds%windowSeconds != 0 {
		window--
	}
	return encodedKey(rule, scope, strconv.FormatInt(window, 10)), rule, ""
}

func encodedKey(parts ...string) string {
	key, _ := json.Marshal(parts)
	return string(key)
}

func incidentID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "inc_" + hex.EncodeToString(sum[:16])
}

func addRecord(group *accumulator, record store.Record, maxEventPreview int) {
	incident := &group.incident
	incident.EventCount++
	if record.Timestamp.Before(incident.FirstSeen) {
		incident.FirstSeen = record.Timestamp
	}
	if record.Timestamp.After(incident.LastSeen) {
		incident.LastSeen = record.Timestamp
	}
	severity := record.Severity
	if severity == "" {
		severity = "unknown"
	}
	incident.SeverityCounts[severity]++
	switch severity {
	case "error":
		incident.ErrorCount++
	case "fatal":
		incident.FatalCount++
	}
	addValue(group.services, record.Service)
	addValue(group.sourceIDs, record.SourceID)
	addValue(group.origins, record.Origin)
	addValue(group.environments, record.Environment)
	addValue(group.revisions, record.Revision)
	addValue(group.deployments, record.DeploymentID)
	if maxEventPreview == 0 {
		incident.EventsTruncated = true
		return
	}
	contentBytes := int64(len(record.Line) + len(record.SourceID) + len(record.Origin) + len(record.Severity) + len(record.Service) + len(record.Environment) + len(record.Revision) + len(record.DeploymentID) + len(record.TraceID))
	for key, value := range record.Attributes {
		contentBytes += int64(len(key) + len(value))
	}
	if len(incident.Events) < maxEventPreview && group.previewBytes+contentBytes <= MaxPreviewContentBytes {
		incident.Events = append(incident.Events, record)
		group.previewBytes += contentBytes
		return
	}
	incident.EventsTruncated = true
}

func addValue(values map[string]struct{}, value string) {
	if value != "" {
		values[value] = struct{}{}
	}
}

func sortedValues(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

// ValidateID performs the inexpensive format check used by the detail route.
func ValidateID(value string) error {
	if len(value) != len("inc_")+32 || value[:4] != "inc_" {
		return fmt.Errorf("invalid incident ID")
	}
	if _, err := hex.DecodeString(value[4:]); err != nil {
		return fmt.Errorf("invalid incident ID")
	}
	return nil
}
