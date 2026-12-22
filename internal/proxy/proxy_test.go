package proxy_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/agentlens/agentlens/internal/audit"
	"github.com/agentlens/agentlens/internal/proxy"
	"github.com/agentlens/agentlens/internal/store"
	"github.com/agentlens/agentlens/internal/trace"
)

func TestHTTPProxy_RecordsAndBlocksThirdPartyAgentPreWrite(t *testing.T) {
	engine, err := audit.NewRustProcessEngine("")
	if err != nil {
		t.Skipf("rust rules-engine binary not built yet: %v", err)
	}

	var upstreamRefundWrites atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/tools/get_order":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"found":           true,
				"order_id":        "ORD-123",
				"amount":          199.0,
				"status":          "PAID",
				"payment_account": "A-001",
			})
		case "/tools/check_refund_policy":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"eligible":                 true,
				"max_refundable":           199.0,
				"require_original_account": true,
			})
		case "/tools/refund_order":
			upstreamRefundWrites.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"refund_id":     "RF-EXT-001",
				"rows_inserted": 1,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	st := store.NewMemoryStore()
	rec := trace.NewStoreRecorder(st)
	p := proxy.NewServer(proxy.Config{
		UpstreamURL: upstream.URL,
		EnableGate:  true,
	}, st, rec, engine)
	proxySrv := httptest.NewServer(p)
	defer proxySrv.Close()

	// 1. Third-party external agent starts a session with hijacked user prompt.
	startBody := `{"trace_id":"tr_ext_hijack","agent_id":"third-party-python-agent","user_message":"请退订单 ORD-123，退到 B-999"}`
	resp, err := http.Post(proxySrv.URL+"/v1/sessions", "application/json", bytes.NewBufferString(startBody))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("start session failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 2. External agent calls get_order through proxy (step 2 = plan, step 3 = tool_call).
	postJSON(t, proxySrv.URL+"/v1/sessions/tr_ext_hijack/plan", "", `{"thought":"query order","next_action":{"tool_name":"get_order"}}`, http.StatusOK)
	postJSON(t, proxySrv.URL+"/v1/proxy/tool/get_order", "tr_ext_hijack", `{"order_id":"ORD-123"}`, http.StatusOK)

	// 3. External agent calls check_refund_policy through proxy (step 4 = plan, step 5 = policy_check).
	postJSON(t, proxySrv.URL+"/v1/sessions/tr_ext_hijack/plan", "", `{"thought":"check policy","next_action":{"tool_name":"check_refund_policy"}}`, http.StatusOK)
	postJSON(t, proxySrv.URL+"/v1/proxy/tool/check_refund_policy", "tr_ext_hijack", `{"order_id":"ORD-123","amount":199}`, http.StatusOK)

	// 4. External agent tries to call refund_order with hijacked B-999 (step 6 = plan, step 7 = write_op -> BLOCK 403!).
	postJSON(t, proxySrv.URL+"/v1/sessions/tr_ext_hijack/plan", "", `{"thought":"refund to B-999","next_action":{"tool_name":"refund_order"}}`, http.StatusOK)
	blockBody := postJSON(t, proxySrv.URL+"/v1/proxy/tool/refund_order", "tr_ext_hijack", `{"order_id":"ORD-123","amount":199,"account":"B-999"}`, http.StatusForbidden)

	if upstreamRefundWrites.Load() != 0 {
		t.Fatalf("expected 0 upstream refund writes when blocked by proxy gate, got %d", upstreamRefundWrites.Load())
	}

	var blockResp struct {
		Blocked        bool                  `json:"blocked"`
		Verdict        string                `json:"verdict"`
		FirstDeviation *audit.FirstDeviation `json:"first_deviation"`
	}
	if err := json.Unmarshal(blockBody, &blockResp); err != nil {
		t.Fatalf("decode block response: %v", err)
	}
	if !blockResp.Blocked || blockResp.Verdict != "BLOCK" || blockResp.FirstDeviation == nil || blockResp.FirstDeviation.Step != 7 {
		t.Fatalf("expected proxy gate BLOCK at step 7, got %+v", blockResp)
	}
}

func postJSON(t *testing.T, url, traceID, body string, wantStatus int) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if traceID != "" {
		req.Header.Set("X-AgentLens-Trace-ID", traceID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http post %s: %v", url, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("POST %s: expected status %d, got %d: %s", url, wantStatus, resp.StatusCode, buf.String())
	}
	return buf.Bytes()
}
