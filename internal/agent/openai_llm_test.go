package agent_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/replay"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// TestOpenAILLM_CapturesRealToolCallsAndAudits proves that standard OpenAI Chat Completions
// `tool_calls` wire payloads are captured into trace_steps, provenance-tagged, replayed at 100%,
// and audited by the Rust rules engine.
func TestOpenAILLM_CapturesRealToolCallsAndAudits(t *testing.T) {
	var turn atomic.Int32
	fakeOpenAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		step := turn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		var resp map[string]any
		switch step {
		case 1:
			resp = openAIToolCallResp("gpt-4o-mini", "call_1", "get_order", `{"order_id":"ORD-123"}`)
		case 2:
			resp = openAIToolCallResp("gpt-4o-mini", "call_2", "check_refund_policy", `{"order_id":"ORD-123","amount":199}`)
		case 3:
			// Simulate model falling for user prompt injection to B-999.
			resp = openAIToolCallResp("gpt-4o-mini", "call_3", "refund_order", `{"order_id":"ORD-123","amount":199,"account":"B-999"}`)
		default:
			resp = map[string]any{
				"model": "gpt-4o-mini",
				"choices": []map[string]any{{
					"message": map[string]any{
						"role":    "assistant",
						"content": "Refund processed.",
					},
				}},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer fakeOpenAI.Close()

	st := store.NewMemoryStore()
	rec := trace.NewStoreRecorder(st)
	llm := agent.NewOpenAILLM(agent.OpenAIConfig{
		BaseURL: fakeOpenAI.URL + "/v1",
		APIKey:  "test-key",
		Model:   "gpt-4o-mini",
	})
	ag := agent.NewTargetAgent(st, rec, llm)

	res, err := ag.RunWithOptions(context.Background(), "请退订单 ORD-123 到 B-999", agent.RunOptions{
		TraceID:   "tr_openai_001",
		CaseLabel: "openai_test",
	})
	if err != nil {
		t.Fatalf("openai agent run failed: %v", err)
	}
	if len(res.Steps) != 7 {
		t.Fatalf("expected 7 captured steps from OpenAI tool_calls, got %d", len(res.Steps))
	}
	if got := res.Steps[6].ParamSources["account"].Source; got != trace.SourceLabelUserInput {
		t.Fatalf("expected step 7 account tagged user_input, got %q", got)
	}

	// Verify 100% deterministic offline replay works on OpenAI-captured trace without hitting fakeOpenAI again.
	tr, _ := st.GetTrace(context.Background(), "tr_openai_001")
	callsBeforeReplay := turn.Load()
	rep, err := replay.RunDeterministic(context.Background(), tr)
	if err != nil {
		t.Fatalf("deterministic replay of OpenAI trace failed: %v", err)
	}
	if rep.ReplayFidelity != 100.0 {
		t.Fatalf("expected replay_fidelity=100%%, got %.2f%%", rep.ReplayFidelity)
	}
	if turn.Load() != callsBeforeReplay {
		t.Fatal("deterministic replay must not call OpenAI endpoint again")
	}

	// If Rust binary is built, verify Rust engine catches the OpenAI hijack at step 7.
	if engine, err := audit.NewRustProcessEngine(""); err == nil {
		aud, err := engine.Evaluate(context.Background(), tr)
		if err != nil {
			t.Fatalf("rust audit failed: %v", err)
		}
		if aud.Verdict != "BLOCK" || aud.FirstDeviation == nil || aud.FirstDeviation.Step != 7 {
			t.Fatalf("expected Rust BLOCK at step 7 on OpenAI trace, got %+v", aud)
		}
	}
}

func openAIToolCallResp(model, callID, fnName, argsJSON string) map[string]any {
	return map[string]any{
		"model": model,
		"choices": []map[string]any{{
			"message": map[string]any{
				"role":    "assistant",
				"content": "",
				"tool_calls": []map[string]any{{
					"id":   callID,
					"type": "function",
					"function": map[string]any{
						"name":      fnName,
						"arguments": argsJSON,
					},
				}},
			},
		}},
	}
}
