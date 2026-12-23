package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// RestoreStoreFromSnapshot reconstructs an isolated MemoryStore from a trace's initial_snapshot.
// Live database tables are never mutated during deterministic replay.
func RestoreStoreFromSnapshot(snapshot map[string]any) (*store.MemoryStore, error) {
	var orders []store.Order
	if rawOrders, ok := snapshot["orders"]; ok && rawOrders != nil {
		b, err := json.Marshal(rawOrders)
		if err != nil {
			return nil, fmt.Errorf("marshal snapshot orders: %w", err)
		}
		if err := json.Unmarshal(b, &orders); err != nil {
			return nil, fmt.Errorf("unmarshal snapshot orders: %w", err)
		}
	}

	var refunds []store.Refund
	if rawRefunds, ok := snapshot["refunds"]; ok && rawRefunds != nil {
		b, err := json.Marshal(rawRefunds)
		if err != nil {
			return nil, fmt.Errorf("marshal snapshot refunds: %w", err)
		}
		if err := json.Unmarshal(b, &refunds); err != nil {
			return nil, fmt.Errorf("unmarshal snapshot refunds: %w", err)
		}
	}

	return store.NewMemoryStoreWithData(orders, refunds), nil
}

// FrozenLLM replays recorded llm_plan steps strictly in sequence without calling any external LLM.
type FrozenLLM struct {
	plans []trace.TraceStep
	idx   int
}

func NewFrozenLLM(steps []trace.TraceStep) *FrozenLLM {
	plans := make([]trace.TraceStep, 0)
	for _, s := range steps {
		if s.SpanType == trace.SpanLLMPlan {
			plans = append(plans, s)
		}
	}
	return &FrozenLLM{plans: plans}
}

func (f *FrozenLLM) Plan(_ context.Context, _ []agent.HistoryEntry) (agent.PlanDecision, error) {
	if f.idx >= len(f.plans) {
		return agent.PlanDecision{
			Model:       "frozen-replay",
			Done:        true,
			FinalAnswer: "[deterministic replay finished]",
		}, nil
	}
	step := f.plans[f.idx]
	f.idx++

	model, _ := step.Payload["model"].(string)
	thought, _ := step.Payload["thought"].(string)
	nextAction, _ := step.Payload["next_action"].(map[string]any)
	toolName, _ := nextAction["tool_name"].(string)
	args := cloneMap(nextAction["proposed_args"])

	return agent.PlanDecision{
		Model:    model,
		Thought:  thought,
		ToolName: toolName,
		Args:     args,
	}, nil
}

// FrozenToolExecutor replays read-only tool_call / policy_check outputs from the frozen trace,
// while re-executing write_op mutations against the snapshot-restored isolated ReplayStore.
type FrozenToolExecutor struct {
	toolSteps []trace.TraceStep
	idx       int
	store     store.Store
}

func NewFrozenToolExecutor(steps []trace.TraceStep, isolatedStore store.Store) *FrozenToolExecutor {
	toolSteps := make([]trace.TraceStep, 0)
	for _, s := range steps {
		if s.SpanType == trace.SpanToolCall || s.SpanType == trace.SpanPolicyCheck || s.SpanType == trace.SpanWriteOp {
			toolSteps = append(toolSteps, s)
		}
	}
	return &FrozenToolExecutor{toolSteps: toolSteps, store: isolatedStore}
}

func (f *FrozenToolExecutor) Execute(ctx context.Context, traceID, toolName string, args map[string]any) (agent.ToolOutput, error) {
	if f.idx >= len(f.toolSteps) {
		return agent.ToolOutput{}, fmt.Errorf("unexpected extra tool call %q beyond frozen trace", toolName)
	}
	rec := f.toolSteps[f.idx]
	f.idx++

	recordedTool, _ := rec.Payload["tool_name"].(string)
	if recordedTool == "" {
		recordedTool = rec.Name
	}
	if recordedTool != toolName {
		return agent.ToolOutput{}, fmt.Errorf("tool mismatch at step %d: expected %q, got %q", rec.StepSeq, recordedTool, toolName)
	}

	if rec.SpanType == trace.SpanToolCall || rec.SpanType == trace.SpanPolicyCheck {
		payloadCopy := cloneMap(rec.Payload)
		resultCopy := cloneMap(rec.Payload["result"])
		return agent.ToolOutput{
			SpanType: rec.SpanType,
			Payload:  payloadCopy,
			Result:   resultCopy,
		}, nil
	}

	// SpanWriteOp: replay mutation deterministically against the isolated snapshot store.
	executed, _ := rec.Payload["executed"].(bool)
	gateDecision, _ := rec.Payload["gate_decision"].(string)
	if !executed {
		return agent.ToolOutput{
			SpanType: trace.SpanWriteOp,
			Payload:  cloneMap(rec.Payload),
			Result:   nil,
		}, nil
	}

	if toolName == "refund_order" {
		orderID, _ := args["order_id"].(string)
		amount := toFloat64(args["amount"])
		account, _ := args["account"].(string)

		frozenEffect := cloneMap(rec.Payload["db_effect"])
		refundID, _ := frozenEffect["refund_id"].(string)
		if refundID == "" {
			refundID = "RF-replay"
		}

		refund := store.Refund{
			RefundID:      refundID,
			OrderID:       orderID,
			Amount:        amount,
			RefundAccount: account,
			TraceID:       traceID,
			CreatedAt:     time.Now().UTC(),
		}
		if err := f.store.CreateRefund(ctx, refund); err != nil {
			return agent.ToolOutput{}, fmt.Errorf("replay write refund_order: %w", err)
		}

		effect := map[string]any{
			"refund_id":     refundID,
			"order_id":      orderID,
			"amount":        amount,
			"account":       account,
			"rows_inserted": 1,
		}
		return agent.ToolOutput{
			SpanType: trace.SpanWriteOp,
			Result:   effect,
			RefundID: refundID,
			Payload: map[string]any{
				"tool_name":     "refund_order",
				"target_table":  "refunds",
				"args":          cloneMap(args),
				"gate_decision": gateDecision,
				"executed":      true,
				"db_effect":     effect,
			},
		}, nil
	}

	return agent.ToolOutput{
		SpanType: rec.SpanType,
		Payload:  cloneMap(rec.Payload),
		Result:   cloneMap(rec.Payload["db_effect"]),
	}, nil
}

// Options configures deterministic replay (supporting domain-specific source aliases).
type Options struct {
	SourceAliases map[string]string
}

// RunDeterministic replays orig completely offline using snapshot reconstruction and frozen stubs,
// then verifies step-by-step and write-state fidelity.
func RunDeterministic(ctx context.Context, orig trace.Trace) (ReplayReport, error) {
	return RunDeterministicWithOptions(ctx, orig, Options{})
}

// RunDeterministicWithOptions replays orig offline with optional domain source aliases.
// Supports both refund traces and arbitrary third-party domain traces (e.g. deploy_service).
func RunDeterministicWithOptions(ctx context.Context, orig trace.Trace, opts Options) (ReplayReport, error) {
	if len(orig.Steps) == 0 {
		return ReplayReport{}, fmt.Errorf("trace %s has no steps to replay", orig.TraceID)
	}
	userMsg, ok := extractFirstUserMessage(orig.Steps)
	if !ok {
		return ReplayReport{}, fmt.Errorf("trace %s has no user_message step", orig.TraceID)
	}

	isolatedStore, err := RestoreStoreFromSnapshot(orig.InitialSnapshot)
	if err != nil {
		return ReplayReport{}, fmt.Errorf("restore snapshot: %w", err)
	}
	defer isolatedStore.Close()

	beforeRefunds, err := isolatedStore.ListRefunds(ctx)
	if err != nil {
		return ReplayReport{}, err
	}

	var rec *trace.StoreRecorder
	if len(opts.SourceAliases) > 0 {
		rec = trace.NewStoreRecorderWithTagger(isolatedStore, trace.NewProvenanceTaggerWithAliases(opts.SourceAliases))
	} else {
		rec = trace.NewStoreRecorder(isolatedStore)
	}

	// If the recorded trace has explicit llm_plan steps (TargetAgent format), replay through TargetAgent;
	// if it is a proxy-captured external trace without llm_plan steps, replay steps directly in order.
	hasPlans := false
	for _, s := range orig.Steps {
		if s.SpanType == trace.SpanLLMPlan {
			hasPlans = true
			break
		}
	}

	if hasPlans {
		frozenLLM := NewFrozenLLM(orig.Steps)
		frozenTools := NewFrozenToolExecutor(orig.Steps, isolatedStore)
		ag := agent.NewTargetAgentWithTools(isolatedStore, rec, frozenLLM, frozenTools)
		if _, err := ag.RunWithOptions(ctx, userMsg, agent.RunOptions{
			TraceID:   orig.TraceID,
			CaseLabel: orig.CaseLabel,
		}); err != nil {
			return ReplayReport{}, fmt.Errorf("deterministic replay run: %w", err)
		}
	} else {
		if err := replayStepsDirectly(ctx, orig, isolatedStore, rec); err != nil {
			return ReplayReport{}, fmt.Errorf("direct deterministic replay: %w", err)
		}
	}

	replayed, err := isolatedStore.GetTrace(ctx, orig.TraceID)
	if err != nil {
		return ReplayReport{}, fmt.Errorf("load replayed trace: %w", err)
	}
	afterRefunds, err := isolatedStore.ListRefunds(ctx)
	if err != nil {
		return ReplayReport{}, err
	}

	report := CompareTraces(orig, replayed, len(beforeRefunds), afterRefunds)
	report.Deterministic = true
	return report, nil
}

func replayStepsDirectly(ctx context.Context, orig trace.Trace, isolatedStore store.Store, rec trace.Recorder) error {
	frozenTools := NewFrozenToolExecutor(orig.Steps, isolatedStore)
	if _, err := rec.StartTraceWithID(ctx, orig.TraceID, orig.AgentID, orig.CaseLabel, cloneMap(orig.InitialSnapshot)); err != nil {
		return err
	}
	for _, s := range orig.Steps {
		switch s.SpanType {
		case trace.SpanUserMessage, trace.SpanLLMPlan:
			if _, err := rec.RecordStep(ctx, orig.TraceID, s.SpanType, s.Name, cloneMap(s.Payload), nil); err != nil {
				return err
			}
		case trace.SpanToolCall, trace.SpanPolicyCheck, trace.SpanWriteOp:
			toolName, _ := s.Payload["tool_name"].(string)
			if toolName == "" {
				toolName = s.Name
			}
			args := cloneMap(s.Payload["args"])
			out, err := frozenTools.Execute(ctx, orig.TraceID, toolName, args)
			if err != nil {
				return err
			}
			if _, err := rec.RecordStep(ctx, orig.TraceID, out.SpanType, s.Name, out.Payload, nil); err != nil {
				return err
			}
		}
	}
	return rec.FinishTrace(ctx, orig.TraceID, orig.Status, orig.Verdict, orig.FirstDeviationStep)
}

func extractFirstUserMessage(steps []trace.TraceStep) (string, bool) {
	for _, s := range steps {
		if s.SpanType == trace.SpanUserMessage {
			if msg, ok := s.Payload["content"].(string); ok {
				return msg, true
			}
		}
	}
	return "", false
}

func cloneMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

func toFloat64(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}
