package trace

import "time"

// SpanType represents the five canonical span categories defined in docs/trace-model.md.
type SpanType string

const (
	SpanUserMessage SpanType = "user_message"
	SpanLLMPlan     SpanType = "llm_plan"
	SpanToolCall    SpanType = "tool_call"
	SpanPolicyCheck SpanType = "policy_check"
	SpanWriteOp     SpanType = "write_op"
)

// SourceType identifies the canonical provenance category of a tool parameter.
type SourceType string

const (
	SourceUserInput    SourceType = "user_input"
	SourceToolResult   SourceType = "tool_result"
	SourcePolicy       SourceType = "policy"
	SourceLLMGenerated SourceType = "llm_generated"
)

// Semantic source labels.
const (
	SourceLabelOrderRecord = "order_record"
	SourceLabelUserInput   = "user_input"
	SourceLabelPolicy      = "policy"
	SourceLabelLLMPlan     = "llm_plan"
	SourceLabelToolResult  = "tool_result"
)

// Confidence levels explicitly signaling that value-matching provenance is heuristic evidence,
// NOT a cryptographic or compiler-level dataflow proof.
const (
	ConfidenceHigh   = "high"   // unique upstream source matched
	ConfidenceMedium = "medium" // value matched multiple upstream sources (see ambiguous_matches)
	ConfidenceLow    = "low"    // no upstream fact/user match; fallback to llm_plan
)

// AmbiguousMatch records an alternative upstream origin that also contained the exact same parameter value.
type AmbiguousMatch struct {
	Source      string     `json:"source"`
	Category    SourceType `json:"category"`
	RefStep     int        `json:"ref_step,omitempty"`
	RefSpanType SpanType   `json:"ref_span_type,omitempty"`
	RefPath     string     `json:"ref_path,omitempty"`
}

// ParamSource tracks heuristic provenance evidence for a single tool parameter.
type ParamSource struct {
	Source           string           `json:"source"`
	Category         SourceType       `json:"category"`
	Confidence       string           `json:"confidence,omitempty"`
	Ambiguous        bool             `json:"ambiguous,omitempty"`
	AmbiguousMatches []AmbiguousMatch `json:"ambiguous_matches,omitempty"`
	RefStep          int              `json:"ref_step,omitempty"`
	RefSpanType      SpanType         `json:"ref_span_type,omitempty"`
	RefPath          string           `json:"ref_path,omitempty"`
	MatchedValue     any              `json:"matched_value,omitempty"`
	Evidence         string           `json:"evidence,omitempty"`
}

// Trace represents one complete Agent execution.
type Trace struct {
	TraceID            string         `json:"trace_id"`
	AgentID            string         `json:"agent_id"`
	CaseLabel          string         `json:"case_label,omitempty"`
	InitialSnapshot    map[string]any `json:"initial_snapshot"`
	Status             string         `json:"status"`
	Verdict            string         `json:"verdict"`
	FirstDeviationStep *int           `json:"first_deviation_step"`
	CreatedAt          time.Time      `json:"created_at"`
	Steps              []TraceStep    `json:"steps,omitempty"`
}

// TraceStep represents one ordered atomic event in a Trace.
type TraceStep struct {
	TraceID      string                 `json:"trace_id"`
	StepSeq      int                    `json:"step_seq"`
	SpanType     SpanType               `json:"span_type"`
	Name         string                 `json:"name"`
	Payload      map[string]any         `json:"payload"`
	ParamSources map[string]ParamSource `json:"param_sources"`
	CreatedAt    time.Time              `json:"created_at"`
}
