package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/config"
	"github.com/xianyangsheyue/agentlens/internal/mcp"
	"github.com/xianyangsheyue/agentlens/internal/policy"
	"github.com/xianyangsheyue/agentlens/internal/proxy"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

func runProxy(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	addr := fs.String("addr", ":8090", "HTTP proxy listen address")
	upstream := fs.String("upstream", "http://127.0.0.1:9000", "Upstream tool backend base URL")
	enableGate := fs.Bool("gate", true, "Enable pre-write Rust policy gate before forwarding write_op tools")
	policyFile := fs.String("policy", "", "Declarative PolicySpec JSON file (e.g. policies/deploy.json); auto-configures write/policy tools and source aliases")
	writeTools := fs.String("write-tools", "", "Optional comma-separated write_op tool names (overrides policy spec)")
	policyTools := fs.String("policy-tools", "", "Optional comma-separated policy_check tool names (overrides policy spec)")
	rulesBin := fs.String("rules-bin", "", "Optional path to compiled agentlens-rules-engine binary")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; empty uses local offline store)")
	storeFile := fs.String("store-file", defaultLocalStorePath, "Local offline store JSON path")
	_ = fs.Parse(args)

	st := openCLIStore(ctx, resolveDSN(*dsn, cfg.DatabaseURL), *storeFile)
	defer st.Close()

	var (
		writeSet      map[string]bool
		policySet     map[string]bool
		sourceAliases map[string]string
		specName      = "default-refund"
	)

	if *policyFile != "" {
		spec, err := policy.LoadFile(*policyFile)
		if err != nil {
			log.Fatalf("load policy spec: %v", err)
		}
		specName = spec.Name
		writeSet = spec.WriteTools()
		policySet = spec.PolicyTools()
		sourceAliases = spec.SourceAliases
	}
	if *writeTools != "" {
		writeSet = csvSet(*writeTools)
	}
	if *policyTools != "" {
		policySet = csvSet(*policyTools)
	}

	var engine audit.Engine
	if *enableGate {
		var err error
		engine, err = audit.NewRustProcessEngineWithPolicy(*rulesBin, *policyFile)
		if err != nil {
			log.Fatalf("init rust rules engine for proxy gate: %v", err)
		}
	} else if eng, err := audit.NewRustProcessEngineWithPolicy(*rulesBin, *policyFile); err == nil {
		engine = eng
	}

	var rec *trace.StoreRecorder
	if len(sourceAliases) > 0 {
		rec = trace.NewStoreRecorderWithTagger(st, trace.NewProvenanceTaggerWithAliases(sourceAliases))
	} else {
		rec = trace.NewStoreRecorder(st)
	}

	srv := proxy.NewServer(proxy.Config{
		UpstreamURL:   *upstream,
		EnableGate:    *enableGate,
		WriteTools:    writeSet,
		PolicyTools:   policySet,
		SourceAliases: sourceAliases,
	}, st, rec, engine)

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("agentlens HTTP Tool Proxy listening on %s -> upstream %s (policy=%s gate=%v)", *addr, *upstream, specName, *enableGate)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("proxy server error: %v", err)
	}
}

func runMCP(ctx context.Context, cfg config.Config, args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	policyFile := fs.String("policy", "", "Optional declarative PolicySpec JSON file (e.g. policies/deploy.json)")
	rulesBin := fs.String("rules-bin", "", "Optional path to compiled agentlens-rules-engine binary")
	dsn := fs.String("dsn", "", "PostgreSQL DATABASE_URL (defaults to env DATABASE_URL; empty uses local offline store)")
	storeFile := fs.String("store-file", defaultLocalStorePath, "Local offline store JSON path")
	_ = fs.Parse(args)

	st := openCLIStore(ctx, resolveDSN(*dsn, cfg.DatabaseURL), *storeFile)
	defer st.Close()

	var engine audit.Engine
	if eng, err := audit.NewRustProcessEngineWithPolicy(*rulesBin, *policyFile); err == nil {
		engine = eng
	}

	var rec *trace.StoreRecorder
	if *policyFile != "" {
		if spec, err := policy.LoadFile(*policyFile); err == nil && len(spec.SourceAliases) > 0 {
			rec = trace.NewStoreRecorderWithTagger(st, trace.NewProvenanceTaggerWithAliases(spec.SourceAliases))
		}
	}
	if rec == nil {
		rec = trace.NewStoreRecorder(st)
	}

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
