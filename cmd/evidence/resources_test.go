package main

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWriteReviewTemplateNeverCreatesConfirmedLabels(t *testing.T) {
	root := t.TempDir()
	runGitTest(t, root, "init", "-q")
	runGitTest(t, root, "config", "user.name", "Template Test")
	runGitTest(t, root, "config", "user.email", "template@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "file.go"), []byte("package sample\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "add", "file.go")
	runGitTest(t, root, "commit", "-q", "-m", "fix: likely bug")
	output := filepath.Join(t.TempDir(), "review.jsonl")
	if err := writeReviewTemplate([]string{"--repo", root, "--output", output}); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(output)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		t.Fatalf("review template has no row: %v", scanner.Err())
	}
	var row reviewTemplateRow
	if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.ReviewStatus != "unreviewed" || row.IssueRef != "" || row.ConfirmedBy != "" || row.ConfirmationMethod != "" {
		t.Fatalf("template inferred trusted evidence: %#v", row)
	}
	if len(row.ChangedFiles) != 1 || row.ChangedFiles[0] != "file.go" {
		t.Fatalf("template missing commit file context: %#v", row)
	}
}

func runGitTest(t *testing.T, root string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", root}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}
