// Command signalctl provides local operator views over SignalCasket's HTTP API.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/joet18/signalcasket/internal/incidents"
	"github.com/joet18/signalcasket/internal/riskmodel"
	"github.com/joet18/signalcasket/internal/store"
)

const maxResponseBytes = 32 << 20
const backupPageSize = 16

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "signalctl:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	api := "http://127.0.0.1:8080"
	if value := os.Getenv("SIGNALCASKET_API"); value != "" {
		api = value
	}
	for len(args) > 0 && strings.HasPrefix(args[0], "--api=") {
		api = strings.TrimPrefix(args[0], "--api=")
		args = args[1:]
	}
	if len(args) > 1 && args[0] == "--api" {
		api = args[1]
		args = args[2:]
	}
	base, err := localAPI(api)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("usage: signalctl [--api http://127.0.0.1:8080] <status|events|incidents|explain|backup|restore>")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	switch args[0] {
	case "status":
		resp, body, err := get(client, base+"/status")
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("status endpoint returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
		}
		fmt.Println(strings.TrimSpace(string(body)))
		return nil
	case "events":
		return events(client, base, args[1:])
	case "incidents":
		return incidentList(client, base, args[1:])
	case "explain":
		return explain(args[1:])
	case "backup":
		return backup(client, base, args[1:])
	case "restore":
		return restore(args[1:])
	default:
		return fmt.Errorf("unknown command %q; use status, events, incidents, explain, backup, or restore", args[0])
	}
}

func localAPI(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("API must be a plain HTTP URL on localhost or a loopback IP")
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", errors.New("API must resolve to localhost or a loopback IP")
	}
	return strings.TrimRight(raw, "/"), nil
}

func get(client *http.Client, target string) (*http.Response, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return resp, nil, err
	}
	if len(body) > maxResponseBytes {
		return resp, nil, errors.New("API response exceeds 32 MiB safety limit")
	}
	return resp, body, nil
}

func queryFlags(name string, args []string, includeSeverity bool) (url.Values, bool, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	limit := fs.Int("limit", 100, "maximum rows to display (1–10000)")
	source := fs.String("source", "", "filter by producer/source ID")
	origin := fs.String("origin", "", "filter by ingestion origin")
	service := fs.String("service", "", "filter by service")
	environment := fs.String("environment", "", "filter by environment")
	revision := fs.String("revision", "", "filter by revision")
	deployment := fs.String("deployment", "", "filter by deployment ID")
	trace := fs.String("trace", "", "filter by trace ID")
	from := fs.String("from", "", "inclusive RFC3339 start time")
	to := fs.String("to", "", "inclusive RFC3339 end time")
	jsonOut := fs.Bool("json", false, "print JSON")
	severity := fs.String("severity", "", "filter by severity")
	if err := fs.Parse(args); err != nil {
		return nil, false, err
	}
	if fs.NArg() != 0 {
		return nil, false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	maxLimit := 10000
	if !includeSeverity {
		maxLimit = 500
	}
	if *limit < 1 || *limit > maxLimit {
		return nil, false, fmt.Errorf("limit must be from 1 to %d", maxLimit)
	}
	q := url.Values{"limit": {fmt.Sprint(*limit)}}
	for key, value := range map[string]string{"source_id": *source, "origin": *origin, "service": *service, "environment": *environment, "revision": *revision, "deployment_id": *deployment, "trace_id": *trace, "from": *from, "to": *to} {
		if value != "" {
			q.Set(key, value)
		}
	}
	if includeSeverity && *severity != "" {
		q.Set("severity", *severity)
	}
	return q, *jsonOut, nil
}

func events(client *http.Client, base string, args []string) error {
	q, jsonOut, err := queryFlags("events", args, true)
	if err != nil {
		return err
	}
	resp, body, err := get(client, base+"/api/v1/events?"+q.Encode())
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("events returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var records []store.Record
	if err := json.Unmarshal(body, &records); err != nil {
		return fmt.Errorf("decode events: %w", err)
	}
	if jsonOut {
		return json.NewEncoder(os.Stdout).Encode(records)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tTIME\tSEVERITY\tSERVICE\tORIGIN\tMESSAGE")
	for _, r := range records {
		line := strings.ReplaceAll(strings.ReplaceAll(r.Line, "\n", `\n`), "\t", `\t`)
		if len(line) > 120 {
			line = line[:117] + "..."
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Timestamp.Format(time.RFC3339), r.Severity, r.Service, r.Origin, line)
	}
	return w.Flush()
}

func incidentList(client *http.Client, base string, args []string) error {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		resp, body, err := get(client, base+"/api/v1/incidents/"+url.PathEscape(args[0]))
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("incident detail returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
		}
		var result incidents.Incident
		if err := json.Unmarshal(body, &result); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	q, jsonOut, err := queryFlags("incidents", args, false)
	if err != nil {
		return err
	}
	resp, body, err := get(client, base+"/api/v1/incidents?"+q.Encode())
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("incidents returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var rows []incidents.Summary
	if err := json.Unmarshal(body, &rows); err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tFIRST SEEN\tSEVERITY\tEVENTS\tSERVICES\tCORRELATION")
	for _, r := range rows {
		severity := ""
		if r.FatalCount > 0 {
			severity = "fatal"
		} else if r.ErrorCount > 0 {
			severity = "error"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", r.ID, r.FirstSeen.Format(time.RFC3339), severity, r.EventCount, strings.Join(r.Services, ","), r.Correlation)
	}
	return w.Flush()
}

func explain(args []string) error {
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("report", "", "riskmodel report JSON path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("explain requires --report PATH")
	}
	f, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer f.Close()
	var report riskmodel.Report
	if err := json.NewDecoder(io.LimitReader(f, maxResponseBytes)).Decode(&report); err != nil {
		return err
	}
	fmt.Printf("Status: %s\nModel: %s\nDataset: %s (%s)\n", report.Status, report.ModelVersion, report.DatasetRepositoryID, report.DatasetRef)
	if report.Reason != "" {
		fmt.Printf("Reason: %s\n", report.Reason)
	}
	fmt.Printf("Evidence: %d revisions, %d labeled samples (%d positive, %d negative)\n", report.Support.LabeledRevisions, report.Support.LabeledSamples, report.Support.PositiveSamples, report.Support.NegativeSamples)
	if report.LogisticMetrics != nil {
		m := report.LogisticMetrics
		fmt.Printf("Holdout: precision %.3f, recall %.3f, Brier %.4f\n", m.Precision, m.Recall, m.BrierScore)
	} else {
		fmt.Println("Holdout metrics: unavailable")
	}
	if len(report.CandidatePredictions) == 0 {
		fmt.Println("Candidate risk scores: none emitted by the evaluator")
		return nil
	}
	fmt.Println("Candidate explanations:")
	for _, p := range report.CandidatePredictions {
		fmt.Printf("  %s (%s): %.3f", p.FilePath, p.Revision, p.RiskProbability)
		for _, c := range p.Contributions {
			fmt.Printf("; %s %+.3f", c.Feature, c.LogitContribution)
		}
		fmt.Println()
	}
	return nil
}

type backupHeader struct {
	Type          string    `json:"type"`
	SchemaVersion int       `json:"schema_version"`
	ExportedAt    time.Time `json:"exported_at"`
	API           string    `json:"api"`
}
type backupEvent struct {
	Type  string       `json:"type"`
	Event store.Record `json:"event"`
}

// restore loads a logical backup into a new SQLite file and refuses to replace existing data.
func restore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	input := fs.String("input", "", "SignalCasket JSONL backup")
	database := fs.String("db-path", "", "new SQLite database path (must not exist)")
	maxRecords := fs.Int("max-records", store.DefaultMaxRecords, "maximum retained records")
	maxBytes := fs.Int64("max-store-bytes", store.DefaultMaxBytes, "maximum retained event content bytes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *input == "" || *database == "" {
		return errors.New("restore requires --input BACKUP.jsonl and --db-path NEW_DATABASE")
	}
	if *maxRecords < 1 || *maxBytes < 1 {
		return errors.New("restore retention limits must be positive")
	}
	if _, err := os.Lstat(*database); err == nil {
		return errors.New("restore target already exists; choose a new database path")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*database), 0700); err != nil {
		return err
	}
	source, err := os.Open(*input)
	if err != nil {
		return err
	}
	defer source.Close()
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 64*1024), maxResponseBytes)
	if !scanner.Scan() {
		if scanner.Err() != nil {
			return scanner.Err()
		}
		return errors.New("backup is empty")
	}
	var header backupHeader
	if err := json.Unmarshal(scanner.Bytes(), &header); err != nil {
		return fmt.Errorf("decode backup header: %w", err)
	}
	if header.Type != "signalcasket_backup" || header.SchemaVersion != 1 {
		return errors.New("unsupported SignalCasket backup format")
	}
	tmp, err := os.CreateTemp(filepath.Dir(*database), ".signalcasket-restore-*.db")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	defer func() { os.Remove(tmpPath); os.Remove(tmpPath + "-wal"); os.Remove(tmpPath + "-shm") }()
	ctx := context.Background()
	logs, err := store.OpenSQLite(ctx, tmpPath, *maxRecords, *maxBytes)
	if err != nil {
		return err
	}
	count := 0
	for scanner.Scan() {
		var item backupEvent
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			logs.Close()
			return fmt.Errorf("decode backup event %d: %w", count+1, err)
		}
		if item.Type != "event" || item.Event.Timestamp.IsZero() || item.Event.SourceID == "" || item.Event.Origin == "" {
			logs.Close()
			return fmt.Errorf("backup event %d is missing required fields", count+1)
		}
		accepted, err := logs.AppendRecord(ctx, item.Event)
		if err != nil {
			logs.Close()
			return fmt.Errorf("restore event %d: %w", count+1, err)
		}
		if !accepted {
			logs.Close()
			return fmt.Errorf("restore event %d exceeds the configured byte limit", count+1)
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		logs.Close()
		return err
	}
	retained := logs.Stats().RetainedRecords
	if err := logs.Close(); err != nil {
		return err
	}
	if count == 0 {
		return errors.New("backup contains no events")
	}
	if err := os.Link(tmpPath, *database); err != nil {
		return fmt.Errorf("publish restored database without replacing an existing file: %w", err)
	}
	fmt.Printf("Loaded %d events; %d retained in %s (new event IDs assigned)\n", count, retained, *database)
	return nil
}

// backup streams bounded API pages to private temporary chunks, then writes them oldest-first.
func backup(client *http.Client, base string, args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	output := fs.String("output", "signalcasket-backup.jsonl", "output JSONL file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected backup arguments")
	}
	dir := filepath.Dir(*output)
	tmp, err := os.MkdirTemp(dir, ".signalcasket-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	chunks := []string{}
	var before int64
	count := 0
	for page := 0; ; page++ {
		if page >= 10000 {
			return errors.New("backup exceeded 10000 pages")
		}
		q := url.Values{"limit": {fmt.Sprint(backupPageSize)}}
		if before > 0 {
			q.Set("before_id", fmt.Sprint(before))
		}
		resp, body, err := get(client, base+"/api/v1/events?"+q.Encode())
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("events returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
		}
		var records []store.Record
		if err := json.Unmarshal(body, &records); err != nil {
			return err
		}
		if len(records) == 0 {
			break
		}
		path := filepath.Join(tmp, fmt.Sprintf("page-%06d", page))
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		for _, r := range records {
			if err := enc.Encode(backupEvent{Type: "event", Event: r}); err != nil {
				f.Close()
				return err
			}
			count++
		}
		if err := f.Close(); err != nil {
			return err
		}
		chunks = append(chunks, path)
		next := records[0].ID
		if next <= 0 || next >= before && before != 0 {
			return errors.New("event API returned a non-advancing backup cursor")
		}
		before = next
		if len(records) < backupPageSize {
			break
		}
	}
	stagedOutput := filepath.Join(tmp, "backup.jsonl")
	file, err := os.OpenFile(stagedOutput, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		file.Close()
		if !ok {
			os.Remove(stagedOutput)
		}
	}()
	writer := bufio.NewWriter(file)
	enc := json.NewEncoder(writer)
	if err := enc.Encode(backupHeader{Type: "signalcasket_backup", SchemaVersion: 1, ExportedAt: time.Now().UTC(), API: base}); err != nil {
		return err
	}
	for i := len(chunks) - 1; i >= 0; i-- {
		chunk, err := os.Open(chunks[i])
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, chunk)
		closeErr := chunk.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Link(stagedOutput, *output); err != nil {
		return fmt.Errorf("publish backup without replacing an existing file: %w", err)
	}
	ok = true
	fmt.Printf("Wrote %d events to %s\n", count, *output)
	return nil
}
