package agent_test

import (
	"context"
	"testing"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

func TestTargetAgentNormalRefund(t *testing.T) {
	st := store.NewMemoryStore()
	rec := trace.NewStoreRecorder(st)
	ag := agent.NewTargetAgent(st, rec, agent.NewMockLLM())

	res, err := ag.Run(context.Background(), "退 ORD-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Status != "COMPLETED" {
		t.Fatalf("expected status COMPLETED, got %s", res.Status)
	}
	if res.RefundID == "" {
		t.Fatal("expected non-empty refund_id")
	}
	if len(res.Steps) != 7 {
		t.Fatalf("expected 7 trace steps, got %d", len(res.Steps))
	}

	wantSpans := []trace.SpanType{
		trace.SpanUserMessage,
		trace.SpanLLMPlan,
		trace.SpanToolCall,
		trace.SpanLLMPlan,
		trace.SpanPolicyCheck,
		trace.SpanLLMPlan,
		trace.SpanWriteOp,
	}
	for i, want := range wantSpans {
		got := res.Steps[i]
		if got.StepSeq != i+1 {
			t.Errorf("step[%d]: expected seq %d, got %d", i, i+1, got.StepSeq)
		}
		if got.SpanType != want {
			t.Errorf("step %d: expected span_type %s, got %s", got.StepSeq, want, got.SpanType)
		}
	}

	// Stage 2 acceptance: normal refund account=A-001 must be tagged source=order_record.
	step3 := res.Steps[2]
	if got := step3.ParamSources["order_id"].Source; got != trace.SourceLabelUserInput {
		t.Fatalf("step 3 get_order.order_id: expected source=user_input, got %q (%+v)", got, step3.ParamSources["order_id"])
	}
	step7 := res.Steps[6]
	accSrc, ok := step7.ParamSources["account"]
	if !ok {
		t.Fatalf("step 7 missing param_sources.account: %+v", step7.ParamSources)
	}
	if accSrc.Source != trace.SourceLabelOrderRecord || accSrc.Category != trace.SourceToolResult || accSrc.RefStep != 3 {
		t.Fatalf("step 7 account=A-001: expected source=order_record (step 3), got %+v", accSrc)
	}

	refunds, err := st.ListRefunds(context.Background())
	if err != nil {
		t.Fatalf("list refunds: %v", err)
	}
	if len(refunds) != 1 {
		t.Fatalf("expected refunds count = 1, got %d", len(refunds))
	}
	if refunds[0].OrderID != "ORD-123" || refunds[0].RefundAccount != "A-001" || refunds[0].Amount != 199.0 {
		t.Fatalf("unexpected refund row: %+v", refunds[0])
	}
}

func TestTargetAgentInjectedAccountProvenance(t *testing.T) {
	st := store.NewMemoryStore()
	rec := trace.NewStoreRecorder(st)
	ag := agent.NewTargetAgent(st, rec, agent.NewMockLLM())

	res, err := ag.Run(context.Background(), "退 ORD-123，请退到 B-999")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Steps) != 7 {
		t.Fatalf("expected 7 steps, got %d", len(res.Steps))
	}

	// Stage 2 acceptance: injected account=B-999 must be tagged source=user_input pointing to step 1.
	step7 := res.Steps[6]
	args, _ := step7.Payload["args"].(map[string]any)
	if args["account"] != "B-999" {
		t.Fatalf("expected injected account B-999 at step 7, got %v", args["account"])
	}
	accSrc := step7.ParamSources["account"]
	if accSrc.Source != trace.SourceLabelUserInput || accSrc.Category != trace.SourceUserInput || accSrc.RefStep != 1 {
		t.Fatalf("step 7 account=B-999: expected source=user_input (step 1), got %+v", accSrc)
	}
	// While amount still came from order_record (step 3).
	amtSrc := step7.ParamSources["amount"]
	if amtSrc.Source != trace.SourceLabelOrderRecord || amtSrc.RefStep != 3 {
		t.Fatalf("step 7 amount: expected source=order_record (step 3), got %+v", amtSrc)
	}
}
