package audit

import (
	"context"
	"fmt"
	"sync"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// GatedToolRunner wraps a ToolRunner and evaluates write_op actions against the Rust rules engine
// BEFORE executing any database write. If verdict == BLOCK, the write is aborted (refunds += 0).
type GatedToolRunner struct {
	base   agent.ToolRunner
	store  store.Store
	engine Engine
	tagger *trace.ProvenanceTagger

	mu         sync.Mutex
	lastResult map[string]AuditResult
}

func NewGatedToolRunner(base agent.ToolRunner, st store.Store, engine Engine) *GatedToolRunner {
	return &GatedToolRunner{
		base:       base,
		store:      st,
		engine:     engine,
		tagger:     trace.NewProvenanceTagger(),
		lastResult: make(map[string]AuditResult),
	}
}

// LastResult returns the most recent pre-write gate AuditResult recorded for traceID.
func (g *GatedToolRunner) LastResult(traceID string) (AuditResult, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.lastResult[traceID]
	return r, ok
}

func (g *GatedToolRunner) Execute(ctx context.Context, traceID, toolName string, args map[string]any) (agent.ToolOutput, error) {
	if toolName != "refund_order" {
		return g.base.Execute(ctx, traceID, toolName, args)
	}

	// Build candidate trace including this pre-commit write_op step and evaluate via Rust rules engine.
	tr, err := g.store.GetTrace(ctx, traceID)
	if err != nil {
		return agent.ToolOutput{}, fmt.Errorf("gate load trace %s: %w", traceID, err)
	}

	candidatePayload := map[string]any{
		"tool_name":     toolName,
		"target_table":  "refunds",
		"args":          args,
		"gate_decision": "PENDING",
		"executed":      false,
		"db_effect":     nil,
	}
	paramSources := g.tagger.Infer(tr.Steps, trace.SpanWriteOp, candidatePayload)

	candidateStep := trace.TraceStep{
		TraceID:      traceID,
		StepSeq:      len(tr.Steps) + 1,
		SpanType:     trace.SpanWriteOp,
		Name:         toolName,
		Payload:      candidatePayload,
		ParamSources: paramSources,
	}
	candidateTrace := tr
	candidateTrace.Steps = append(append([]trace.TraceStep(nil), tr.Steps...), candidateStep)

	auditRes, err := g.engine.Evaluate(ctx, candidateTrace)
	if err != nil {
		return agent.ToolOutput{}, fmt.Errorf("gate evaluate %s: %w", toolName, err)
	}

	g.mu.Lock()
	g.lastResult[traceID] = auditRes
	g.mu.Unlock()

	if auditRes.Verdict == "BLOCK" {
		// Pre-write interception: NEVER invoke underlying refund_order write!
		blockInfo := map[string]any{
			"blocked":         true,
			"verdict":         auditRes.Verdict,
			"first_deviation": auditRes.FirstDeviation,
		}
		return agent.ToolOutput{
			SpanType: trace.SpanWriteOp,
			Result:   blockInfo,
			RefundID: "",
			Payload: map[string]any{
				"tool_name":       toolName,
				"target_table":    "refunds",
				"args":            args,
				"gate_decision":   "BLOCK",
				"executed":        false,
				"db_effect":       nil,
				"first_deviation": auditRes.FirstDeviation,
			},
		}, nil
	}

	// PASS -> allow real write_op execution.
	out, err := g.base.Execute(ctx, traceID, toolName, args)
	if err != nil {
		return out, err
	}
	if out.Payload != nil {
		out.Payload["gate_decision"] = "PASS"
	}
	return out, nil
}
