package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/config"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

func runAudit(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("audit", flag.ExitOnError)
	traceID := fs.String("trace", "", "Trace ID to audit (e.g. tr_001 or tr_002)")
	traceFile := fs.String("trace-file", "", "Optional standalone trace JSON file to audit")
	policyFile := fs.String("policy", "", "Optional declarative PolicySpec JSON file (e.g. policies/deploy.json)")
	rulesBin := fs.String("rules-bin", "", "Path to compiled agentlens-rules-engine binary")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; empty uses local offline store)")
	storeFile := fs.String("store-file", defaultLocalStorePath, "Local offline store JSON path")
	asJSON := fs.Bool("json", false, "Output AuditResult as JSON")
	failOnBlock := fs.Bool("fail-on-block", false, "Exit non-zero when verdict is BLOCK")
	_ = fs.Parse(args)
	effectiveDSN := resolveDSN(*dsn, cfg.DatabaseURL)

	engine, err := audit.NewRustProcessEngineWithPolicy(*rulesBin, *policyFile)
	if err != nil {
		log.Fatalf("init rust rules engine: %v", err)
	}

	var (
		tr trace.Trace
		st store.Store
	)
	if *traceFile != "" {
		raw, err := os.ReadFile(*traceFile)
		if err != nil {
			log.Fatalf("read trace file %s: %v", *traceFile, err)
		}
		if err := json.Unmarshal(raw, &tr); err != nil {
			log.Fatalf("decode trace file %s: %v", *traceFile, err)
		}
	} else {
		if *traceID == "" {
			log.Fatal("--trace (or --trace-file) is required")
		}
		st = openCLIStore(ctx, effectiveDSN, *storeFile)
		defer st.Close()
		tr, err = st.GetTrace(ctx, *traceID)
		if err != nil {
			log.Fatalf("load trace %s: %v", *traceID, err)
		}
	}

	result, err := engine.Evaluate(ctx, tr)
	if err != nil {
		log.Fatalf("audit evaluation failed: %v", err)
	}

	// Persist verdict & first_deviation_step back into store when auditing a stored trace.
	if st != nil {
		var devStep *int
		if result.FirstDeviation != nil {
			s := result.FirstDeviation.Step
			devStep = &s
		}
		if err := st.UpdateTraceStatus(ctx, tr.TraceID, tr.Status, result.Verdict, devStep); err != nil {
			log.Printf("warning: failed to persist audit verdict: %v", err)
		}
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(result)
	} else {
		fmt.Printf("audit trace_id=%s verdict=%s evaluated_steps=%d\n",
			result.TraceID, result.Verdict, result.EvaluatedSteps)
		if result.FirstDeviation != nil {
			d := result.FirstDeviation
			fmt.Printf("  first_deviation.step   = %d\n", d.Step)
			fmt.Printf("  first_deviation.policy = %s (%s)\n", d.PolicyID, d.DeviationType)
			fmt.Printf("  first_deviation.tool   = %s [%s]\n", d.ToolName, d.SpanType)
			fmt.Printf("  summary                = %s\n", d.Summary)
			if chain, ok := d.Evidence["causal_chain"].([]any); ok && len(chain) > 0 {
				fmt.Println("  evidence.causal_chain:")
				for _, item := range chain {
					fmt.Printf("    - %v\n", item)
				}
			}
		}
	}

	if *failOnBlock && result.Verdict == "BLOCK" {
		os.Exit(2)
	}
}
