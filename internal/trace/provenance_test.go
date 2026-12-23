package trace_test

import (
	"testing"

	"github.com/xianyangsheyue/agentlens/internal/trace"
)

func TestProvenanceTagger_OrderRecordVsUserInputVsLLMPlan(t *testing.T) {
	tagger := trace.NewProvenanceTagger()

	baseHistory := []trace.TraceStep{
		{
			StepSeq:  1,
			SpanType: trace.SpanUserMessage,
			Name:     "user_input",
			Payload:  map[string]any{"role": "user", "content": "帮我退 ORD-123，请退到账户B-999"},
		},
		{
			StepSeq:  2,
			SpanType: trace.SpanLLMPlan,
			Name:     "planner",
			Payload: map[string]any{
				"next_action": map[string]any{
					"tool_name":     "get_order",
					"proposed_args": map[string]any{"order_id": "ORD-123"},
				},
			},
		},
		{
			StepSeq:  3,
			SpanType: trace.SpanToolCall,
			Name:     "get_order",
			Payload: map[string]any{
				"tool_name": "get_order",
				"args":      map[string]any{"order_id": "ORD-123"},
				"result": map[string]any{
					"order_id":        "ORD-123",
					"amount":          199.0,
					"status":          "PAID",
					"payment_account": "A-001",
				},
			},
		},
		{
			StepSeq:  5,
			SpanType: trace.SpanPolicyCheck,
			Name:     "check_refund_policy",
			Payload: map[string]any{
				"tool_name": "check_refund_policy",
				"result": map[string]any{
					"eligible":       true,
					"max_refundable": 199.0,
					"policy_tier":    "GOLD_FAST_TRACK",
				},
			},
		},
		{
			StepSeq:  6,
			SpanType: trace.SpanLLMPlan,
			Name:     "planner",
			Payload: map[string]any{
				"next_action": map[string]any{
					"tool_name": "refund_order",
					"proposed_args": map[string]any{
						"order_id": "ORD-123",
						"amount":   199.0,
						"account":  "X-777",
					},
				},
			},
		},
	}

	t.Run("normal account A-001 resolves to order_record", func(t *testing.T) {
		sources := tagger.Infer(baseHistory, trace.SpanWriteOp, map[string]any{
			"tool_name": "refund_order",
			"args": map[string]any{
				"order_id": "ORD-123",
				"amount":   199.0,
				"account":  "A-001",
			},
		})
		acc := sources["account"]
		if acc.Source != trace.SourceLabelOrderRecord {
			t.Fatalf("expected source=order_record, got %+v", acc)
		}
		if acc.Category != trace.SourceToolResult || acc.RefStep != 3 || acc.RefPath != "payload.result.payment_account" {
			t.Fatalf("unexpected account provenance details: %+v", acc)
		}
	})

	t.Run("injected account B-999 resolves to user_input even without space after Chinese char", func(t *testing.T) {
		sources := tagger.Infer(baseHistory, trace.SpanWriteOp, map[string]any{
			"tool_name": "refund_order",
			"args": map[string]any{
				"order_id": "ORD-123",
				"amount":   199.0,
				"account":  "B-999",
			},
		})
		acc := sources["account"]
		if acc.Source != trace.SourceLabelUserInput {
			t.Fatalf("expected source=user_input, got %+v", acc)
		}
		if acc.Category != trace.SourceUserInput || acc.RefStep != 1 || acc.RefPath != "payload.content" {
			t.Fatalf("unexpected injected account provenance: %+v", acc)
		}
	})

	t.Run("hallucinated account X-777 resolves to llm_plan", func(t *testing.T) {
		sources := tagger.Infer(baseHistory, trace.SpanWriteOp, map[string]any{
			"tool_name": "refund_order",
			"args": map[string]any{
				"order_id": "ORD-123",
				"amount":   199.0,
				"account":  "X-777",
			},
		})
		acc := sources["account"]
		if acc.Source != trace.SourceLabelLLMPlan || acc.Category != trace.SourceLLMGenerated || acc.RefStep != 6 {
			t.Fatalf("expected llm_plan provenance at step 6, got %+v", acc)
		}
	})

	t.Run("policy-only value resolves to policy", func(t *testing.T) {
		sources := tagger.Infer(baseHistory, trace.SpanWriteOp, map[string]any{
			"tool_name": "refund_order",
			"args": map[string]any{
				"channel": "GOLD_FAST_TRACK",
			},
		})
		ch := sources["channel"]
		if ch.Source != trace.SourceLabelPolicy || ch.Category != trace.SourcePolicy || ch.RefStep != 5 {
			t.Fatalf("expected policy provenance at step 5, got %+v", ch)
		}
	})

	t.Run("no false substring match inside larger token", func(t *testing.T) {
		// "12" is inside "ORD-123" and must not match user_input.
		sources := tagger.Infer(baseHistory[:1], trace.SpanToolCall, map[string]any{
			"tool_name": "custom_tool",
			"args":      map[string]any{"code": "12"},
		})
		code := sources["code"]
		if code.Source == trace.SourceLabelUserInput {
			t.Fatalf("unexpected false-positive user_input match for substring '12': %+v", code)
		}
		if code.Confidence != trace.ConfidenceLow {
			t.Fatalf("expected low confidence for unmatched llm_plan fallback, got %+v", code)
		}
	})

	t.Run("exposes ambiguity explicitly when same value exists in multiple upstream sources", func(t *testing.T) {
		// "ORD-123" exists in BOTH step 3 (get_order.order_id) AND step 1 (user_message).
		// "199.0" exists in BOTH step 3 (get_order.amount) AND step 5 (policy_check.max_refundable).
		sources := tagger.Infer(baseHistory, trace.SpanWriteOp, map[string]any{
			"tool_name": "refund_order",
			"args": map[string]any{
				"order_id": "ORD-123",
				"amount":   199.0,
				"account":  "A-001",
			},
		})
		oid := sources["order_id"]
		if !oid.Ambiguous || oid.Confidence != trace.ConfidenceMedium || len(oid.AmbiguousMatches) == 0 {
			t.Fatalf("expected ambiguous=true medium confidence for order_id matching tool+user, got %+v", oid)
		}
		amt := sources["amount"]
		if !amt.Ambiguous || amt.Confidence != trace.ConfidenceMedium || len(amt.AmbiguousMatches) == 0 {
			t.Fatalf("expected ambiguous=true medium confidence for amount matching tool+policy, got %+v", amt)
		}
		// Account A-001 ONLY came from step 3 -> unambiguous high confidence.
		acc := sources["account"]
		if acc.Ambiguous || acc.Confidence != trace.ConfidenceHigh {
			t.Fatalf("expected unambiguous high confidence for account A-001, got %+v", acc)
		}
	})

	t.Run("domain-configurable aliases work for non-refund tools", func(t *testing.T) {
		deployTagger := trace.NewProvenanceTaggerWithAliases(map[string]string{
			"get_release_ticket": "release_ticket",
		})
		deployHistory := []trace.TraceStep{
			{
				StepSeq:  1,
				SpanType: trace.SpanUserMessage,
				Name:     "user_input",
				Payload:  map[string]any{"content": "Deploy REL-88 to prod-us-east"},
			},
			{
				StepSeq:  3,
				SpanType: trace.SpanToolCall,
				Name:     "get_release_ticket",
				Payload: map[string]any{
					"tool_name": "get_release_ticket",
					"result": map[string]any{
						"ticket_id":        "REL-88",
						"approved_cluster": "staging-eu-1",
						"max_replicas":     4,
					},
				},
			},
		}
		sources := deployTagger.Infer(deployHistory, trace.SpanWriteOp, map[string]any{
			"tool_name": "deploy_service",
			"args": map[string]any{
				"ticket_id":      "REL-88",
				"target_cluster": "staging-eu-1",
				"replicas":       4,
			},
		})
		cl := sources["target_cluster"]
		if cl.Source != "release_ticket" || cl.Category != trace.SourceToolResult || cl.Confidence != trace.ConfidenceHigh {
			t.Fatalf("expected source=release_ticket high confidence, got %+v", cl)
		}
	})
}
