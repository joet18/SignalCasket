package repoevidence

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCollectLabelsOnlyWithExplicitEvidenceAndCompleteCoverage(t *testing.T) {
	root := t.TempDir()
	gitTest(t, root, "init", "-q")
	gitTest(t, root, "config", "user.name", "Evidence Test")
	gitTest(t, root, "config", "user.email", "evidence@example.invalid")
	writeTestFile(t, root, "src/a.go", "package a\n")
	first := commitAt(t, root, "2024-01-01T00:00:00Z", "first")
	writeTestFile(t, root, "src/a.go", "package a\n// fixed\n")
	fix := commitAt(t, root, "2024-01-20T00:00:00Z", "bugfix")
	writeTestFile(t, root, "src/b.go", "package b\n")
	last := commitAt(t, root, "2024-02-01T00:00:00Z", "feature")

	bugFixes := filepath.Join(t.TempDir(), "bug-fixes.jsonl")
	if err := os.WriteFile(bugFixes, []byte(`{"revision":"`+fix+`","issue_ref":"issue-42","confirmed_by":"reviewer","confirmation_method":"manual_review"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testDir := t.TempDir()
	testJSON := filepath.Join(testDir, "go-test.jsonl")
	if err := os.WriteFile(testJSON, []byte("{\"Action\":\"pass\",\"Package\":\"example/src\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	failingTestJSON := filepath.Join(testDir, "go-test-failing.jsonl")
	if err := os.WriteFile(failingTestJSON, []byte("{\"Action\":\"fail\",\"Package\":\"example/src\",\"Test\":\"TestBroken\"}\n{\"Action\":\"fail\",\"Package\":\"example/src\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderrArtifact := filepath.Join(testDir, "go-test.stderr")
	if err := os.WriteFile(stderrArtifact, []byte("test runner diagnostic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(testDir, "manifest.jsonl")
	manifestContent := `{"revision":"` + first + `","command":"go test -json ./...","started_at":"2024-01-01T01:00:00Z","finished_at":"2024-01-01T01:00:01Z","artifact":"go-test.jsonl","stderr_artifact":"go-test.stderr"}` + "\n" +
		`{"revision":"` + first + `","command":"go test -json ./...","started_at":"2024-01-02T01:00:00Z","finished_at":"2024-01-02T01:00:01Z","artifact":"go-test-failing.jsonl"}` + "\n"
	if err := os.WriteFile(manifest, []byte(manifestContent), 0o600); err != nil {
		t.Fatal(err)
	}
	coverage := time.Date(2024, 7, 1, 0, 0, 0, 0, time.UTC)
	dataset, err := Collect(context.Background(), Options{
		RepositoryPath: root, Ref: last, BugFixesPath: bugFixes,
		TestManifestPath:        manifest,
		CoverageCompleteThrough: &coverage, HorizonDays: 30,
		Now: time.Date(2024, 7, 2, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Commits) != 3 || dataset.Commits[0].Revision != first || len(dataset.Commits[0].Files) != 1 {
		t.Fatalf("commit metadata was not imported: %#v", dataset.Commits)
	}
	if len(dataset.TestRuns) != 2 || !dataset.TestRuns[0].Passed || dataset.TestRuns[0].ArtifactSHA256 == "" || len(dataset.TestRuns[0].StderrArtifactSHA256) != 64 || dataset.TestRuns[1].Passed {
		t.Fatalf("test artifact provenance missing: %#v", dataset.TestRuns)
	}
	var positive, negative int
	for _, sample := range dataset.Samples {
		if sample.Revision == first && sample.File.Path == "src/a.go" {
			if sample.Label != "positive" || sample.BugFixRevision != fix || sample.IssueRef != "issue-42" {
				t.Fatalf("explicit bug-fix label not preserved: %#v", sample)
			}
			positive++
			if len(sample.TestEvidence) != 2 || sample.TestEvidence[0].ArtifactSHA256 == sample.TestEvidence[1].ArtifactSHA256 {
				t.Fatalf("multiple test runs were not attached: %#v", sample.TestEvidence)
			}
		}
		if sample.File.Path == "src/b.go" {
			if sample.Label != "negative" || !strings.Contains(sample.LabelProvenance, "complete bug-fix link coverage") {
				t.Fatalf("negative label lacks complete coverage evidence: %#v", sample)
			}
			negative++
		}
	}
	if positive != 1 || negative != 1 || dataset.Readiness.PositiveSamples != 1 || dataset.Readiness.NegativeSamples != 2 {
		t.Fatalf("unexpected labels/readiness: %#v samples=%#v", dataset.Readiness, dataset.Samples)
	}
}

func TestCollectRejectsUnconfirmedOrUnlinkedBugFixEvidence(t *testing.T) {
	root := t.TempDir()
	gitTest(t, root, "init", "-q")
	gitTest(t, root, "config", "user.name", "Evidence Test")
	gitTest(t, root, "config", "user.email", "evidence@example.invalid")
	writeTestFile(t, root, "main.go", "package main\n")
	revision := commitAt(t, root, "2024-01-01T00:00:00Z", "something changed")
	bugFixes := filepath.Join(t.TempDir(), "bug-fixes.jsonl")
	if err := os.WriteFile(bugFixes, []byte(`{"revision":"`+revision+`","issue_ref":"","confirmed_by":"","confirmation_method":"keyword"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Collect(context.Background(), Options{RepositoryPath: root, BugFixesPath: bugFixes}); err == nil {
		t.Fatal("Collect accepted a bug-fix link without explicit confirmation")
	}
}

func TestBuildSamplesDoesNotInventNegativeLabelsWithoutCoverage(t *testing.T) {
	commit := Commit{
		Revision: "revision-a", Timestamp: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		Files: []ChangedFile{{Path: "src/file.go", Added: 1}},
	}
	samples := buildSamples([]Commit{commit}, nil, nil, DefaultHorizonDays, nil)
	if len(samples) != 1 || samples[0].Label != "unknown" {
		t.Fatalf("missing follow-up evidence became a label: %#v", samples)
	}
}

func TestUnchangedPathCoverageIncludesMergeChanges(t *testing.T) {
	root := t.TempDir()
	gitTest(t, root, "init", "-q")
	gitTest(t, root, "config", "user.name", "Evidence Test")
	gitTest(t, root, "config", "user.email", "evidence@example.invalid")
	writeTestFile(t, root, "merge.go", "package example\n")
	writeTestFile(t, root, "stable.go", "package example\n")
	first := commitAt(t, root, "2024-01-01T00:00:00Z", "initial")
	mainBranch := gitTest(t, root, "symbolic-ref", "--short", "HEAD")
	gitTest(t, root, "checkout", "-q", "-b", "side")
	writeTestFile(t, root, "side.go", "package example\n")
	commitAt(t, root, "2024-01-02T00:00:00Z", "side")
	gitTest(t, root, "checkout", "-q", mainBranch)
	writeTestFile(t, root, "main.go", "package example\n")
	commitAt(t, root, "2024-01-03T00:00:00Z", "main")
	gitTest(t, root, "merge", "--no-ff", "--no-commit", "side")
	writeTestFile(t, root, "merge.go", "package example\n// merge-only change\n")
	commitAt(t, root, "2024-01-10T00:00:00Z", "merge")
	writeTestFile(t, root, "late.go", "package example\n")
	commitAt(t, root, "2024-07-01T00:00:00Z", "late")
	through := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	dataset, err := Collect(context.Background(), Options{RepositoryPath: root, HorizonDays: 30,
		UnchangedPathCoverageThrough: &through, Now: through.AddDate(0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	for _, sample := range dataset.Samples {
		if sample.Revision == first {
			labels[sample.File.Path] = sample.Label
		}
	}
	if labels["merge.go"] != "unknown" || labels["stable.go"] != "negative" {
		t.Fatalf("merge changes must prevent an unchanged-path label: %#v", labels)
	}
}

func TestReadGoTestRunRecordsFailureAndStableArtifactHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.jsonl")
	content := "{\"Action\":\"fail\",\"Package\":\"example/pkg\",\"Test\":\"TestBroken\"}\n{\"Action\":\"fail\",\"Package\":\"example/pkg\"}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	run, err := readGoTestRun(path, strings.Repeat("a", 40), "go test -json ./...", started, started.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if run.Passed || len(run.FailedTests) != 1 || run.FailedTests[0] != "example/pkg/TestBroken" || len(run.ArtifactSHA256) != 64 {
		t.Fatalf("failure evidence incomplete: %#v", run)
	}
}

func gitTest(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", root}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeTestFile(t *testing.T, root, path, content string) {
	t.Helper()
	fullPath := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, root, "add", path)
}

func commitAt(t *testing.T, root, timestamp, message string) string {
	t.Helper()
	command := exec.Command("git", "-C", root, "commit", "-q", "-m", message)
	date := timestamp
	command.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, output)
	}
	return gitTest(t, root, "rev-parse", "HEAD")
}
