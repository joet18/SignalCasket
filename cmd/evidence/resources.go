package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/joet18/signalcasket/internal/repoevidence"
)

const testCommand = "go test -json -count=1 ./..."

type reviewTemplateRow struct {
	Revision           string   `json:"revision"`
	IssueRef           string   `json:"issue_ref"`
	ConfirmedBy        string   `json:"confirmed_by"`
	ConfirmationMethod string   `json:"confirmation_method"`
	ReviewStatus       string   `json:"review_status"`
	ChangedFiles       []string `json:"changed_files"`
}

type capturedTestManifest struct {
	Revision       string    `json:"revision"`
	Command        string    `json:"command"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
	Artifact       string    `json:"artifact"`
	StderrArtifact string    `json:"stderr_artifact"`
}

// captureTests checks out the exact commit in a disposable worktree, runs its
// Go tests, and writes protected JSON artifacts plus a manifest entry.
func captureTests(args []string) error {
	flags := flag.NewFlagSet("evidence capture-tests", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	repository := flags.String("repo", "", "explicit local Git repository path (required)")
	revision := flags.String("revision", "HEAD", "commit to test")
	outputDir := flags.String("output-dir", "", "local directory for test artifacts and manifest (required)")
	timeout := flags.Duration("timeout", 20*time.Minute, "maximum test-run duration")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if strings.TrimSpace(*repository) == "" || strings.TrimSpace(*outputDir) == "" {
		return errors.New("--repo and --output-dir are required")
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}
	root, err := filepath.Abs(*repository)
	if err != nil {
		return fmt.Errorf("resolve repository: %w", err)
	}
	rootOutput, err := runGit(root, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("resolve Git root: %w", err)
	}
	root = strings.TrimSpace(string(rootOutput))
	resolvedOutput, err := runGit(root, "rev-parse", "--verify", "--end-of-options", *revision+"^{commit}")
	if err != nil {
		return fmt.Errorf("resolve revision %q: %w", *revision, err)
	}
	resolved := strings.TrimSpace(string(resolvedOutput))

	output, err := filepath.Abs(*outputDir)
	if err != nil {
		return fmt.Errorf("resolve output directory: %w", err)
	}
	if err := os.MkdirAll(output, 0o700); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.Chmod(output, 0o700); err != nil {
		return fmt.Errorf("protect output directory: %w", err)
	}

	parent, err := os.MkdirTemp("", "signalcasket-evidence-")
	if err != nil {
		return fmt.Errorf("create temporary worktree parent: %w", err)
	}
	defer os.RemoveAll(parent)
	worktree := filepath.Join(parent, "checkout")
	if _, err := runGit(root, "worktree", "add", "--detach", worktree, resolved); err != nil {
		return fmt.Errorf("create temporary worktree: %w", err)
	}
	defer func() {
		if _, err := runGit(root, "worktree", "remove", "--force", worktree); err != nil {
			fmt.Fprintln(os.Stderr, "warning: remove temporary Git worktree:", err)
		}
	}()

	started := time.Now().UTC()
	stamp := started.Format("20060102T150405.000000000Z")
	shortRevision := resolved
	if len(shortRevision) > 12 {
		shortRevision = shortRevision[:12]
	}
	artifactName := shortRevision + "-" + stamp + ".go-test.jsonl"
	stderrName := shortRevision + "-" + stamp + ".go-test.stderr"
	artifactPath := filepath.Join(output, artifactName)
	stderrPath := filepath.Join(output, stderrName)
	artifact, err := os.OpenFile(artifactPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create test artifact: %w", err)
	}
	stderrArtifact, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = artifact.Close()
		return fmt.Errorf("create test stderr artifact: %w", err)
	}
	runContext, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	command := exec.CommandContext(runContext, "go", "test", "-json", "-count=1", "./...")
	command.Dir = worktree
	command.Stdout = artifact
	command.Stderr = stderrArtifact
	runErr := command.Run()
	finished := time.Now().UTC()
	artifactCloseErr := artifact.Close()
	stderrCloseErr := stderrArtifact.Close()
	if artifactCloseErr != nil {
		return fmt.Errorf("close test artifact: %w", artifactCloseErr)
	}
	if stderrCloseErr != nil {
		return fmt.Errorf("close stderr artifact: %w", stderrCloseErr)
	}
	if runContext.Err() != nil {
		return fmt.Errorf("test run did not complete before timeout; partial artifacts were preserved without a manifest: %w", runContext.Err())
	}
	if runErr != nil {
		var exitError *exec.ExitError
		if !errors.As(runErr, &exitError) {
			return fmt.Errorf("start Go tests: %w", runErr)
		}
	}
	manifest := capturedTestManifest{
		Revision: resolved, Command: testCommand,
		StartedAt: started, FinishedAt: finished,
		Artifact: artifactName, StderrArtifact: stderrName,
	}
	if err := appendManifest(filepath.Join(output, "test-manifest.jsonl"), manifest); err != nil {
		return err
	}
	if runErr == nil {
		fmt.Fprintf(os.Stderr, "captured passing tests for %s; artifacts saved in %s\n", shortRevision, output)
	} else {
		fmt.Fprintf(os.Stderr, "captured failing tests for %s; artifacts saved in %s\n", shortRevision, output)
	}
	return nil
}

func writeReviewTemplate(args []string) error {
	flags := flag.NewFlagSet("evidence review-template", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	repository := flags.String("repo", "", "explicit local Git repository path (required)")
	ref := flags.String("ref", "HEAD", "commit or ref whose history to review")
	outputPath := flags.String("output", "", "JSONL review-template path (required)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if strings.TrimSpace(*repository) == "" || strings.TrimSpace(*outputPath) == "" {
		return errors.New("--repo and --output are required")
	}
	dataset, err := repoevidence.Collect(context.Background(), repoevidence.Options{RepositoryPath: *repository, Ref: *ref})
	if err != nil {
		return err
	}
	path, err := filepath.Abs(*outputPath)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create review directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create review template: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("protect review template: %w", err)
	}
	encoder := json.NewEncoder(file)
	for _, commit := range dataset.Commits {
		if len(commit.Files) == 0 {
			continue
		}
		paths := make([]string, 0, len(commit.Files))
		for _, changed := range commit.Files {
			paths = append(paths, changed.Path)
		}
		if err := encoder.Encode(reviewTemplateRow{
			Revision: commit.Revision, IssueRef: "", ConfirmedBy: "", ConfirmationMethod: "",
			ReviewStatus: "unreviewed", ChangedFiles: paths,
		}); err != nil {
			_ = file.Close()
			return fmt.Errorf("write review template: %w", err)
		}
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close review template: %w", err)
	}
	fmt.Fprintf(os.Stderr, "created unreviewed template at %s; confirm rows manually and copy only verified fixes into bug-fixes.jsonl\n", path)
	return nil
}

func appendManifest(path string, entry capturedTestManifest) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open test manifest: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("protect test manifest: %w", err)
	}
	if err := json.NewEncoder(file).Encode(entry); err != nil {
		_ = file.Close()
		return fmt.Errorf("append test manifest: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync test manifest: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close test manifest: %w", err)
	}
	return nil
}

func runGit(root string, args ...string) ([]byte, error) {
	command := exec.Command("git", append([]string{"-C", root}, args...)...)
	output, err := command.Output()
	if err == nil {
		return output, nil
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exitError.Stderr)))
	}
	return nil, err
}
