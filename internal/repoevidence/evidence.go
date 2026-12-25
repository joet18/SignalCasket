// Package repoevidence creates local, provenance-preserving repository datasets.
package repoevidence

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	SchemaVersion       = 1
	DefaultHorizonDays  = 90
	MinLabeledSamples   = 60
	MinPositiveSamples  = 12
	MinNegativeSamples  = 12
	MinLabeledRevisions = 20
	maxEvidenceLineSize = 4 << 20
)

// Dataset contains Git metadata, imported test summaries, explicit bug-fix
// evidence, and per-change labels. It does not include source contents.
type Dataset struct {
	SchemaVersion                int          `json:"schema_version"`
	RepositoryID                 string       `json:"repository_id"`
	Ref                          string       `json:"ref"`
	CollectedAt                  time.Time    `json:"collected_at"`
	LabelHorizonDays             int          `json:"label_horizon_days"`
	CoverageCompleteThrough      *time.Time   `json:"coverage_complete_through,omitempty"`
	UnchangedPathCoverageThrough *time.Time   `json:"unchanged_path_coverage_through,omitempty"`
	Commits                      []Commit     `json:"commits"`
	TestRuns                     []TestRun    `json:"test_runs"`
	BugFixLinks                  []BugFixLink `json:"bug_fix_links"`
	Samples                      []Sample     `json:"samples"`
	Readiness                    Readiness    `json:"readiness"`
}

type Commit struct {
	Revision  string        `json:"revision"`
	Parents   []string      `json:"parents"`
	Timestamp time.Time     `json:"timestamp"`
	Files     []ChangedFile `json:"files"`
}

type ChangedFile struct {
	Path     string `json:"path"`
	Added    int64  `json:"added"`
	Deleted  int64  `json:"deleted"`
	IsBinary bool   `json:"is_binary,omitempty"`
}

type TestRun struct {
	Revision             string          `json:"revision"`
	Command              string          `json:"command"`
	StartedAt            time.Time       `json:"started_at"`
	FinishedAt           time.Time       `json:"finished_at"`
	ArtifactSHA256       string          `json:"artifact_sha256"`
	StderrArtifactSHA256 string          `json:"stderr_artifact_sha256,omitempty"`
	Passed               bool            `json:"passed"`
	Packages             []PackageResult `json:"packages"`
	FailedTests          []string        `json:"failed_tests,omitempty"`
}

type PackageResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type BugFixLink struct {
	Revision           string   `json:"revision"`
	IssueRef           string   `json:"issue_ref"`
	ConfirmedBy        string   `json:"confirmed_by"`
	ConfirmationMethod string   `json:"confirmation_method"`
	ChangedFiles       []string `json:"changed_files"`
}

type Sample struct {
	Revision          string          `json:"revision"`
	ParentRevisions   []string        `json:"parent_revisions"`
	Timestamp         time.Time       `json:"timestamp"`
	File              ChangedFile     `json:"file"`
	TestEvidence      []TestReference `json:"test_evidence,omitempty"`
	Label             string          `json:"label"`
	LabelHorizonUntil time.Time       `json:"label_horizon_until"`
	BugFixRevision    string          `json:"bug_fix_revision,omitempty"`
	IssueRef          string          `json:"issue_ref,omitempty"`
	LabelProvenance   string          `json:"label_provenance"`
}

type TestReference struct {
	ArtifactSHA256       string    `json:"artifact_sha256"`
	StderrArtifactSHA256 string    `json:"stderr_artifact_sha256,omitempty"`
	Command              string    `json:"command"`
	StartedAt            time.Time `json:"started_at"`
	FinishedAt           time.Time `json:"finished_at"`
	Passed               bool      `json:"passed"`
	FailedTestCount      int       `json:"failed_test_count"`
}

type Readiness struct {
	LabeledSamples    int    `json:"labeled_samples"`
	PositiveSamples   int    `json:"positive_samples"`
	NegativeSamples   int    `json:"negative_samples"`
	UnknownSamples    int    `json:"unknown_samples"`
	DistinctRevisions int    `json:"distinct_labeled_revisions"`
	Status            string `json:"status"`
	Reason            string `json:"reason"`
}

// Options names all local inputs explicitly. Bug-fix coverage is treated as
// incomplete unless the caller supplies a trustworthy coverage end date.
type Options struct {
	RepositoryPath          string
	Ref                     string
	BugFixesPath            string
	TestManifestPath        string
	CoverageCompleteThrough *time.Time
	// UnchangedPathCoverageThrough permits negative labels only when the full
	// reachable Git history has no later change to the exact path in the window.
	UnchangedPathCoverageThrough *time.Time
	HorizonDays                  int
	Now                          time.Time
}

type bugFixInput struct {
	Revision           string `json:"revision"`
	IssueRef           string `json:"issue_ref"`
	ConfirmedBy        string `json:"confirmed_by"`
	ConfirmationMethod string `json:"confirmation_method"`
}

type goTestEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
}

// Collect reads commit metadata from an explicit local repository path and
// joins optional test JSON and manually confirmed bug-fix links.
func Collect(ctx context.Context, options Options) (Dataset, error) {
	if strings.TrimSpace(options.RepositoryPath) == "" {
		return Dataset{}, errors.New("repository path is required")
	}
	root, err := filepath.Abs(options.RepositoryPath)
	if err != nil {
		return Dataset{}, fmt.Errorf("resolve repository path: %w", err)
	}
	rootOutput, err := git(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return Dataset{}, fmt.Errorf("resolve Git repository: %w", err)
	}
	root = strings.TrimSpace(string(rootOutput))
	ref := options.Ref
	if ref == "" {
		ref = "HEAD"
	}
	resolvedRefOutput, err := git(ctx, root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return Dataset{}, fmt.Errorf("resolve commit ref %q: %w", ref, err)
	}
	resolvedRef := strings.TrimSpace(string(resolvedRefOutput))
	commits, err := readCommits(ctx, root, resolvedRef)
	if err != nil {
		return Dataset{}, err
	}
	commitByRevision := make(map[string]Commit, len(commits))
	for _, commit := range commits {
		commitByRevision[commit.Revision] = commit
	}

	fixes := make([]BugFixLink, 0)
	if options.BugFixesPath != "" {
		fixes, err = readBugFixLinks(options.BugFixesPath, commitByRevision)
		if err != nil {
			return Dataset{}, err
		}
	}
	testRuns := make([]TestRun, 0)
	if options.TestManifestPath != "" {
		testRuns, err = readTestManifest(options.TestManifestPath, commitByRevision)
		if err != nil {
			return Dataset{}, err
		}
	}

	horizon := options.HorizonDays
	if horizon == 0 {
		horizon = DefaultHorizonDays
	}
	if horizon < 1 || horizon > 3650 {
		return Dataset{}, errors.New("label horizon must be between 1 and 3650 days")
	}
	now := options.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if options.CoverageCompleteThrough != nil && options.CoverageCompleteThrough.After(now) {
		return Dataset{}, errors.New("complete coverage date cannot be in the future")
	}
	if options.UnchangedPathCoverageThrough != nil && options.UnchangedPathCoverageThrough.After(now) {
		return Dataset{}, errors.New("unchanged path coverage date cannot be in the future")
	}
	repositoryHash := sha256.Sum256([]byte(filepath.Clean(root)))
	dataset := Dataset{
		SchemaVersion: SchemaVersion, RepositoryID: "repo_" + hex.EncodeToString(repositoryHash[:8]),
		Ref: resolvedRef, CollectedAt: now.UTC(), LabelHorizonDays: horizon,
		CoverageCompleteThrough:      options.CoverageCompleteThrough,
		UnchangedPathCoverageThrough: options.UnchangedPathCoverageThrough,
		Commits:                      commits, TestRuns: testRuns, BugFixLinks: fixes,
	}
	dataset.Samples = buildSamples(commits, fixes, testRuns, horizon, options.CoverageCompleteThrough)
	if options.UnchangedPathCoverageThrough != nil {
		if err := applyUnchangedPathLabels(ctx, root, resolvedRef, dataset.Samples, *options.UnchangedPathCoverageThrough); err != nil {
			return Dataset{}, err
		}
	}
	dataset.Readiness = assess(dataset.Samples)
	return dataset, nil
}

func readCommits(ctx context.Context, root, ref string) ([]Commit, error) {
	return readHistory(ctx, root, ref, false)
}

func readHistory(ctx context.Context, root, ref string, includeMerges bool) ([]Commit, error) {
	format := "format:commit%x09%H%x09%P%x09%ct"
	args := []string{"log", "--root", "--reverse", "--no-renames", "--format=" + format, "--numstat"}
	if includeMerges {
		// Compare each merge with its first parent so merge-only changes are seen.
		args = append(args, "--diff-merges=first-parent")
	} else {
		args = append(args, "--no-merges")
	}
	output, err := git(ctx, root, append(args, ref)...)
	if err != nil {
		return nil, fmt.Errorf("read Git history: %w", err)
	}
	commits := make([]Commit, 0)
	var current *Commit
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 64*1024), maxEvidenceLineSize)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "commit\t") {
			parts := strings.SplitN(line, "\t", 4)
			if len(parts) != 4 {
				return nil, fmt.Errorf("parse Git commit metadata %q", line)
			}
			unixSeconds, parseErr := strconv.ParseInt(parts[3], 10, 64)
			if parseErr != nil {
				return nil, fmt.Errorf("parse commit timestamp for %s: %w", parts[1], parseErr)
			}
			parents := strings.Fields(parts[2])
			commits = append(commits, Commit{Revision: parts[1], Parents: parents, Timestamp: time.Unix(unixSeconds, 0).UTC(), Files: make([]ChangedFile, 0)})
			current = &commits[len(commits)-1]
			continue
		}
		if current == nil || line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		added, addErr := parseNumstat(parts[0])
		deleted, deleteErr := parseNumstat(parts[1])
		if addErr != nil || deleteErr != nil {
			return nil, fmt.Errorf("parse changed-file statistics for %s", current.Revision)
		}
		path := parts[2]
		if strings.HasPrefix(path, "\"") {
			if decoded, decodeErr := strconv.Unquote(path); decodeErr == nil {
				path = decoded
			}
		}
		if path != "" {
			current.Files = append(current.Files, ChangedFile{Path: path, Added: added, Deleted: deleted, IsBinary: parts[0] == "-" || parts[1] == "-"})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan Git history: %w", err)
	}
	return commits, nil
}

func applyUnchangedPathLabels(ctx context.Context, root, ref string, samples []Sample, through time.Time) error {
	shallow, err := git(ctx, root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return fmt.Errorf("check Git history completeness: %w", err)
	}
	if strings.TrimSpace(string(shallow)) != "false" {
		return errors.New("unchanged path labels require a non-shallow Git repository")
	}
	history, err := readHistory(ctx, root, ref, true)
	if err != nil {
		return err
	}
	byPath := make(map[string][]time.Time)
	var latest time.Time
	for _, commit := range history {
		if commit.Timestamp.After(latest) {
			latest = commit.Timestamp
		}
		for _, file := range commit.Files {
			byPath[file.Path] = append(byPath[file.Path], commit.Timestamp)
		}
	}
	if latest.Before(through) {
		return errors.New("unchanged path coverage date is later than the latest reachable commit")
	}
	for path, times := range byPath {
		sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
		byPath[path] = times
	}
	for i := range samples {
		sample := &samples[i]
		if sample.Label != "unknown" || through.Before(sample.LabelHorizonUntil) {
			continue
		}
		times := byPath[sample.File.Path]
		next := sort.Search(len(times), func(i int) bool { return times[i].After(sample.Timestamp) })
		if next < len(times) && !times[next].After(sample.LabelHorizonUntil) {
			continue
		}
		sample.Label = "negative"
		sample.LabelProvenance = "no later exact-path changes in reachable Git history through " + through.UTC().Format(time.RFC3339)
	}
	return nil
}

func parseNumstat(value string) (int64, error) {
	if value == "-" {
		return 0, nil
	}
	return strconv.ParseInt(value, 10, 64)
}

func readBugFixLinks(path string, commits map[string]Commit) ([]BugFixLink, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open bug-fix evidence %q: %w", path, err)
	}
	defer file.Close()
	links := make([]BugFixLink, 0)
	lines := bufio.NewScanner(file)
	lines.Buffer(make([]byte, 64*1024), maxEvidenceLineSize)
	lineNumber := 0
	for lines.Scan() {
		lineNumber++
		if strings.TrimSpace(lines.Text()) == "" {
			continue
		}
		var input bugFixInput
		if err := json.Unmarshal(lines.Bytes(), &input); err != nil {
			return nil, fmt.Errorf("parse bug-fix evidence line %d: %w", lineNumber, err)
		}
		if _, ok := commits[input.Revision]; !ok {
			return nil, fmt.Errorf("bug-fix revision %q on line %d is not in selected ref history", input.Revision, lineNumber)
		}
		if strings.TrimSpace(input.IssueRef) == "" || strings.TrimSpace(input.ConfirmedBy) == "" {
			return nil, fmt.Errorf("bug-fix evidence line %d requires issue_ref and confirmed_by", lineNumber)
		}
		method := strings.TrimSpace(input.ConfirmationMethod)
		if method != "issue_linked" && method != "manual_review" && method != "regression_test" {
			return nil, fmt.Errorf("bug-fix evidence line %d has unsupported confirmation_method %q", lineNumber, method)
		}
		links = append(links, BugFixLink{
			Revision: input.Revision, IssueRef: input.IssueRef, ConfirmedBy: input.ConfirmedBy,
			ConfirmationMethod: method, ChangedFiles: filePaths(commits[input.Revision].Files),
		})
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read bug-fix evidence: %w", err)
	}
	return links, nil
}

type testManifestEntry struct {
	Revision       string    `json:"revision"`
	Command        string    `json:"command"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
	Artifact       string    `json:"artifact"`
	StderrArtifact string    `json:"stderr_artifact,omitempty"`
}

func readTestManifest(path string, commits map[string]Commit) ([]TestRun, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open test manifest %q: %w", path, err)
	}
	defer file.Close()
	runs := make([]TestRun, 0)
	manifestDir := filepath.Dir(path)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), maxEvidenceLineSize)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		var entry testManifestEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, fmt.Errorf("parse test manifest line %d: %w", lineNumber, err)
		}
		if _, ok := commits[entry.Revision]; !ok {
			return nil, fmt.Errorf("test revision %q on manifest line %d is not in selected ref history", entry.Revision, lineNumber)
		}
		if strings.TrimSpace(entry.Command) == "" || strings.TrimSpace(entry.Artifact) == "" || entry.StartedAt.IsZero() || entry.FinishedAt.IsZero() {
			return nil, fmt.Errorf("test manifest line %d requires command, artifact, started_at, and finished_at", lineNumber)
		}
		artifactPath := entry.Artifact
		if !filepath.IsAbs(artifactPath) {
			artifactPath = filepath.Join(manifestDir, artifactPath)
		}
		run, err := readGoTestRun(artifactPath, entry.Revision, entry.Command, entry.StartedAt, entry.FinishedAt)
		if err != nil {
			return nil, fmt.Errorf("test manifest line %d: %w", lineNumber, err)
		}
		if entry.StderrArtifact != "" {
			stderrPath := entry.StderrArtifact
			if !filepath.IsAbs(stderrPath) {
				stderrPath = filepath.Join(manifestDir, stderrPath)
			}
			run.StderrArtifactSHA256, err = fileSHA256(stderrPath)
			if err != nil {
				return nil, fmt.Errorf("hash stderr artifact on manifest line %d: %w", lineNumber, err)
			}
		}
		runs = append(runs, run)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read test manifest: %w", err)
	}
	return runs, nil
}

func readGoTestRun(path, revision, command string, startedAt, finishedAt time.Time) (TestRun, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return TestRun{}, fmt.Errorf("read Go test JSON %q: %w", path, err)
	}
	if finishedAt.Before(startedAt) {
		return TestRun{}, errors.New("test finish time must not precede start time")
	}
	packages := make(map[string]string)
	failedTests := make(map[string]struct{})
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), maxEvidenceLineSize)
	for scanner.Scan() {
		var event goTestEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return TestRun{}, fmt.Errorf("parse Go test JSON: %w", err)
		}
		if event.Package == "" {
			continue
		}
		if event.Action == "pass" || event.Action == "fail" || event.Action == "skip" {
			packages[event.Package] = event.Action
		}
		if event.Action == "fail" && event.Test != "" {
			failedTests[event.Package+"/"+event.Test] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		return TestRun{}, fmt.Errorf("scan Go test JSON: %w", err)
	}
	if len(packages) == 0 {
		return TestRun{}, errors.New("Go test JSON contains no package pass/fail/skip outcomes")
	}
	packageResults := make([]PackageResult, 0, len(packages))
	passed := true
	for name, status := range packages {
		packageResults = append(packageResults, PackageResult{Name: name, Status: status})
		if status == "fail" {
			passed = false
		}
	}
	sort.Slice(packageResults, func(i, j int) bool { return packageResults[i].Name < packageResults[j].Name })
	failed := make([]string, 0, len(failedTests))
	for name := range failedTests {
		failed = append(failed, name)
	}
	sort.Strings(failed)
	digest := sha256.Sum256(data)
	return TestRun{
		Revision: revision, Command: command, StartedAt: startedAt.UTC(), FinishedAt: finishedAt.UTC(),
		ArtifactSHA256: hex.EncodeToString(digest[:]), Passed: passed,
		Packages: packageResults, FailedTests: failed,
	}, nil
}

func buildSamples(commits []Commit, fixes []BugFixLink, runs []TestRun, horizonDays int, coverage *time.Time) []Sample {
	commitByRevision := make(map[string]Commit, len(commits))
	for _, commit := range commits {
		commitByRevision[commit.Revision] = commit
	}
	testByRevision := make(map[string][]TestRun, len(runs))
	for _, run := range runs {
		testByRevision[run.Revision] = append(testByRevision[run.Revision], run)
	}
	horizon := time.Duration(horizonDays) * 24 * time.Hour
	samples := make([]Sample, 0)
	for _, commit := range commits {
		runsForCommit := testByRevision[commit.Revision]
		for _, file := range commit.Files {
			sample := Sample{
				Revision: commit.Revision, ParentRevisions: append([]string(nil), commit.Parents...),
				Timestamp: commit.Timestamp, File: file,
				Label: "unknown", LabelHorizonUntil: commit.Timestamp.Add(horizon),
				LabelProvenance: "no confirmed bug-fix link or complete follow-up coverage",
			}
			for _, run := range runsForCommit {
				sample.TestEvidence = append(sample.TestEvidence, TestReference{
					ArtifactSHA256: run.ArtifactSHA256, StderrArtifactSHA256: run.StderrArtifactSHA256, Command: run.Command,
					StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
					Passed: run.Passed, FailedTestCount: len(run.FailedTests),
				})
			}
			for _, fix := range fixes {
				fixCommit, ok := commitByRevision[fix.Revision]
				if !ok || !fixCommit.Timestamp.After(commit.Timestamp) || fixCommit.Timestamp.After(sample.LabelHorizonUntil) || !hasPath(fix.ChangedFiles, file.Path) {
					continue
				}
				sample.Label = "positive"
				sample.BugFixRevision = fix.Revision
				sample.IssueRef = fix.IssueRef
				sample.LabelProvenance = fix.ConfirmationMethod + " confirmed by " + fix.ConfirmedBy
				break
			}
			if sample.Label == "unknown" && coverage != nil && !coverage.Before(sample.LabelHorizonUntil) {
				sample.Label = "negative"
				sample.LabelProvenance = "complete bug-fix link coverage through " + coverage.UTC().Format(time.RFC3339)
			}
			samples = append(samples, sample)
		}
	}
	return samples
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %q: %w", path, err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("read %q: %w", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func assess(samples []Sample) Readiness {
	readiness := Readiness{Status: "insufficient_data"}
	revisions := make(map[string]struct{})
	for _, sample := range samples {
		switch sample.Label {
		case "positive":
			readiness.PositiveSamples++
		case "negative":
			readiness.NegativeSamples++
		default:
			readiness.UnknownSamples++
		}
		if sample.Label != "unknown" {
			readiness.LabeledSamples++
			revisions[sample.Revision] = struct{}{}
		}
	}
	readiness.DistinctRevisions = len(revisions)
	if readiness.LabeledSamples >= MinLabeledSamples && readiness.PositiveSamples >= MinPositiveSamples && readiness.NegativeSamples >= MinNegativeSamples && readiness.DistinctRevisions >= MinLabeledRevisions {
		readiness.Status = "ready_for_evaluation"
		readiness.Reason = "Basic label counts meet the evaluation minimums; the evaluator must still validate chronological splits."
	} else {
		readiness.Reason = "Need at least 60 labeled samples, 12 positive, 12 negative, and 20 labeled revisions."
	}
	return readiness
}

func git(ctx context.Context, root string, args ...string) ([]byte, error) {
	commandArgs := append([]string{"-C", root}, args...)
	command := exec.CommandContext(ctx, "git", commandArgs...)
	output, err := command.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, err
	}
	return output, nil
}

func filePaths(files []ChangedFile) []string {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, file.Path)
	}
	return paths
}

func hasPath(paths []string, target string) bool {
	for _, path := range paths {
		if path == target {
			return true
		}
	}
	return false
}

// WriteJSON writes the dataset without exposing source file contents.
func WriteJSON(writer io.Writer, dataset Dataset) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(dataset); err != nil {
		return fmt.Errorf("write evidence dataset: %w", err)
	}
	return nil
}
