package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/agentlens/agentlens/internal/agent"
	"github.com/agentlens/agentlens/internal/audit"
	"github.com/agentlens/agentlens/internal/config"
	"github.com/agentlens/agentlens/internal/mcp"
	"github.com/agentlens/agentlens/internal/proxy"
	"github.com/agentlens/agentlens/internal/trace"
)

func runProxy(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	addr := fs.String("addr", ":8090", "HTTP proxy listen address")
	upstream := fs.String("upstream", "http://127.0.0.1:9000", "Upstream tool backend base URL")
	enableGate := fs.Bool("gate", true, "Enable pre-write Rust policy gate before forwarding write_op tools")
	writeTools := fs.String("write-tools", "refund_order", "Comma-separated write_op tool names")
	policyTools := fs.String("policy-tools", "check_refund_policy", "Comma-separated policy_check tool names")
	rulesBin := fs.String("rules-bin", "", "Optional path to compiled agentlens-rules-engine binary")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; empty uses local offline store)")
	storeFile := fs.String("store-file", defaultLocalStorePath, "Local offline store JSON path")
	_ = fs.Parse(args)

	st := openCLIStore(ctx, resolveDSN(*dsn, cfg.DatabaseURL), *storeFile)
	defer st.Close()

	var engine audit.Engine
	if *enableGate {
		var err error
		engine, err = audit.NewRustProcessEngine(*rulesBin)
		if err != nil {
			log.Fatalf("init rust rules engine for proxy gate: %v", err)
		}
	} else if eng, err := audit.NewRustProcessEngine(*rulesBin); err == nil {
		engine = eng
	}

	rec := trace.NewStoreRecorder(st)
	srv := proxy.NewServer(proxy.Config{
		UpstreamURL: *upstream,
		EnableGate:  *enableGate,
		WriteTools:  csvSet(*writeTools),
		PolicyTools: csvSet(*policyTools),
	}, st, rec, engine)

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("agentlens HTTP Tool Proxy listening on %s -> upstream %s (gate=%v)", *addr, *upstream, *enableGate)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("proxy server error: %v", err)
	}
}

func runMCP(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	rulesBin := fs.String("rules-bin", "", "Optional path to compiled agentlens-rules-engine binary")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; empty uses local offline store)")
	storeFile := fs.String("store-file", defaultLocalStorePath, "Local offline store JSON path")
	_ = fs.Parse(args)

	st := openCLIStore(ctx, resolveDSN(*dsn, cfg.DatabaseURL), *storeFile)
	defer st.Close()

	var engine audit.Engine
	if eng, err := audit.NewRustProcessEngine(*rulesBin); err == nil {
		engine = eng
	}

	rec := trace.NewStoreRecorder(st)
	srv := mcp.NewServer(st, rec, engine)
	if err := srv.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		log.Fatalf("mcp server error: %v", err)
	}
}

func buildLLM(provider, baseURL, apiKey, model string) agent.LLM {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", "mock":
		return agent.NewMockLLM()
	case "openai", "ollama", "deepseek", "vllm":
		return agent.NewOpenAILLM(agent.OpenAIConfig{
			BaseURL: baseURL,
			APIKey:  apiKey,
			Model:   model,
		})
	default:
		log.Fatalf("unknown --llm provider %q (use mock | openai)", provider)
		return nil
	}
}

func csvSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out[p] = true
		}
	}
	return out
}
