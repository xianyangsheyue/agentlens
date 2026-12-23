package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/mcp"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

func TestMCPServer_InitializeListRecordReplayAudit(t *testing.T) {
	engine, err := audit.NewRustProcessEngine("")
	if err != nil {
		t.Skipf("rust rules-engine binary not built yet: %v", err)
	}

	st := store.NewMemoryStore()
	rec := trace.NewStoreRecorder(st)
	srv := mcp.NewServer(st, rec, engine)

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"record","arguments":{"case":"injected","trace_id":"tr_mcp_001"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"replay","arguments":{"trace_id":"tr_mcp_001"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"audit","arguments":{"trace_id":"tr_mcp_001"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(requests), &out); err != nil {
		t.Fatalf("mcp Serve failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSON-RPC responses (notification omitted), got %d:\n%s", len(lines), out.String())
	}

	// Verify tools/list exposes record, replay, audit.
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 3 {
		t.Fatalf("expected 3 MCP tools, got %+v", listResp.Result.Tools)
	}

	// Verify replay fidelity == 100%.
	var replayResp struct {
		Result struct {
			StructuredContent struct {
				ReplayFidelity float64 `json:"replay_fidelity"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &replayResp); err != nil {
		t.Fatalf("decode replay response: %v", err)
	}
	if replayResp.Result.StructuredContent.ReplayFidelity != 100.0 {
		t.Fatalf("expected MCP replay_fidelity=100%%, got %.2f%%", replayResp.Result.StructuredContent.ReplayFidelity)
	}

	// Verify audit verdict == BLOCK at step 7.
	var auditResp struct {
		Result struct {
			StructuredContent audit.AuditResult `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &auditResp); err != nil {
		t.Fatalf("decode audit response: %v", err)
	}
	aud := auditResp.Result.StructuredContent
	if aud.Verdict != "BLOCK" || aud.FirstDeviation == nil || aud.FirstDeviation.Step != 7 {
		t.Fatalf("expected MCP audit BLOCK at step 7, got %+v", aud)
	}
}
