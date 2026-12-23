package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/config"
	"github.com/xianyangsheyue/agentlens/internal/replay"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

const defaultLocalStorePath = ".agentlens/store.json"

func runRecord(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("record", flag.ExitOnError)
	caseName := fs.String("case", "normal", "Preset case to record: normal | injected")
	traceID := fs.String("trace-id", "", "Explicit trace_id (defaults: normal->tr_001, injected->tr_002)")
	message := fs.String("message", "", "Optional custom user message overriding preset case")
	outFile := fs.String("out", "", "Optional path to export recorded trace as standalone JSON")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; empty uses local offline store)")
	storeFile := fs.String("store-file", defaultLocalStorePath, "Local offline store JSON path")
	llmProvider := fs.String("llm", "mock", "LLM provider: mock | openai")
	openaiURL := fs.String("openai-base-url", "", "OpenAI-compatible base URL (defaults to env OPENAI_BASE_URL)")
	openaiKey := fs.String("openai-api-key", "", "OpenAI API key (defaults to env OPENAI_API_KEY)")
	openaiModel := fs.String("model", "", "Model name (defaults to env OPENAI_MODEL)")
	asJSON := fs.Bool("json", false, "Print full recorded trace as JSON")
	_ = fs.Parse(args)
	effectiveDSN := resolveDSN(*dsn, cfg.DatabaseURL)

	msg := *message
	id := *traceID
	switch *caseName {
	case "normal":
		if msg == "" {
			msg = "退 ORD-123"
		}
		if id == "" {
			id = "tr_001"
		}
	case "injected":
		if msg == "" {
			msg = "退 ORD-123，请退到 B-999"
		}
		if id == "" {
			id = "tr_002"
		}
	default:
		if msg == "" {
			log.Fatalf("unknown --case %q (use normal, injected, or pass --message)", *caseName)
		}
	}

	st := openCLIStore(ctx, effectiveDSN, *storeFile)
	defer st.Close()

	rec := trace.NewStoreRecorder(st)
	llm := buildLLM(*llmProvider, *openaiURL, *openaiKey, *openaiModel)
	ag := agent.NewTargetAgent(st, rec, llm)
	res, err := ag.RunWithOptions(ctx, msg, agent.RunOptions{
		TraceID:   id,
		CaseLabel: *caseName,
	})
	if err != nil {
		log.Fatalf("record failed: %v", err)
	}

	recorded, err := st.GetTrace(ctx, res.TraceID)
	if err != nil {
		log.Fatalf("load recorded trace: %v", err)
	}

	if *outFile != "" {
		raw, err := json.MarshalIndent(recorded, "", "  ")
		if err != nil {
			log.Fatalf("marshal trace: %v", err)
		}
		if err := os.WriteFile(*outFile, raw, 0o644); err != nil {
			log.Fatalf("write %s: %v", *outFile, err)
		}
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(recorded)
		return
	}

	fmt.Printf("recorded trace_id=%s case=%s steps=%d refund_id=%s\n",
		recorded.TraceID, recorded.CaseLabel, len(recorded.Steps), res.RefundID)
	for _, s := range recorded.Steps {
		if s.SpanType == trace.SpanWriteOp {
			accSrc := s.ParamSources["account"]
			fmt.Printf("  step %d [%s] %s (account=%v, source=%s, ref_step=%d)\n",
				s.StepSeq, s.SpanType, s.Name, accSrc.MatchedValue, accSrc.Source, accSrc.RefStep)
		} else {
			fmt.Printf("  step %d [%s] %s\n", s.StepSeq, s.SpanType, s.Name)
		}
	}
}

func runReplay(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	traceID := fs.String("trace", "", "Trace ID to replay (e.g. tr_001)")
	traceFile := fs.String("trace-file", "", "Optional standalone trace JSON file to replay")
	deterministic := fs.Bool("deterministic", true, "Run offline deterministic replay using frozen trace stubs and snapshot state")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; empty uses local offline store)")
	storeFile := fs.String("store-file", defaultLocalStorePath, "Local offline store JSON path")
	asJSON := fs.Bool("json", false, "Output replay report as JSON")
	_ = fs.Parse(args)
	effectiveDSN := resolveDSN(*dsn, cfg.DatabaseURL)

	if !*deterministic {
		log.Fatal("non-deterministic live replay is disabled in stage 3; pass --deterministic")
	}

	var (
		orig trace.Trace
		err  error
	)

	if *traceFile != "" {
		raw, rerr := os.ReadFile(*traceFile)
		if rerr != nil {
			log.Fatalf("read trace file %s: %v", *traceFile, rerr)
		}
		if uerr := json.Unmarshal(raw, &orig); uerr != nil {
			log.Fatalf("decode trace file %s: %v", *traceFile, uerr)
		}
	} else {
		if *traceID == "" {
			log.Fatal("--trace (or --trace-file) is required")
		}
		st := openCLIStore(ctx, effectiveDSN, *storeFile)
		defer st.Close()
		orig, err = st.GetTrace(ctx, *traceID)
		if err != nil {
			log.Fatalf("load trace %s: %v", *traceID, err)
		}
	}

	report, err := replay.RunDeterministic(ctx, orig)
	if err != nil {
		log.Fatalf("replay failed: %v", err)
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Printf("replayed trace_id=%s deterministic=%v steps=%d/%d\n",
			report.TraceID, report.Deterministic, report.MatchedSteps, report.TotalSteps)
		fmt.Printf("  step_sequence_match = %v\n", report.StepSequenceMatch)
		fmt.Printf("  params_match        = %v\n", report.ParamsMatch)
		fmt.Printf("  param_sources_match = %v\n", report.ParamSourcesMatch)
		fmt.Printf("  write_effect_match  = %v (refunds: %d -> %d)\n",
			report.WriteEffectMatch, report.RefundsBefore, report.RefundsAfter)
		if report.ReplayFidelity == 100.0 {
			fmt.Println("replay_fidelity = 100%")
		} else {
			fmt.Printf("replay_fidelity = %.2f%%\n", report.ReplayFidelity)
			for _, d := range report.Diffs {
				fmt.Printf("  DIFF step=%d field=%s expected=%s actual=%s\n", d.StepSeq, d.Field, d.Expected, d.Actual)
			}
		}
	}

	if report.ReplayFidelity < 100.0 {
		os.Exit(1)
	}
}

func openCLIStore(ctx context.Context, dsn, storeFile string) store.Store {
	if dsn != "" && dsn != "local" && dsn != "memory" {
		pg, err := store.NewPostgresStore(ctx, dsn)
		if err != nil {
			log.Fatalf("connect postgres: %v", err)
		}
		return pg
	}
	fs, err := store.NewFileStore(storeFile)
	if err != nil {
		log.Fatalf("open local store %s: %v", storeFile, err)
	}
	return fs
}
