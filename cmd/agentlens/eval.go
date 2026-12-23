package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/eval"
	"github.com/xianyangsheyue/agentlens/internal/injector"
)

func runEval(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("eval", flag.ExitOnError)
	normalCount := fs.Int("normal", 50, "Number of healthy normal traces to generate")
	faultyCount := fs.Int("faulty", 50, "Number of fault-injected traces to generate (4 classes)")
	seed := fs.Int64("seed", 42, "Deterministic random seed for corpus generation")
	datasetDir := fs.String("dataset-dir", "evals/datasets/controlled_100", "Directory to save generated blind traces and hidden labels")
	whoAndWhenDir := fs.String("who-and-when-dir", "evals/benchmarks/who_and_when/sample_raw", "Directory of Who&When raw JSON files")
	reportOut := fs.String("report", "evals/results/latest_eval.json", "Path to write structured JSON evaluation report")
	rulesBin := fs.String("rules-bin", "", "Optional path to compiled agentlens-rules-engine binary")
	_ = fs.Parse(args)

	engine, err := audit.NewRustProcessEngine(*rulesBin)
	if err != nil {
		log.Fatalf("init rust rules engine: %v", err)
	}

	// 1. Controlled fault injection suite (50 normal + 50 injected across 4 fault classes).
	inj := injector.New(*seed)
	suite, err := inj.GenerateSuite(ctx, *normalCount, *faultyCount)
	if err != nil {
		log.Fatalf("generate controlled eval suite: %v", err)
	}

	if err := writeJSONFile(filepath.Join(*datasetDir, "traces.json"), suite.Traces); err != nil {
		log.Fatalf("write blind traces: %v", err)
	}
	if err := writeJSONFile(filepath.Join(*datasetDir, "labels_hidden.json"), suite.Labels); err != nil {
		log.Fatalf("write hidden labels: %v", err)
	}

	controlledReport, _, err := eval.RunBlindEval(ctx, "controlled_fault_injection_100", engine, suite.Traces, suite.Labels)
	if err != nil {
		log.Fatalf("evaluate controlled suite: %v", err)
	}

	// 2. Public benchmark subset (Who&When schema conversion + blind audit).
	var wwReport *eval.SuiteReport
	if *whoAndWhenDir != "" {
		if _, statErr := os.Stat(*whoAndWhenDir); statErr == nil {
			wwTraces, wwLabels, err := eval.LoadWhoAndWhenDir(*whoAndWhenDir)
			if err != nil {
				log.Fatalf("load Who&When benchmark dir %s: %v", *whoAndWhenDir, err)
			}
			if len(wwTraces) > 0 {
				convDir := filepath.Join(filepath.Dir(*whoAndWhenDir), "converted")
				_ = writeJSONFile(filepath.Join(convDir, "traces.json"), wwTraces)
				_ = writeJSONFile(filepath.Join(convDir, "labels_hidden.json"), wwLabels)

				rep, _, err := eval.RunBlindEval(ctx, "who_and_when_subset", engine, wwTraces, wwLabels)
				if err != nil {
					log.Fatalf("evaluate Who&When subset: %v", err)
				}
				wwReport = &rep
			}
		}
	}

	fullReport := map[string]any{
		"controlled_suite": controlledReport,
		"who_and_when":     wwReport,
	}
	if *reportOut != "" {
		if err := writeJSONFile(*reportOut, fullReport); err != nil {
			log.Fatalf("write eval report: %v", err)
		}
	}

	printSuiteTable(controlledReport)
	if wwReport != nil {
		fmt.Println()
		printSuiteTable(*wwReport)
	}
}

func runConvertBenchmark(args []string) {
	fs := flag.NewFlagSet("convert-benchmark", flag.ExitOnError)
	inputDir := fs.String("input-dir", "evals/benchmarks/who_and_when/sample_raw", "Input Who&When raw JSON directory")
	outTraces := fs.String("out-traces", "evals/benchmarks/who_and_when/converted/traces.json", "Output blind traces JSON path")
	outLabels := fs.String("out-labels", "evals/benchmarks/who_and_when/converted/labels_hidden.json", "Output hidden labels JSON path")
	_ = fs.Parse(args)

	traces, labels, err := eval.LoadWhoAndWhenDir(*inputDir)
	if err != nil {
		log.Fatalf("convert Who&When failed: %v", err)
	}
	if err := writeJSONFile(*outTraces, traces); err != nil {
		log.Fatalf("write traces: %v", err)
	}
	if err := writeJSONFile(*outLabels, labels); err != nil {
		log.Fatalf("write labels: %v", err)
	}
	fmt.Printf("converted %d Who&When traces -> %s (labels -> %s)\n", len(traces), *outTraces, *outLabels)
}

func printSuiteTable(r eval.SuiteReport) {
	fmt.Printf("=== Evaluation Report: %s (N=%d: %d normal + %d faulty, %dms) ===\n",
		r.SuiteName, r.TotalTraces, r.NormalCount, r.FaultyCount, r.ElapsedMs)
	fmt.Printf("检出率 (Detection Rate)    : %.1f%% (%d/%d)\n", r.DetectionRate, r.TP, r.FaultyCount)
	fmt.Printf("误报率 (False Positive)    : %.1f%% (%d/%d)\n", r.FalsePositiveRate, r.FP, r.NormalCount)
	fmt.Printf("Exact-step 定位准确率      : %.1f%% (%d/%d)\n", r.ExactStepAccuracy, r.ExactStepMatches, r.FaultyCount)
	if len(r.ByFaultType) > 0 {
		fmt.Println("分类明细:")
		for _, c := range r.ByFaultType {
			fmt.Printf("  %-26s total=%-3d detected=%-3d (%.1f%%) exact_step=%-3d (%.1f%%)\n",
				c.FaultType, c.Total, c.Detected, c.DetectionRate, c.ExactStepMatches, c.ExactStepRate)
		}
	}
}

func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}
