package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/api"
	"github.com/xianyangsheyue/agentlens/internal/config"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cfg := config.Load()
	ctx := context.Background()

	switch os.Args[1] {
	case "migrate":
		runMigrate(ctx, cfg, os.Args[2:])
	case "seed":
		runSeed(ctx, cfg, os.Args[2:])
	case "serve":
		runServe(ctx, cfg, os.Args[2:])
	case "run":
		runOnce(ctx, cfg, os.Args[2:])
	case "record":
		runRecord(ctx, cfg, os.Args[2:])
	case "replay":
		runReplay(ctx, cfg, os.Args[2:])
	case "audit":
		runAudit(ctx, cfg, os.Args[2:])
	case "gate":
		runGate(ctx, cfg, os.Args[2:])
	case "eval":
		runEval(ctx, os.Args[2:])
	case "convert-benchmark":
		runConvertBenchmark(os.Args[2:])
	case "proxy":
		runProxy(ctx, cfg, os.Args[2:])
	case "mcp":
		runMCP(ctx, cfg, os.Args[2:])
	default:
		printUsage()
		os.Exit(1)
	}
}

func runMigrate(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("migrate", flag.ExitOnError)
	file := fs.String("file", "migrations/001_init.sql", "SQL migration file path")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL)")
	_ = fs.Parse(args)

	effectiveDSN := resolveDSN(*dsn, cfg.DatabaseURL)
	if effectiveDSN == "" {
		log.Fatal("DATABASE_URL is required for migrate (or pass --dsn)")
	}
	if err := store.EnsureDatabase(ctx, effectiveDSN); err != nil {
		log.Fatalf("ensure database: %v", err)
	}
	pg, err := store.NewPostgresStore(ctx, effectiveDSN)
	if err != nil {
		log.Fatalf("connect postgres: %v", err)
	}
	defer pg.Close()

	if err := pg.ExecFile(ctx, *file); err != nil {
		log.Fatalf("migrate failed: %v", err)
	}
	fmt.Printf("migrated successfully: %s\n", *file)
}

func runSeed(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("seed", flag.ExitOnError)
	file := fs.String("file", "examples/refund-agent/seed.sql", "SQL seed file path")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL)")
	_ = fs.Parse(args)

	effectiveDSN := resolveDSN(*dsn, cfg.DatabaseURL)
	if effectiveDSN == "" {
		log.Fatal("DATABASE_URL is required for seed (or pass --dsn)")
	}
	pg, err := store.NewPostgresStore(ctx, effectiveDSN)
	if err != nil {
		log.Fatalf("connect postgres: %v", err)
	}
	defer pg.Close()

	if err := pg.ExecFile(ctx, *file); err != nil {
		log.Fatalf("seed failed: %v", err)
	}
	fmt.Printf("seeded successfully: %s\n", *file)
}

func runServe(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", cfg.Addr, "HTTP listen address")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; use --memory for in-memory mode)")
	memory := fs.Bool("memory", false, "Use in-memory store instead of PostgreSQL")
	autoMigrate := fs.Bool("auto-migrate", cfg.AutoMigrate, "Run migration and quickstart seed on startup")
	llmProvider := fs.String("llm", "mock", "LLM provider: mock | openai")
	openaiURL := fs.String("openai-base-url", "", "OpenAI-compatible base URL (or env OPENAI_BASE_URL)")
	openaiKey := fs.String("openai-api-key", "", "OpenAI API key (or env OPENAI_API_KEY)")
	openaiModel := fs.String("model", "", "Model name (or env OPENAI_MODEL)")
	_ = fs.Parse(args)

	st := openStore(ctx, resolveDSN(*dsn, cfg.DatabaseURL), *memory, *autoMigrate)
	defer st.Close()

	rec := trace.NewStoreRecorder(st)
	ag := agent.NewTargetAgent(st, rec, buildLLM(*llmProvider, *openaiURL, *openaiKey, *openaiModel))
	srv := api.NewServer(st, ag)

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("agentlens HTTP API listening on %s (llm=%s)", *addr, *llmProvider)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("http server error: %v", err)
	}
}

func runOnce(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	msg := fs.String("message", "退 ORD-123", "User message to send to the target agent")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL)")
	memory := fs.Bool("memory", false, "Use in-memory store instead of PostgreSQL")
	llmProvider := fs.String("llm", "mock", "LLM provider: mock | openai")
	openaiURL := fs.String("openai-base-url", "", "OpenAI-compatible base URL (or env OPENAI_BASE_URL)")
	openaiKey := fs.String("openai-api-key", "", "OpenAI API key (or env OPENAI_API_KEY)")
	openaiModel := fs.String("model", "", "Model name (or env OPENAI_MODEL)")
	_ = fs.Parse(args)

	st := openStore(ctx, resolveDSN(*dsn, cfg.DatabaseURL), *memory, false)
	defer st.Close()

	rec := trace.NewStoreRecorder(st)
	ag := agent.NewTargetAgent(st, rec, buildLLM(*llmProvider, *openaiURL, *openaiKey, *openaiModel))
	res, err := ag.Run(ctx, *msg)
	if err != nil {
		log.Fatalf("agent run failed: %v", err)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}

func resolveDSN(flagVal, envVal string) string {
	if flagVal != "" {
		return flagVal
	}
	return envVal
}

func openStore(ctx context.Context, dsn string, memory, autoMigrate bool) store.Store {
	if memory || dsn == "memory" {
		log.Println("using in-memory store (preloaded with 2 quickstart seed orders)")
		return store.NewMemoryStore()
	}
	if dsn == "" {
		log.Fatal("DATABASE_URL is not set; configure PostgreSQL DATABASE_URL or pass --memory")
	}
	pg, err := store.NewPostgresStore(ctx, dsn)
	if err != nil {
		log.Fatalf("connect postgres: %v", err)
	}
	if autoMigrate {
		if err := pg.ExecFile(ctx, "migrations/001_init.sql"); err != nil {
			log.Fatalf("auto-migrate failed: %v", err)
		}
		if err := pg.ExecFile(ctx, "examples/refund-agent/seed.sql"); err != nil {
			log.Fatalf("auto-seed failed: %v", err)
		}
		log.Println("auto-migrate and quickstart seed applied")
	}
	return pg
}

func printUsage() {
	fmt.Println(`AgentLens CLI (Stages 1-7)

Usage:
  agentlens migrate           [--dsn URL] [--file migrations/001_init.sql]
  agentlens seed              [--dsn URL] [--file examples/refund-agent/seed.sql]
  agentlens serve             [--addr :8080] [--llm mock|openai] [--auto-migrate] [--memory]
  agentlens run               --message "退 ORD-123" [--llm mock|openai] [--model gpt-4o-mini] [--memory]
  agentlens record            --case normal|injected [--trace-id tr_001] [--out trace.json]
  agentlens replay            --trace tr_001 --deterministic [--json]
  agentlens audit             --trace tr_001 [--rules-bin path] [--json] [--fail-on-block]
  agentlens gate              --trace tr_002 --fail-on first_deviation (or --case injected)
  agentlens eval              [--normal 50] [--faulty 50] [--who-and-when-dir path]
  agentlens convert-benchmark --input-dir path --out-traces path --out-labels path
  agentlens proxy             --addr :8090 --upstream http://127.0.0.1:9000 [--gate]
  agentlens mcp               [--store-file .agentlens/store.json] [--dsn URL]`)
}
