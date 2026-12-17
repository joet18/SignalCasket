package riskmodel

import (
	"testing"
	"time"

	"github.com/joet18/signalcasket/internal/repoevidence"
)

func TestEvaluateKeepsUnlabeledDatasetInsufficient(t *testing.T) {
	dataset := makeSyntheticDataset()
	for i := range dataset.Samples {
		dataset.Samples[i].Label = "unknown"
	}
	report, err := Evaluate(dataset)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "insufficient_data" || report.Support.LabeledSamples != 0 || report.Support.UnknownSamples != len(dataset.Samples) {
		t.Fatalf("unlabeled data received a score: %#v", report)
	}
	if report.LogisticMetrics != nil || len(report.HoldoutPredictions) != 0 {
		t.Fatalf("insufficient-data report contains model output: %#v", report)
	}
}

func TestEvaluateUsesChronologicalRevisionSplitAndReportsExplanations(t *testing.T) {
	report, err := Evaluate(makeSyntheticDataset())
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "evaluated" {
		t.Fatalf("Evaluate() status=%s reason=%s", report.Status, report.Reason)
	}
	if report.Split.TrainingThrough.After(report.Split.CalibrationThrough) || !report.Split.HoldoutFrom.After(report.Split.CalibrationThrough) {
		t.Fatalf("data split is not chronological: %#v", report.Split)
	}
	if report.LogisticMetrics.Samples != report.Split.HoldoutSamples || report.RateBaselineMetrics.Samples != report.Split.HoldoutSamples {
		t.Fatalf("holdout metrics have inconsistent support: logistic=%#v baseline=%#v split=%#v", report.LogisticMetrics, report.RateBaselineMetrics, report.Split)
	}
	if len(report.HoldoutPredictions) != report.Split.HoldoutSamples || len(report.HoldoutPredictions[0].Contributions) != len(featureNames) {
		t.Fatalf("holdout explanations missing: %#v", report.HoldoutPredictions)
	}
	if len(report.CandidatePredictions) != 1 || report.CandidatePredictions[0].ActualLabel != "unknown" || report.CandidatePredictions[0].TrainingSampleSupport != report.Split.TrainingSamples {
		t.Fatalf("unlabeled post-calibration candidate was not scored with support: %#v", report.CandidatePredictions)
	}
	if len(report.LogisticMetrics.CalibrationBins) != 10 || report.Calibration.Scale <= 0 {
		t.Fatalf("calibration report incomplete: %#v", report)
	}
}

func TestCandidateScoresSuppressedWhenLogisticDoesNotBeatRateBaseline(t *testing.T) {
	dataset := makeSyntheticDataset()
	for i := range dataset.Samples {
		dataset.Samples[i].File = repoevidence.ChangedFile{Path: "pkg/shared.go", Added: 1}
	}
	for i := range dataset.Commits {
		dataset.Commits[i].Files = []repoevidence.ChangedFile{{Path: "pkg/shared.go", Added: 1}}
	}
	report, err := Evaluate(dataset)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "not_better_than_baseline" || len(report.CandidatePredictions) != 0 {
		t.Fatalf("candidate scores were not suppressed: status=%s reason=%s", report.Status, report.Reason)
	}
}

func TestFeaturesUseOnlyEvidenceBeforeSampleTimestamp(t *testing.T) {
	day := func(value int) time.Time { return time.Date(2024, 1, value, 0, 0, 0, 0, time.UTC) }
	sample := repoevidence.Sample{Timestamp: day(20), File: repoevidence.ChangedFile{Path: "pkg/file.go", Added: 3}}
	dataset := repoevidence.Dataset{
		Commits: []repoevidence.Commit{
			{Revision: "past", Timestamp: day(10), Files: []repoevidence.ChangedFile{{Path: "pkg/file.go", Added: 5}}},
			{Revision: "future", Timestamp: day(21), Files: []repoevidence.ChangedFile{{Path: "pkg/file.go", Added: 1}}},
		},
		BugFixLinks: []repoevidence.BugFixLink{{Revision: "future", ChangedFiles: []string{"pkg/file.go"}}},
		TestRuns:    []repoevidence.TestRun{{Revision: "future", FinishedAt: day(22), FailedTests: []string{"pkg/Test"}}},
	}
	features := buildFeatureHistory(dataset).features(sample)
	if features[2] <= 0 || features[3] <= 0 || features[4] != 0 || features[5] != 0 {
		t.Fatalf("features include future evidence or omit past churn: %v", features)
	}
	currentRevision := repoevidence.Sample{Revision: "past", Timestamp: day(10), File: repoevidence.ChangedFile{Path: "pkg/file.go"}}
	currentFeatures := buildFeatureHistory(repoevidence.Dataset{
		Commits:  dataset.Commits,
		TestRuns: []repoevidence.TestRun{{Revision: "past", FinishedAt: day(9), Passed: false, FailedTests: []string{"pkg/Test"}}},
	}).features(currentRevision)
	if currentFeatures[5] != 0 {
		t.Fatalf("same-revision test result leaked into pre-change features: %v", currentFeatures)
	}
}

func TestSplitDoesNotSeparateRevisionsWithEqualTimestamps(t *testing.T) {
	groups := make([]revisionGroup, 0, 24)
	for revision := range 24 {
		groups = append(groups, revisionGroup{revision: string(rune('a' + revision)), timestamp: time.Date(2024, 1, 1+revision/2, 0, 0, 0, 0, time.UTC)})
	}
	training, calibration, holdout := splitRevisions(groups)
	if training[len(training)-1].timestamp.Equal(calibration[0].timestamp) || calibration[len(calibration)-1].timestamp.Equal(holdout[0].timestamp) {
		t.Fatalf("equal-time revisions crossed a split: train=%#v calibration=%#v holdout=%#v", training, calibration, holdout)
	}
}

func makeSyntheticDataset() repoevidence.Dataset {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	dataset := repoevidence.Dataset{SchemaVersion: repoevidence.SchemaVersion, RepositoryID: "repo_test"}
	for revision := range 30 {
		revisionTime := base.AddDate(0, 0, revision)
		revisionID := "revision-" + string(rune('a'+revision))
		files := []repoevidence.ChangedFile{
			{Path: "pkg/risky.go", Added: int64(10 + revision%3), Deleted: int64(revision % 2)},
			{Path: "pkg/steady.go", Added: 1},
		}
		dataset.Commits = append(dataset.Commits, repoevidence.Commit{Revision: revisionID, Timestamp: revisionTime, Files: files})
		dataset.Samples = append(dataset.Samples,
			repoevidence.Sample{Revision: revisionID, Timestamp: revisionTime, File: files[0], Label: "positive"},
			repoevidence.Sample{Revision: revisionID, Timestamp: revisionTime, File: files[1], Label: "negative"},
		)
	}
	lastTime := base.AddDate(0, 0, 31)
	dataset.Commits = append(dataset.Commits, repoevidence.Commit{Revision: "unlabeled-current", Timestamp: lastTime, Files: []repoevidence.ChangedFile{{Path: "pkg/new.go", Added: 2}}})
	dataset.Samples = append(dataset.Samples, repoevidence.Sample{Revision: "unlabeled-current", Timestamp: lastTime, File: repoevidence.ChangedFile{Path: "pkg/new.go", Added: 2}, Label: "unknown"})
	return dataset
}
