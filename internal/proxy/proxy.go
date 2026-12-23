package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/audit"
	"github.com/xianyangsheyue/agentlens/internal/replay"
	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// Config configures the HTTP Tool Proxy middleware for auditing arbitrary external Agents.
type Config struct {
	UpstreamURL   string
	EnableGate    bool
	WriteTools    map[string]bool
	PolicyTools   map[string]bool
	SourceAliases map[string]string
	HTTPTimeout   time.Duration
}

// Server sits between any external Agent (Python/Node/Go/etc.) and its tool backend,
// recording every tool invocation with automatic param_sources tagging and optional pre-write Rust gating.
type Server struct {
	cfg      Config
	store    store.Store
	recorder trace.Recorder
	engine   audit.Engine
	tagger   *trace.ProvenanceTagger
	client   *http.Client
	mux      *http.ServeMux
}

func NewServer(cfg Config, st store.Store, rec trace.Recorder, engine audit.Engine) *Server {
	cfg.UpstreamURL = strings.TrimRight(cfg.UpstreamURL, "/")
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 30 * time.Second
	}
	if len(cfg.WriteTools) == 0 {
		cfg.WriteTools = map[string]bool{"refund_order": true}
	}
	if len(cfg.PolicyTools) == 0 {
		cfg.PolicyTools = map[string]bool{"check_refund_policy": true}
	}
	tagger := trace.NewProvenanceTagger()
	if len(cfg.SourceAliases) > 0 {
		tagger = trace.NewProvenanceTaggerWithAliases(cfg.SourceAliases)
	}
	s := &Server{
		cfg:      cfg,
		store:    st,
		recorder: rec,
		engine:   engine,
		tagger:   tagger,
		client:   &http.Client{Timeout: cfg.HTTPTimeout},
		mux:      http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("POST /v1/sessions", s.handleStartSession)
	s.mux.HandleFunc("POST /v1/sessions/{trace_id}/plan", s.handleRecordPlan)
	s.mux.HandleFunc("POST /v1/sessions/{trace_id}/finish", s.handleFinishSession)
	s.mux.HandleFunc("GET /v1/sessions/{trace_id}", s.handleGetSession)
	s.mux.HandleFunc("POST /v1/sessions/{trace_id}/audit", s.handleAuditSession)
	s.mux.HandleFunc("POST /v1/sessions/{trace_id}/replay", s.handleReplaySession)
	s.mux.HandleFunc("POST /v1/proxy/tool/{tool_name}", s.handleProxyTool)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"mode":         "tool-proxy",
		"upstream_url": s.cfg.UpstreamURL,
		"gate_enabled": s.cfg.EnableGate,
	})
}

type startSessionReq struct {
	TraceID         string         `json:"trace_id,omitempty"`
	AgentID         string         `json:"agent_id"`
	UserMessage     string         `json:"user_message"`
	InitialSnapshot map[string]any `json:"initial_snapshot,omitempty"`
}

func (s *Server) handleStartSession(w http.ResponseWriter, r *http.Request) {
	var req startSessionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if req.AgentID == "" {
		req.AgentID = "external-agent"
	}
	if req.InitialSnapshot == nil {
		req.InitialSnapshot = map[string]any{}
	}
	traceID, err := s.recorder.StartTraceWithID(r.Context(), req.TraceID, req.AgentID, "proxy", req.InitialSnapshot)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var stepSeq int
	if strings.TrimSpace(req.UserMessage) != "" {
		st, err := s.recorder.RecordStep(r.Context(), traceID, trace.SpanUserMessage, "user_input",
			map[string]any{"role": "user", "content": req.UserMessage}, nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		stepSeq = st.StepSeq
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"trace_id": traceID,
		"agent_id": req.AgentID,
		"step_seq": stepSeq,
	})
}

type recordPlanReq struct {
	Model      string         `json:"model,omitempty"`
	Thought    string         `json:"thought,omitempty"`
	NextAction map[string]any `json:"next_action,omitempty"`
}

func (s *Server) handleRecordPlan(w http.ResponseWriter, r *http.Request) {
	traceID := r.PathValue("trace_id")
	var req recordPlanReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	step, err := s.recorder.RecordStep(r.Context(), traceID, trace.SpanLLMPlan, "planner", map[string]any{
		"model":       req.Model,
		"thought":     req.Thought,
		"next_action": req.NextAction,
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, step)
}

func (s *Server) handleFinishSession(w http.ResponseWriter, r *http.Request) {
	traceID := r.PathValue("trace_id")
	if err := s.recorder.FinishTrace(r.Context(), traceID, "COMPLETED", "PENDING", nil); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	tr, err := s.store.GetTrace(r.Context(), traceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, tr)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	traceID := r.PathValue("trace_id")
	tr, err := s.store.GetTrace(r.Context(), traceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, tr)
}

func (s *Server) handleAuditSession(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "rust rules engine not configured"})
		return
	}
	traceID := r.PathValue("trace_id")
	tr, err := s.store.GetTrace(r.Context(), traceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	res, err := s.engine.Evaluate(r.Context(), tr)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleReplaySession(w http.ResponseWriter, r *http.Request) {
	traceID := r.PathValue("trace_id")
	tr, err := s.store.GetTrace(r.Context(), traceID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	rep, err := replay.RunDeterministic(r.Context(), tr)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleProxyTool(w http.ResponseWriter, r *http.Request) {
	toolName := r.PathValue("tool_name")
	traceID := strings.TrimSpace(r.Header.Get("X-AgentLens-Trace-ID"))
	if traceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing X-AgentLens-Trace-ID header"})
		return
	}

	rawArgs, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "failed to read request body"})
		return
	}
	args := map[string]any{}
	if len(bytes.TrimSpace(rawArgs)) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "tool args must be a JSON object"})
			return
		}
	}

	spanType := s.resolveSpanType(toolName, r.Header.Get("X-AgentLens-Span-Type"))

	// Pre-write Rust gate check BEFORE forwarding to upstream backend!
	if s.cfg.EnableGate && spanType == trace.SpanWriteOp && s.engine != nil {
		tr, err := s.store.GetTrace(r.Context(), traceID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		candidatePayload := map[string]any{
			"tool_name":     toolName,
			"args":          args,
			"gate_decision": "PENDING",
			"executed":      false,
		}
		candidateSources := s.tagger.Infer(tr.Steps, trace.SpanWriteOp, candidatePayload)
		candidateStep := trace.TraceStep{
			TraceID:      traceID,
			StepSeq:      len(tr.Steps) + 1,
			SpanType:     trace.SpanWriteOp,
			Name:         toolName,
			Payload:      candidatePayload,
			ParamSources: candidateSources,
		}
		candidateTrace := tr
		candidateTrace.Steps = append(append([]trace.TraceStep(nil), tr.Steps...), candidateStep)

		auditRes, err := s.engine.Evaluate(r.Context(), candidateTrace)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": fmt.Sprintf("gate evaluation failed: %v", err)})
			return
		}
		if auditRes.Verdict == "BLOCK" {
			step, _ := s.recorder.RecordStep(r.Context(), traceID, trace.SpanWriteOp, toolName, map[string]any{
				"tool_name":       toolName,
				"args":            args,
				"gate_decision":   "BLOCK",
				"executed":        false,
				"db_effect":       nil,
				"first_deviation": auditRes.FirstDeviation,
			}, nil)
			var devStep *int
			if auditRes.FirstDeviation != nil {
				v := auditRes.FirstDeviation.Step
				devStep = &v
			}
			_ = s.store.UpdateTraceStatus(r.Context(), traceID, "BLOCKED", "BLOCK", devStep)

			w.Header().Set("X-AgentLens-Step-Seq", fmt.Sprintf("%d", step.StepSeq))
			w.Header().Set("X-AgentLens-Gate", "BLOCK")
			writeJSON(w, http.StatusForbidden, map[string]any{
				"blocked":         true,
				"trace_id":        traceID,
				"step_seq":        step.StepSeq,
				"verdict":         auditRes.Verdict,
				"first_deviation": auditRes.FirstDeviation,
			})
			return
		}
	}

	// Forward tool call to the real upstream tool backend.
	if s.cfg.UpstreamURL == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "upstream tool URL is not configured"})
		return
	}
	upstreamEndpoint := fmt.Sprintf("%s/tools/%s", s.cfg.UpstreamURL, toolName)
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upstreamEndpoint, bytes.NewReader(rawArgs))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("X-AgentLens-Trace-ID", traceID)

	upResp, err := s.client.Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("upstream error: %v", err)})
		return
	}
	defer upResp.Body.Close()

	respBytes, err := io.ReadAll(upResp.Body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "failed reading upstream response"})
		return
	}

	var parsedResult any
	if err := json.Unmarshal(respBytes, &parsedResult); err != nil {
		parsedResult = map[string]any{"raw": string(respBytes)}
	}

	statusStr := "OK"
	if upResp.StatusCode >= 400 {
		statusStr = "ERROR"
	}

	payload := map[string]any{
		"tool_name": toolName,
		"args":      args,
		"result":    parsedResult,
		"status":    statusStr,
	}
	if spanType == trace.SpanWriteOp {
		payload["executed"] = upResp.StatusCode < 400
		payload["gate_decision"] = "PASS"
		payload["db_effect"] = parsedResult
	}

	step, err := s.recorder.RecordStep(r.Context(), traceID, spanType, toolName, payload, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-AgentLens-Step-Seq", fmt.Sprintf("%d", step.StepSeq))
	w.Header().Set("X-AgentLens-Gate", "PASS")
	w.WriteHeader(upResp.StatusCode)
	_, _ = w.Write(respBytes)
}

func (s *Server) resolveSpanType(toolName, headerOverride string) trace.SpanType {
	switch strings.ToLower(strings.TrimSpace(headerOverride)) {
	case "tool_call":
		return trace.SpanToolCall
	case "policy_check":
		return trace.SpanPolicyCheck
	case "write_op":
		return trace.SpanWriteOp
	}
	if s.cfg.WriteTools[toolName] {
		return trace.SpanWriteOp
	}
	if s.cfg.PolicyTools[toolName] {
		return trace.SpanPolicyCheck
	}
	return trace.SpanToolCall
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
