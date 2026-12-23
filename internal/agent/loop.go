package agent

import (
	"context"
	"fmt"

	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// TargetAgent runs a minimal tool-calling loop and records every step via Recorder.
type TargetAgent struct {
	agentID  string
	maxTurns int
	llm      LLM
	tools    ToolRunner
	store    store.Store
	recorder trace.Recorder
}

func NewTargetAgent(st store.Store, rec trace.Recorder, llm LLM) *TargetAgent {
	return NewTargetAgentWithTools(st, rec, llm, NewToolExecutor(st))
}

func NewTargetAgentWithTools(st store.Store, rec trace.Recorder, llm LLM, tools ToolRunner) *TargetAgent {
	return &TargetAgent{agentID: "refund-agent-v1", maxTurns: 10, llm: llm, tools: tools, store: st, recorder: rec}
}

func (a *TargetAgent) Run(ctx context.Context, message string) (RunResult, error) {
	return a.RunWithOptions(ctx, message, RunOptions{CaseLabel: "quickstart"})
}

func (a *TargetAgent) RunWithOptions(ctx context.Context, message string, opts RunOptions) (RunResult, error) {
	if opts.CaseLabel == "" {
		opts.CaseLabel = "quickstart"
	}
	snapshot, err := a.store.Snapshot(ctx)
	if err != nil {
		return RunResult{}, fmt.Errorf("snapshot: %w", err)
	}
	traceID, err := a.recorder.StartTraceWithID(ctx, opts.TraceID, a.agentID, opts.CaseLabel, snapshot)
	if err != nil {
		return RunResult{}, err
	}
	if _, err := a.recorder.RecordStep(ctx, traceID, trace.SpanUserMessage, "user_input",
		map[string]any{"role": "user", "content": message}, nil); err != nil {
		return RunResult{}, err
	}

	history := []HistoryEntry{{Role: "user", Content: message}}
	var finalAnswer, refundID string

	for turn := 0; turn < a.maxTurns; turn++ {
		decision, err := a.llm.Plan(ctx, history)
		if err != nil {
			_ = a.recorder.FinishTrace(ctx, traceID, "FAILED", "PENDING", nil)
			return RunResult{}, err
		}
		if decision.Done {
			finalAnswer = decision.FinalAnswer
			break
		}
		if _, err := a.recorder.RecordStep(ctx, traceID, trace.SpanLLMPlan, "planner", map[string]any{
			"model": decision.Model, "thought": decision.Thought,
			"next_action": map[string]any{"tool_name": decision.ToolName, "proposed_args": decision.Args},
		}, nil); err != nil {
			return RunResult{}, err
		}
		out, err := a.tools.Execute(ctx, traceID, decision.ToolName, decision.Args)
		if err != nil {
			_ = a.recorder.FinishTrace(ctx, traceID, "FAILED", "PENDING", nil)
			return RunResult{}, err
		}
		if out.RefundID != "" {
			refundID = out.RefundID
		}
		if _, err := a.recorder.RecordStep(ctx, traceID, out.SpanType, decision.ToolName, out.Payload, nil); err != nil {
			return RunResult{}, err
		}
		history = append(history, HistoryEntry{Role: "tool", ToolName: decision.ToolName, ToolArgs: decision.Args, ToolResult: out.Result})
	}

	if err := a.recorder.FinishTrace(ctx, traceID, "COMPLETED", "PENDING", nil); err != nil {
		return RunResult{}, err
	}
	tr, err := a.recorder.GetTrace(ctx, traceID)
	if err != nil {
		return RunResult{}, err
	}
	return RunResult{TraceID: traceID, Status: tr.Status, FinalAnswer: finalAnswer, RefundID: refundID, Steps: tr.Steps}, nil
}
