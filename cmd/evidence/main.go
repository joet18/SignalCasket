package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/joet18/signalcasket/internal/repoevidence"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "evidence:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "capture-tests":
			return captureTests(args[1:])
		case "review-template":
			return writeReviewTemplate(args[1:])
		}
	}
	flags := flag.NewFlagSet("evidence", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: evidence [import flags] | evidence capture-tests [flags] | evidence review-template [flags]")
		fmt.Fprintln(os.Stderr, "Commands: capture-tests runs Go tests at a detached commit; review-template creates an unreviewed bug-fix review queue.")
		flags.PrintDefaults()
	}
	repository := flags.String("repo", "", "explicit local Git repository path (required)")
	ref := flags.String("ref", "HEAD", "commit or ref whose reachable history to collect")
	output := flags.String("output", "-", "dataset output path, or - for stdout")
	bugFixes := flags.String("bug-fixes", "", "JSONL file containing manually confirmed bug-fix links")
	testManifest := flags.String("test-manifest", "", "JSONL manifest for one or more go test -json artifacts")
	coverageThrough := flags.String("coverage-complete-through", "", "RFC3339 date through which bug-fix links are known complete; permits negative labels")
	unchangedThrough := flags.String("unchanged-path-coverage-through", "", "RFC3339 observation date for negative labels on paths with no later Git changes")
	horizon := flags.Int("label-horizon-days", repoevidence.DefaultHorizonDays, "follow-up period used to match confirmed bug fixes")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments; use --repo and named flags")
	}
	if strings.TrimSpace(*repository) == "" {
		return errors.New("--repo is required; the importer only reads the specified local repository")
	}
	var coveragePointer *time.Time
	if *coverageThrough != "" {
		coverageAt, err := time.Parse(time.RFC3339, *coverageThrough)
		if err != nil {
			return fmt.Errorf("--coverage-complete-through: %w", err)
		}
		coverageAt = coverageAt.UTC()
		coveragePointer = &coverageAt
	}
	var unchangedPointer *time.Time
	if *unchangedThrough != "" {
		coverageAt, err := time.Parse(time.RFC3339, *unchangedThrough)
		if err != nil {
			return fmt.Errorf("--unchanged-path-coverage-through: %w", err)
		}
		coverageAt = coverageAt.UTC()
		unchangedPointer = &coverageAt
	}
	dataset, err := repoevidence.Collect(context.Background(), repoevidence.Options{
		RepositoryPath: *repository, Ref: *ref, BugFixesPath: *bugFixes,
		TestManifestPath:        *testManifest,
		CoverageCompleteThrough: coveragePointer, HorizonDays: *horizon,
		UnchangedPathCoverageThrough: unchangedPointer,
	})
	if err != nil {
		return err
	}
	if *output == "-" {
		return repoevidence.WriteJSON(os.Stdout, dataset)
	}
	file, err := os.OpenFile(*output, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create dataset file: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("set dataset file permissions: %w", err)
	}
	if err := repoevidence.WriteJSON(file, dataset); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close dataset file: %w", err)
	}
	fmt.Fprintf(os.Stderr, "wrote local dataset: %s (%d samples; %d labeled; %s)\n", *output, len(dataset.Samples), dataset.Readiness.LabeledSamples, dataset.Readiness.Status)
	return nil
}
