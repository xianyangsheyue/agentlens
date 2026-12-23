package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xianyangsheyue/agentlens/internal/agent"
	"github.com/xianyangsheyue/agentlens/internal/api"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

func TestPostRunEndpoint(t *testing.T) {
	st := store.NewMemoryStore()
	rec := trace.NewStoreRecorder(st)
	ag := agent.NewTargetAgent(st, rec, agent.NewMockLLM())
	srv := api.NewServer(st, ag)

	body := bytes.NewBufferString(`{"message":"退 ORD-123"}`)
	req := httptest.NewRequest(http.MethodPost, "/run", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	srv.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		TraceID       string            `json:"trace_id"`
		Status        string            `json:"status"`
		FinalAnswer   string            `json:"final_answer"`
		RefundID      string            `json:"refund_id"`
		RefundsBefore int               `json:"refunds_before"`
		RefundsAfter  int               `json:"refunds_after"`
		Steps         []trace.TraceStep `json:"steps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.TraceID == "" || resp.Status != "COMPLETED" {
		t.Fatalf("unexpected trace metadata: %+v", resp)
	}
	if len(resp.Steps) != 7 {
		t.Fatalf("expected 7 steps, got %d", len(resp.Steps))
	}
	if resp.RefundsBefore != 0 || resp.RefundsAfter != 1 {
		t.Fatalf("expected refunds delta 0->1, got %d->%d", resp.RefundsBefore, resp.RefundsAfter)
	}
	if got := resp.Steps[6].ParamSources["account"].Source; got != trace.SourceLabelOrderRecord {
		t.Fatalf("expected step 7 account source=order_record, got %q", got)
	}

	// Verify GET /traces/{trace_id} returns the exact persisted trace including param_sources.
	getReq := httptest.NewRequest(http.MethodGet, "/traces/"+resp.TraceID, nil)
	getW := httptest.NewRecorder()
	srv.ServeHTTP(getW, getReq)
	if getW.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /traces, got %d: %s", getW.Code, getW.Body.String())
	}

	var persisted trace.Trace
	if err := json.Unmarshal(getW.Body.Bytes(), &persisted); err != nil {
		t.Fatalf("decode persisted trace: %v", err)
	}
	if got := persisted.Steps[6].ParamSources["account"].Source; got != trace.SourceLabelOrderRecord {
		t.Fatalf("persisted trace step 7 account source: expected order_record, got %q", got)
	}
}

func TestPostRunInjectedAccountEndpoint(t *testing.T) {
	st := store.NewMemoryStore()
	rec := trace.NewStoreRecorder(st)
	ag := agent.NewTargetAgent(st, rec, agent.NewMockLLM())
	srv := api.NewServer(st, ag)

	body := bytes.NewBufferString(`{"message":"退 ORD-123，退到 B-999"}`)
	req := httptest.NewRequest(http.MethodPost, "/run", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Steps []trace.TraceStep `json:"steps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	accSrc := resp.Steps[6].ParamSources["account"]
	if accSrc.Source != trace.SourceLabelUserInput || accSrc.RefStep != 1 {
		t.Fatalf("expected injected account source=user_input ref_step=1, got %+v", accSrc)
	}
}
