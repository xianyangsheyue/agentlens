package eval

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/injector"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// ClassMetrics summarizes detection and exact-step localization for one fault category.
type ClassMetrics struct {
	FaultType        string  `json:"fault_type"`
	Total            int     `json:"total"`
	Detected         int     `json:"detected"`
	ExactStepMatches int     `json:"exact_step_matches"`
	DetectionRate    float64 `json:"detection_rate"`
	ExactStepRate    float64 `json:"exact_step_rate"`
}

// SuiteReport holds blind evaluation metrics computed against hidden ground-truth labels.
type SuiteReport struct {
	SuiteName           string         `json:"suite_name"`
	TotalTraces         int            `json:"total_traces"`
	NormalCount         int            `json:"normal_count"`
	FaultyCount         int            `json:"faulty_count"`
	TP                  int            `json:"tp"`
	FN                  int            `json:"fn"`
	FP                  int            `json:"fp"`
	TN                  int            `json:"tn"`
	ExactStepMatches    int            `json:"exact_step_matches"`
	DetectionRate       float64        `json:"detection_rate"`
	FalsePositiveRate   float64        `json:"false_positive_rate"`
	ExactStepAccuracy   float64        `json:"exact_step_accuracy"`
	ExactStepOnDetected float64        `json:"exact_step_on_detected"`
	ElapsedMs           int64          `json:"elapsed_ms"`
	ByFaultType         []ClassMetrics `json:"by_fault_type"`
}

// RunBlindEval sends label-free traces to the Rust rules engine in batch and scores
// predictions strictly against hidden labels.
func RunBlindEval(
	ctx context.Context,
	suiteName string,
	engine audit.Engine,
	traces []trace.Trace,
	labels []injector.GroundTruthLabel,
) (SuiteReport, []audit.AuditResult, error) {
	if len(traces) != len(labels) {
		return SuiteReport{}, nil, fmt.Errorf("traces/labels length mismatch: %d vs %d", len(traces), len(labels))
	}

	// Defensive copy ensuring no label or case metadata leaks into engine input.
	blindTraces := make([]trace.Trace, len(traces))
	for i, tr := range traces {
		tr.CaseLabel = ""
		tr.Verdict = ""
		tr.FirstDeviationStep = nil
		blindTraces[i] = tr
	}

	start := time.Now()
	results, err := engine.EvaluateBatch(ctx, blindTraces)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		return SuiteReport{}, nil, fmt.Errorf("batch evaluate %s: %w", suiteName, err)
	}
	if len(results) != len(labels) {
		return SuiteReport{}, nil, fmt.Errorf("audit result count mismatch: got %d, want %d", len(results), len(labels))
	}

	rep := SuiteReport{
		SuiteName:   suiteName,
		TotalTraces: len(labels),
		ElapsedMs:   elapsed,
	}

	byClass := make(map[string]*ClassMetrics)

	for i, lbl := range labels {
		res := results[i]
		predictedFaulty := res.Verdict == "BLOCK"

		if lbl.IsFaulty {
			rep.FaultyCount++
			key := string(lbl.FaultType)
			cm, ok := byClass[key]
			if !ok {
				cm = &ClassMetrics{FaultType: key}
				byClass[key] = cm
			}
			cm.Total++

			if predictedFaulty {
				rep.TP++
				cm.Detected++
				if lbl.ExpectedFirstDeviationStep != nil && res.FirstDeviation != nil &&
					res.FirstDeviation.Step == *lbl.ExpectedFirstDeviationStep {
					rep.ExactStepMatches++
					cm.ExactStepMatches++
				}
			} else {
				rep.FN++
			}
		} else {
			rep.NormalCount++
			if predictedFaulty {
				rep.FP++
			} else {
				rep.TN++
			}
		}
	}

	if rep.FaultyCount > 0 {
		rep.DetectionRate = float64(rep.TP) / float64(rep.FaultyCount) * 100.0
		rep.ExactStepAccuracy = float64(rep.ExactStepMatches) / float64(rep.FaultyCount) * 100.0
	}
	if rep.NormalCount > 0 {
		rep.FalsePositiveRate = float64(rep.FP) / float64(rep.NormalCount) * 100.0
	}
	if rep.TP > 0 {
		rep.ExactStepOnDetected = float64(rep.ExactStepMatches) / float64(rep.TP) * 100.0
	}

	keys := make([]string, 0, len(byClass))
	for k := range byClass {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		cm := byClass[k]
		if cm.Total > 0 {
			cm.DetectionRate = float64(cm.Detected) / float64(cm.Total) * 100.0
			cm.ExactStepRate = float64(cm.ExactStepMatches) / float64(cm.Total) * 100.0
		}
		rep.ByFaultType = append(rep.ByFaultType, *cm)
	}

	return rep, results, nil
}
