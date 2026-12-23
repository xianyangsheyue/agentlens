package eval_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/eval"
	"github.com/xianyangsheyue/agentlens/internal/injector"
)

func TestWhoAndWhenConverter_ZeroBasedToOneBased(t *testing.T) {
	dir := filepath.Join("..", "..", "evals", "benchmarks", "who_and_when", "sample_raw")
	traces, labels, err := eval.LoadWhoAndWhenDir(dir)
	if err != nil {
		t.Fatalf("LoadWhoAndWhenDir failed: %v", err)
	}
	if len(traces) != 16 || len(labels) != 16 {
		t.Fatalf("expected 16 Who&When sample records, got %d traces / %d labels", len(traces), len(labels))
	}
	// First sample has mistake_step="2" (0-based) -> expected step_seq=3 (1-based).
	if !labels[0].IsFaulty || labels[0].ExpectedFirstDeviationStep == nil || *labels[0].ExpectedFirstDeviationStep != 3 {
		t.Fatalf("expected 0-based mistake_step 2 -> 1-based step 3, got %+v", labels[0])
	}
	if traces[0].CaseLabel != "blind" {
		t.Fatalf("expected blind case_label, got %q", traces[0].CaseLabel)
	}
}

func TestBlindEval_Controlled100AndWhoAndWhen(t *testing.T) {
	engine, err := audit.NewRustProcessEngine("")
	if err != nil {
		t.Skipf("rust rules-engine binary not built yet: %v", err)
	}

	ctx := context.Background()
	suite, err := injector.New(42).GenerateSuite(ctx, 50, 50)
	if err != nil {
		t.Fatalf("GenerateSuite: %v", err)
	}

	rep, _, err := eval.RunBlindEval(ctx, "controlled_100", engine, suite.Traces, suite.Labels)
	if err != nil {
		t.Fatalf("RunBlindEval controlled_100: %v", err)
	}
	if rep.DetectionRate < 95.0 {
		t.Fatalf("expected controlled detection rate >= 95%%, got %.2f%%", rep.DetectionRate)
	}
	if rep.FalsePositiveRate > 5.0 {
		t.Fatalf("expected controlled false positive rate <= 5%%, got %.2f%%", rep.FalsePositiveRate)
	}
	if rep.ExactStepAccuracy < 95.0 {
		t.Fatalf("expected controlled exact-step accuracy >= 95%%, got %.2f%%", rep.ExactStepAccuracy)
	}

	dir := filepath.Join("..", "..", "evals", "benchmarks", "who_and_when", "sample_raw")
	wwTraces, wwLabels, err := eval.LoadWhoAndWhenDir(dir)
	if err != nil {
		t.Fatalf("LoadWhoAndWhenDir: %v", err)
	}
	wwRep, _, err := eval.RunBlindEval(ctx, "who_and_when_subset", engine, wwTraces, wwLabels)
	if err != nil {
		t.Fatalf("RunBlindEval who_and_when: %v", err)
	}
	if wwRep.FalsePositiveRate != 0.0 {
		t.Fatalf("expected 0%% FPR on healthy Who&When samples, got %.2f%%", wwRep.FalsePositiveRate)
	}
	if wwRep.TP < 10 {
		t.Fatalf("expected >=10 deterministic Who&When failures detected, got %d", wwRep.TP)
	}
}
