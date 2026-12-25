// Package riskmodel evaluates an explainable, time-split code-risk baseline.
package riskmodel

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/joet18/signalcasket/internal/repoevidence"
)

const (
	ModelVersion              = "logistic-risk-v1"
	MinLabeledSamples         = repoevidence.MinLabeledSamples
	MinPositiveSamples        = repoevidence.MinPositiveSamples
	MinNegativeSamples        = repoevidence.MinNegativeSamples
	MinLabeledRevisions       = repoevidence.MinLabeledRevisions
	MinimumCalibrationLabels  = 10
	MinimumHoldoutLabels      = 10
	holdoutFraction           = 0.20
	calibrationFraction       = 0.20
	regularization            = 0.10
	calibrationRegularization = 0.01
	trainingEpochs            = 3000
	calibrationEpochs         = 2000
)

var featureNames = []string{
	"log_lines_added",
	"log_lines_deleted",
	"log_prior_file_changes_90d",
	"log_prior_file_churn_90d",
	"prior_confirmed_fixes_365d",
	"prior_test_failures_90d",
}

type DatasetSupport struct {
	LabeledSamples   int `json:"labeled_samples"`
	PositiveSamples  int `json:"positive_samples"`
	NegativeSamples  int `json:"negative_samples"`
	UnknownSamples   int `json:"unknown_samples"`
	LabeledRevisions int `json:"labeled_revisions"`
}

type Thresholds struct {
	MinimumLabeledSamples   int     `json:"minimum_labeled_samples"`
	MinimumPositiveSamples  int     `json:"minimum_positive_samples"`
	MinimumNegativeSamples  int     `json:"minimum_negative_samples"`
	MinimumLabeledRevisions int     `json:"minimum_labeled_revisions"`
	CalibrationFraction     float64 `json:"calibration_fraction"`
	HoldoutFraction         float64 `json:"holdout_fraction"`
}

type Split struct {
	TrainingRevisions    int       `json:"training_revisions"`
	CalibrationRevisions int       `json:"calibration_revisions"`
	HoldoutRevisions     int       `json:"holdout_revisions"`
	TrainingSamples      int       `json:"training_samples"`
	CalibrationSamples   int       `json:"calibration_samples"`
	HoldoutSamples       int       `json:"holdout_samples"`
	TrainingThrough      time.Time `json:"training_through"`
	CalibrationThrough   time.Time `json:"calibration_through"`
	HoldoutFrom          time.Time `json:"holdout_from"`
}

type Report struct {
	SchemaVersion         int             `json:"schema_version"`
	ModelVersion          string          `json:"model_version"`
	Status                string          `json:"status"`
	Reason                string          `json:"reason,omitempty"`
	DatasetRepositoryID   string          `json:"dataset_repository_id"`
	DatasetRef            string          `json:"dataset_ref"`
	DatasetCollectedAt    time.Time       `json:"dataset_collected_at"`
	EvidenceSchemaVersion int             `json:"evidence_schema_version"`
	Support               DatasetSupport  `json:"support"`
	Thresholds            Thresholds      `json:"thresholds"`
	FeatureNames          []string        `json:"feature_names"`
	FeatureWindows        []FeatureWindow `json:"feature_windows"`
	Optimization          Optimization    `json:"optimization"`
	Split                 *Split          `json:"split,omitempty"`
	TrainingPositive      int             `json:"training_positive,omitempty"`
	TrainingNegative      int             `json:"training_negative,omitempty"`
	Calibration           Calibration     `json:"calibration,omitempty"`
	BaseIntercept         float64         `json:"base_intercept,omitempty"`
	CalibratedIntercept   float64         `json:"calibrated_intercept,omitempty"`
	Coefficients          []Coefficient   `json:"coefficients,omitempty"`
	LogisticMetrics       *Metrics        `json:"logistic_holdout_metrics,omitempty"`
	RateBaselineMetrics   *Metrics        `json:"historical_rate_holdout_metrics,omitempty"`
	HoldoutPredictions    []Prediction    `json:"holdout_predictions,omitempty"`
	CandidatePredictions  []Prediction    `json:"candidate_predictions,omitempty"`
}

type FeatureWindow struct {
	Name        string `json:"name"`
	Window      string `json:"window"`
	Description string `json:"description"`
}

type Optimization struct {
	Method           string  `json:"method"`
	LearningRate     float64 `json:"learning_rate"`
	Epochs           int     `json:"epochs"`
	L2Regularization float64 `json:"l2_regularization"`
	Standardization  string  `json:"standardization"`
}

type Calibration struct {
	Method string  `json:"method"`
	Scale  float64 `json:"scale"`
	Offset float64 `json:"offset"`
}

type Coefficient struct {
	Feature                   string  `json:"feature"`
	StandardizedWeight        float64 `json:"standardized_weight"`
	CalibrationAdjustedWeight float64 `json:"calibration_adjusted_weight"`
}

type Metrics struct {
	Samples                  int              `json:"samples"`
	PositiveSamples          int              `json:"positive_samples"`
	NegativeSamples          int              `json:"negative_samples"`
	Threshold                float64          `json:"classification_threshold"`
	Precision                float64          `json:"precision"`
	Recall                   float64          `json:"recall"`
	BrierScore               float64          `json:"brier_score"`
	ExpectedCalibrationError float64          `json:"expected_calibration_error"`
	PredictedPositive        int              `json:"predicted_positive"`
	CalibrationBins          []CalibrationBin `json:"calibration_bins"`
}

type CalibrationBin struct {
	LowerBound       float64 `json:"lower_bound"`
	UpperBound       float64 `json:"upper_bound"`
	Samples          int     `json:"samples"`
	MeanPredicted    float64 `json:"mean_predicted"`
	ObservedPositive float64 `json:"observed_positive_rate"`
}

type Contribution struct {
	Feature           string  `json:"feature"`
	Value             float64 `json:"value"`
	StandardizedValue float64 `json:"standardized_value"`
	LogitContribution float64 `json:"logit_contribution"`
}

type Prediction struct {
	Revision              string         `json:"revision"`
	ParentRevisions       []string       `json:"parent_revisions"`
	Timestamp             time.Time      `json:"timestamp"`
	FilePath              string         `json:"file_path"`
	ActualLabel           string         `json:"actual_label"`
	RiskProbability       float64        `json:"risk_probability"`
	LogitIntercept        float64        `json:"logit_intercept"`
	TrainingSampleSupport int            `json:"training_sample_support"`
	TrainingPositive      int            `json:"training_positive_support"`
	TrainingNegative      int            `json:"training_negative_support"`
	PriorFileChanges      int            `json:"prior_file_changes_90d"`
	PriorConfirmedFixes   int            `json:"prior_confirmed_fixes_365d"`
	PriorTestFailures     int            `json:"prior_test_failures_90d"`
	Contributions         []Contribution `json:"contributions"`
}

type row struct {
	sample   repoevidence.Sample
	features []float64
	label    float64
}

type revisionGroup struct {
	revision  string
	timestamp time.Time
	rows      []row
}

type timedValue struct {
	time  time.Time
	value float64
}

type series struct {
	times  []int64
	prefix []float64
}

type featureHistory struct {
	changes map[string]series
	churn   map[string]series
	fixes   map[string]series
	tests   map[string]series
}

type scaler struct {
	means []float64
	stds  []float64
}

type logisticModel struct {
	intercept float64
	weights   []float64
}

// Evaluate returns a report that explicitly marks thin or unlabeled datasets
// insufficient. Evaluation uses chronological revision groups, never random
// row splits, so files changed in one revision cannot cross split boundaries.
func Evaluate(dataset repoevidence.Dataset) (Report, error) {
	report := Report{
		SchemaVersion: 1, ModelVersion: ModelVersion, Status: "insufficient_data",
		DatasetRepositoryID: dataset.RepositoryID, DatasetRef: dataset.Ref,
		DatasetCollectedAt: dataset.CollectedAt, EvidenceSchemaVersion: dataset.SchemaVersion,
		Thresholds: Thresholds{
			MinimumLabeledSamples: MinLabeledSamples, MinimumPositiveSamples: MinPositiveSamples,
			MinimumNegativeSamples: MinNegativeSamples, MinimumLabeledRevisions: MinLabeledRevisions,
			CalibrationFraction: calibrationFraction, HoldoutFraction: holdoutFraction,
		},
		FeatureNames: append([]string(nil), featureNames...),
		Optimization: Optimization{
			Method: "batch gradient descent logistic regression", LearningRate: 0.08,
			Epochs: trainingEpochs, L2Regularization: regularization,
			Standardization: "z-score using training-period mean and standard deviation",
		},
		FeatureWindows: []FeatureWindow{
			{Name: featureNames[0], Window: "current change", Description: "log(1 + added lines) in this changed file"},
			{Name: featureNames[1], Window: "current change", Description: "log(1 + deleted lines) in this changed file"},
			{Name: featureNames[2], Window: "prior 90 days", Description: "log(1 + prior commits changing this exact path)"},
			{Name: featureNames[3], Window: "prior 90 days", Description: "log(1 + prior added/deleted lines for this exact path)"},
			{Name: featureNames[4], Window: "prior 365 days", Description: "count of prior confirmed bug-fix links touching this exact path"},
			{Name: featureNames[5], Window: "prior 90 days", Description: "failed tests from earlier revisions that changed this exact path"},
		},
	}
	if dataset.SchemaVersion != repoevidence.SchemaVersion {
		return Report{}, fmt.Errorf("unsupported evidence dataset schema %d", dataset.SchemaVersion)
	}
	history := buildFeatureHistory(dataset)
	groups := make(map[string]*revisionGroup)
	candidateRows := make([]row, 0)
	for _, sample := range dataset.Samples {
		switch sample.Label {
		case "positive", "negative":
		default:
			report.Support.UnknownSamples++
			candidateRows = append(candidateRows, row{sample: sample, features: history.features(sample)})
			continue
		}
		label := 0.0
		if sample.Label == "positive" {
			label = 1
			report.Support.PositiveSamples++
		} else {
			report.Support.NegativeSamples++
		}
		report.Support.LabeledSamples++
		group := groups[sample.Revision]
		if group == nil {
			group = &revisionGroup{revision: sample.Revision, timestamp: sample.Timestamp}
			groups[sample.Revision] = group
		} else if sample.Timestamp.Before(group.timestamp) {
			group.timestamp = sample.Timestamp
		}
		group.rows = append(group.rows, row{sample: sample, features: history.features(sample), label: label})
	}
	revisions := make([]revisionGroup, 0, len(groups))
	for _, group := range groups {
		revisions = append(revisions, *group)
	}
	report.Support.LabeledRevisions = len(revisions)
	report.Reason = insufficientReason(report.Support)
	if report.Reason != "" {
		return report, nil
	}
	sort.Slice(revisions, func(i, j int) bool {
		if revisions[i].timestamp.Equal(revisions[j].timestamp) {
			return revisions[i].revision < revisions[j].revision
		}
		return revisions[i].timestamp.Before(revisions[j].timestamp)
	})
	trainingGroups, calibrationGroups, holdoutGroups := splitRevisions(revisions)
	training := flatten(trainingGroups)
	calibrationRows := flatten(calibrationGroups)
	holdout := flatten(holdoutGroups)
	if reason := validateSplit(training, calibrationRows, holdout); reason != "" {
		report.Reason = reason
		return report, nil
	}
	report.Split = summarizeSplit(trainingGroups, calibrationGroups, holdoutGroups, training, calibrationRows, holdout)

	featureScaler := fitScaler(training)
	trainX := transform(training, featureScaler)
	trainY := labels(training)
	model := fitLogistic(trainX, trainY)
	calX := transform(calibrationRows, featureScaler)
	calY := labels(calibrationRows)
	calLogits := logits(model, calX)
	calibration := fitCalibration(calLogits, calY)
	calibration.Method = "platt scaling fit on the chronological calibration split"
	holdoutX := transform(holdout, featureScaler)
	holdoutY := labels(holdout)
	modelProbabilities := probabilities(model, calibration, holdoutX)
	rate := positiveRate(trainY)
	rateProbabilities := make([]float64, len(holdoutY))
	for i := range rateProbabilities {
		rateProbabilities[i] = rate
	}
	report.TrainingPositive = countLabel(trainY, 1)
	report.TrainingNegative = countLabel(trainY, 0)
	report.Calibration = calibration
	report.BaseIntercept = model.intercept
	report.CalibratedIntercept = calibration.Scale*model.intercept + calibration.Offset
	report.Coefficients = coefficients(model, calibration)
	modelMetrics := calculateMetrics(holdoutY, modelProbabilities)
	rateMetrics := calculateMetrics(holdoutY, rateProbabilities)
	report.LogisticMetrics = &modelMetrics
	report.RateBaselineMetrics = &rateMetrics
	report.HoldoutPredictions = make([]Prediction, 0, len(holdout))
	for i, sample := range holdout {
		report.HoldoutPredictions = append(report.HoldoutPredictions, makePrediction(
			sample, holdoutX[i], model, calibration, modelProbabilities[i],
			len(training), report.TrainingPositive, report.TrainingNegative,
		))
	}
	if modelMetrics.BrierScore >= rateMetrics.BrierScore {
		report.Status = "not_better_than_baseline"
		report.Reason = "time-ordered holdout evaluation completed, but logistic Brier score did not beat the historical-rate baseline; candidate scores are suppressed"
		return report, nil
	}
	report.Status = "evaluated"
	report.Reason = "time-ordered holdout Brier score improved over the historical-rate baseline; scores are prioritization signals, not diagnoses"
	report.CandidatePredictions = scoreCandidates(candidateRows, report.Split.CalibrationThrough, featureScaler, model, calibration, len(training), report.TrainingPositive, report.TrainingNegative)
	return report, nil
}

func insufficientReason(support DatasetSupport) string {
	if support.LabeledSamples < MinLabeledSamples {
		return fmt.Sprintf("need at least %d labeled samples; found %d", MinLabeledSamples, support.LabeledSamples)
	}
	if support.PositiveSamples < MinPositiveSamples || support.NegativeSamples < MinNegativeSamples {
		return fmt.Sprintf("need at least %d positive and %d negative labels; found %d positive and %d negative", MinPositiveSamples, MinNegativeSamples, support.PositiveSamples, support.NegativeSamples)
	}
	if support.LabeledRevisions < MinLabeledRevisions {
		return fmt.Sprintf("need labels across at least %d distinct revisions; found %d", MinLabeledRevisions, support.LabeledRevisions)
	}
	return ""
}

func splitRevisions(revisions []revisionGroup) ([]revisionGroup, []revisionGroup, []revisionGroup) {
	holdoutCount := max(2, int(math.Ceil(float64(len(revisions))*holdoutFraction)))
	calibrationCount := max(2, int(math.Ceil(float64(len(revisions))*calibrationFraction)))
	holdoutStart := len(revisions) - holdoutCount
	for holdoutStart > 0 && revisions[holdoutStart-1].timestamp.Equal(revisions[holdoutStart].timestamp) {
		holdoutStart--
	}
	calibrationStart := holdoutStart - calibrationCount
	for calibrationStart > 0 && revisions[calibrationStart-1].timestamp.Equal(revisions[calibrationStart].timestamp) {
		calibrationStart--
	}
	if calibrationStart <= 0 || holdoutStart <= calibrationStart {
		return revisions[:0], revisions[:0], revisions
	}
	return revisions[:calibrationStart], revisions[calibrationStart:holdoutStart], revisions[holdoutStart:]
}

func validateSplit(training, calibrationRows, holdout []row) string {
	if len(training) < 20 {
		return "time split leaves fewer than 20 training samples"
	}
	if len(calibrationRows) < MinimumCalibrationLabels {
		return fmt.Sprintf("time split leaves fewer than %d calibration samples", MinimumCalibrationLabels)
	}
	if len(holdout) < MinimumHoldoutLabels {
		return fmt.Sprintf("time split leaves fewer than %d holdout samples", MinimumHoldoutLabels)
	}
	if countLabel(labels(training), 1) == 0 || countLabel(labels(training), 0) == 0 {
		return "training period must contain both positive and negative labels"
	}
	if countLabel(labels(calibrationRows), 1) < 2 || countLabel(labels(calibrationRows), 0) < 2 {
		return "calibration period must contain at least two examples of each class"
	}
	if countLabel(labels(holdout), 1) == 0 || countLabel(labels(holdout), 0) == 0 {
		return "holdout period must contain both positive and negative labels"
	}
	return ""
}

func summarizeSplit(trainingGroups, calibrationGroups, holdoutGroups []revisionGroup, training, calibrationRows, holdout []row) *Split {
	return &Split{
		TrainingRevisions: len(trainingGroups), CalibrationRevisions: len(calibrationGroups), HoldoutRevisions: len(holdoutGroups),
		TrainingSamples: len(training), CalibrationSamples: len(calibrationRows), HoldoutSamples: len(holdout),
		TrainingThrough:    trainingGroups[len(trainingGroups)-1].timestamp,
		CalibrationThrough: calibrationGroups[len(calibrationGroups)-1].timestamp,
		HoldoutFrom:        holdoutGroups[0].timestamp,
	}
}

func flatten(groups []revisionGroup) []row {
	rows := make([]row, 0)
	for _, group := range groups {
		rows = append(rows, group.rows...)
	}
	return rows
}

func labels(rows []row) []float64 {
	values := make([]float64, len(rows))
	for i, item := range rows {
		values[i] = item.label
	}
	return values
}

func countLabel(values []float64, label float64) int {
	count := 0
	for _, value := range values {
		if value == label {
			count++
		}
	}
	return count
}

func buildFeatureHistory(dataset repoevidence.Dataset) featureHistory {
	changes := make(map[string][]timedValue)
	churn := make(map[string][]timedValue)
	fixes := make(map[string][]timedValue)
	tests := make(map[string][]timedValue)
	commits := make(map[string]repoevidence.Commit, len(dataset.Commits))
	for _, commit := range dataset.Commits {
		commits[commit.Revision] = commit
		for _, file := range commit.Files {
			changes[file.Path] = append(changes[file.Path], timedValue{time: commit.Timestamp, value: 1})
			churn[file.Path] = append(churn[file.Path], timedValue{time: commit.Timestamp, value: float64(file.Added + file.Deleted)})
		}
	}
	seenFix := make(map[string]struct{})
	for _, fix := range dataset.BugFixLinks {
		commit, ok := commits[fix.Revision]
		if !ok {
			continue
		}
		for _, path := range fix.ChangedFiles {
			key := fix.Revision + "\x00" + path
			if _, exists := seenFix[key]; exists {
				continue
			}
			seenFix[key] = struct{}{}
			fixes[path] = append(fixes[path], timedValue{time: commit.Timestamp, value: 1})
		}
	}
	for _, run := range dataset.TestRuns {
		if run.Passed {
			continue
		}
		commit, ok := commits[run.Revision]
		if !ok {
			continue
		}
		failures := len(run.FailedTests)
		if failures == 0 {
			failures = 1
		}
		eventTime := run.FinishedAt
		if !eventTime.After(commit.Timestamp) {
			eventTime = commit.Timestamp
		}
		for _, path := range filePaths(commit.Files) {
			tests[path] = append(tests[path], timedValue{time: eventTime, value: float64(failures)})
		}
	}
	return featureHistory{
		changes: buildSeriesMap(changes), churn: buildSeriesMap(churn),
		fixes: buildSeriesMap(fixes), tests: buildSeriesMap(tests),
	}
}

func filePaths(files []repoevidence.ChangedFile) []string {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, file.Path)
	}
	return paths
}

func buildSeriesMap(values map[string][]timedValue) map[string]series {
	result := make(map[string]series, len(values))
	for path, events := range values {
		sort.Slice(events, func(i, j int) bool { return events[i].time.Before(events[j].time) })
		entry := series{times: make([]int64, len(events)), prefix: make([]float64, len(events)+1)}
		for i, event := range events {
			entry.times[i] = event.time.UnixNano()
			entry.prefix[i+1] = entry.prefix[i] + event.value
		}
		result[path] = entry
	}
	return result
}

func (history featureHistory) features(sample repoevidence.Sample) []float64 {
	timestamp := sample.Timestamp
	changes := history.changes[sample.File.Path].sumWindow(timestamp.Add(-90*24*time.Hour), timestamp)
	priorChurn := history.churn[sample.File.Path].sumWindow(timestamp.Add(-90*24*time.Hour), timestamp)
	priorFixes := history.fixes[sample.File.Path].sumWindow(timestamp.Add(-365*24*time.Hour), timestamp)
	priorFailures := history.tests[sample.File.Path].sumWindow(timestamp.Add(-90*24*time.Hour), timestamp)
	return []float64{
		math.Log1p(float64(sample.File.Added)),
		math.Log1p(float64(sample.File.Deleted)),
		math.Log1p(changes),
		math.Log1p(priorChurn),
		priorFixes,
		priorFailures,
	}
}

func (entry series) sumWindow(start, end time.Time) float64 {
	if len(entry.times) == 0 {
		return 0
	}
	startIndex := sort.Search(len(entry.times), func(i int) bool { return entry.times[i] >= start.UnixNano() })
	endIndex := sort.Search(len(entry.times), func(i int) bool { return entry.times[i] >= end.UnixNano() })
	return entry.prefix[endIndex] - entry.prefix[startIndex]
}

func fitScaler(rows []row) scaler {
	means := make([]float64, len(featureNames))
	stds := make([]float64, len(featureNames))
	for _, item := range rows {
		for j, value := range item.features {
			means[j] += value
		}
	}
	for j := range means {
		means[j] /= float64(len(rows))
	}
	for _, item := range rows {
		for j, value := range item.features {
			difference := value - means[j]
			stds[j] += difference * difference
		}
	}
	for j := range stds {
		stds[j] = math.Sqrt(stds[j] / float64(len(rows)))
		if stds[j] < 1e-9 {
			stds[j] = 1
		}
	}
	return scaler{means: means, stds: stds}
}

func transform(rows []row, scaler scaler) [][]float64 {
	result := make([][]float64, len(rows))
	for i, item := range rows {
		result[i] = make([]float64, len(featureNames))
		for j, value := range item.features {
			result[i][j] = (value - scaler.means[j]) / scaler.stds[j]
		}
	}
	return result
}

func fitLogistic(features [][]float64, labels []float64) logisticModel {
	positiveRate := positiveRate(labels)
	model := logisticModel{intercept: math.Log((positiveRate + 1e-6) / (1 - positiveRate + 1e-6)), weights: make([]float64, len(featureNames))}
	learningRate := 0.08
	for epoch := 0; epoch < trainingEpochs; epoch++ {
		gradientBias := 0.0
		gradientWeights := make([]float64, len(model.weights))
		for i, vector := range features {
			residual := sigmoid(linear(model, vector)) - labels[i]
			gradientBias += residual
			for j, value := range vector {
				gradientWeights[j] += residual * value
			}
		}
		gradientBias /= float64(len(labels))
		model.intercept -= learningRate * gradientBias
		for j := range model.weights {
			gradient := gradientWeights[j]/float64(len(labels)) + regularization*model.weights[j]
			model.weights[j] -= learningRate * gradient
		}
	}
	return model
}

func fitCalibration(logits, labels []float64) Calibration {
	calibration := Calibration{Scale: 1}
	learningRate := 0.02
	for epoch := 0; epoch < calibrationEpochs; epoch++ {
		gradientScale := calibrationRegularization * (calibration.Scale - 1)
		gradientOffset := 0.0
		for i, logit := range logits {
			residual := sigmoid(calibration.Scale*logit+calibration.Offset) - labels[i]
			gradientScale += residual * logit / float64(len(labels))
			gradientOffset += residual / float64(len(labels))
		}
		calibration.Scale -= learningRate * gradientScale
		calibration.Offset -= learningRate * gradientOffset
		calibration.Scale = clamp(calibration.Scale, 0.05, 5)
		calibration.Offset = clamp(calibration.Offset, -5, 5)
	}
	return calibration
}

func probabilities(model logisticModel, calibration Calibration, features [][]float64) []float64 {
	result := make([]float64, len(features))
	for i, vector := range features {
		result[i] = sigmoid(calibration.Scale*linear(model, vector) + calibration.Offset)
	}
	return result
}

func logits(model logisticModel, features [][]float64) []float64 {
	result := make([]float64, len(features))
	for i, vector := range features {
		result[i] = linear(model, vector)
	}
	return result
}

func linear(model logisticModel, features []float64) float64 {
	value := model.intercept
	for i, coefficient := range model.weights {
		value += coefficient * features[i]
	}
	return value
}

func positiveRate(labels []float64) float64 {
	if len(labels) == 0 {
		return 0
	}
	return float64(countLabel(labels, 1)) / float64(len(labels))
}

func calculateMetrics(labels, predicted []float64) Metrics {
	metrics := Metrics{Samples: len(labels), PositiveSamples: countLabel(labels, 1), NegativeSamples: countLabel(labels, 0), Threshold: 0.5, CalibrationBins: make([]CalibrationBin, 10)}
	truePositive, falsePositive, falseNegative := 0, 0, 0
	brierTotal := 0.0
	binCounts := make([]int, 10)
	binPredicted := make([]float64, 10)
	binObserved := make([]float64, 10)
	for i, probability := range predicted {
		probability = clamp(probability, 0, 1)
		actual := labels[i]
		if probability >= metrics.Threshold {
			metrics.PredictedPositive++
			if actual == 1 {
				truePositive++
			} else {
				falsePositive++
			}
		} else if actual == 1 {
			falseNegative++
		}
		difference := probability - actual
		brierTotal += difference * difference
		bin := min(9, int(probability*10))
		binCounts[bin]++
		binPredicted[bin] += probability
		binObserved[bin] += actual
	}
	if truePositive+falsePositive > 0 {
		metrics.Precision = float64(truePositive) / float64(truePositive+falsePositive)
	}
	if truePositive+falseNegative > 0 {
		metrics.Recall = float64(truePositive) / float64(truePositive+falseNegative)
	}
	if len(labels) > 0 {
		metrics.BrierScore = brierTotal / float64(len(labels))
	}
	for i, count := range binCounts {
		bin := CalibrationBin{LowerBound: float64(i) / 10, UpperBound: float64(i+1) / 10, Samples: count}
		if count > 0 {
			bin.MeanPredicted = binPredicted[i] / float64(count)
			bin.ObservedPositive = binObserved[i] / float64(count)
			metrics.ExpectedCalibrationError += float64(count) / float64(len(labels)) * math.Abs(bin.MeanPredicted-bin.ObservedPositive)
		}
		metrics.CalibrationBins[i] = bin
	}
	return metrics
}

func coefficients(model logisticModel, calibration Calibration) []Coefficient {
	values := make([]Coefficient, len(featureNames))
	for i, name := range featureNames {
		values[i] = Coefficient{Feature: name, StandardizedWeight: model.weights[i], CalibrationAdjustedWeight: model.weights[i] * calibration.Scale}
	}
	return values
}

func makePrediction(sample row, standardized []float64, model logisticModel, calibration Calibration, probability float64, support, positive, negative int) Prediction {
	prediction := Prediction{
		Revision: sample.sample.Revision, ParentRevisions: append([]string(nil), sample.sample.ParentRevisions...),
		Timestamp: sample.sample.Timestamp, FilePath: sample.sample.File.Path,
		ActualLabel: sample.sample.Label, RiskProbability: probability,
		TrainingSampleSupport: support, TrainingPositive: positive, TrainingNegative: negative,
		PriorFileChanges:    int(math.Round(math.Expm1(sample.features[2]))),
		PriorConfirmedFixes: int(math.Round(sample.features[4])),
		PriorTestFailures:   int(math.Round(sample.features[5])),
		Contributions:       make([]Contribution, 0, len(featureNames)),
	}
	for i, name := range featureNames {
		prediction.Contributions = append(prediction.Contributions, Contribution{
			Feature: name, Value: sample.features[i], StandardizedValue: standardized[i],
			LogitContribution: calibration.Scale * model.weights[i] * standardized[i],
		})
	}
	sort.Slice(prediction.Contributions, func(i, j int) bool {
		left := math.Abs(prediction.Contributions[i].LogitContribution)
		right := math.Abs(prediction.Contributions[j].LogitContribution)
		if left == right {
			return prediction.Contributions[i].Feature < prediction.Contributions[j].Feature
		}
		return left > right
	})
	prediction.LogitIntercept = calibration.Scale*model.intercept + calibration.Offset
	return prediction
}

func scoreCandidates(rows []row, after time.Time, featureScaler scaler, model logisticModel, calibration Calibration, support, positive, negative int) []Prediction {
	candidates := make([]row, 0)
	for _, item := range rows {
		if item.sample.Timestamp.After(after) {
			candidates = append(candidates, item)
		}
	}
	standardized := transform(candidates, featureScaler)
	probabilities := probabilities(model, calibration, standardized)
	predictions := make([]Prediction, 0, len(candidates))
	for i, item := range candidates {
		predictions = append(predictions, makePrediction(item, standardized[i], model, calibration, probabilities[i], support, positive, negative))
	}
	sort.Slice(predictions, func(i, j int) bool {
		if predictions[i].RiskProbability == predictions[j].RiskProbability {
			if predictions[i].FilePath == predictions[j].FilePath {
				return predictions[i].Revision < predictions[j].Revision
			}
			return predictions[i].FilePath < predictions[j].FilePath
		}
		return predictions[i].RiskProbability > predictions[j].RiskProbability
	})
	if len(predictions) > 100 {
		predictions = predictions[:100]
	}
	return predictions
}

func sigmoid(value float64) float64 {
	if value >= 0 {
		return 1 / (1 + math.Exp(-value))
	}
	exp := math.Exp(value)
	return exp / (1 + exp)
}

func clamp(value, lower, upper float64) float64 {
	return math.Max(lower, math.Min(upper, value))
}
