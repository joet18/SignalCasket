package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/joet18/signalcasket/internal/repoevidence"
	"github.com/joet18/signalcasket/internal/riskmodel"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "riskmodel:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("riskmodel", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	datasetPath := flags.String("dataset", "", "local evidence dataset JSON path (required)")
	outputPath := flags.String("output", "-", "evaluation report output path, or - for stdout")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments; use --dataset and named flags")
	}
	if *datasetPath == "" {
		return errors.New("--dataset is required; the evaluator reads only the specified local dataset")
	}
	file, err := os.Open(*datasetPath)
	if err != nil {
		return fmt.Errorf("open evidence dataset: %w", err)
	}
	var dataset repoevidence.Dataset
	err = json.NewDecoder(file).Decode(&dataset)
	closeErr := file.Close()
	if err != nil {
		return fmt.Errorf("decode evidence dataset: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close evidence dataset: %w", closeErr)
	}
	report, err := riskmodel.Evaluate(dataset)
	if err != nil {
		return err
	}
	if *outputPath == "-" {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	}
	output, err := os.OpenFile(*outputPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create evaluation report: %w", err)
	}
	if err := output.Chmod(0o600); err != nil {
		_ = output.Close()
		return fmt.Errorf("set report file permissions: %w", err)
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		_ = output.Close()
		return fmt.Errorf("write evaluation report: %w", err)
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("close evaluation report: %w", err)
	}
	holdoutSamples := 0
	if report.Split != nil {
		holdoutSamples = report.Split.HoldoutSamples
	}
	fmt.Fprintf(os.Stderr, "wrote local evaluation: %s (status=%s; labeled=%d; holdout=%d)\n", *outputPath, report.Status, report.Support.LabeledSamples, holdoutSamples)
	return nil
}
